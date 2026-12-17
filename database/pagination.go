package database

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/schema"
)

const (
	// DefaultPageSize is used when a page/limit value is omitted.
	DefaultPageSize = 20
	// MaxPageSize bounds offset and cursor page sizes to protect memory/DB time.
	MaxPageSize = 100

	cursorTokenVersion  = 1
	maxCursorTokenBytes = 4096
	maxCursorOrderTerms = 8
)

var cursorOrderTermRe = regexp.MustCompile(`(?i)^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)?(\s+(asc|desc))?$`)

// CursorQuery configures keyset (cursor) pagination. Order must be a stable
// sort expression; missing primary-key columns are appended automatically with
// the last direction so equal sort values never skip or duplicate rows.
//
// Cursor is the opaque NextCursor from the previous page. Filters and Order
// must stay identical between pages; changing them invalidates the cursor.
type CursorQuery struct {
	Limit        int
	Cursor       string
	Order        string
	Where        map[string]any
	Like         map[string]string
	Preload      []string
	WithTrashed  bool
	IncludeTotal bool
}

// CursorResult is one cursor page. Items is always a non-nil slice. HasMore
// indicates whether another page exists; NextCursor is empty on the last page.
// Total is non-nil only when CursorQuery.IncludeTotal is true.
type CursorResult[T any] struct {
	Items      []T
	Limit      int
	HasMore    bool
	NextCursor string
	Total      *int64
}

type cursorValue struct {
	Kind  string `json:"k"`
	Value string `json:"v"`
}

type cursorToken struct {
	Version int           `json:"v"`
	Order   string        `json:"o"`
	Values  []cursorValue `json:"a"`
}

type cursorOrderTerm struct {
	Table     string // optional table/alias qualifier
	Name      string // column name in the database
	Desc      bool
	Field     *schema.Field
	FieldName string // schema DBName used for schema lookup/signature
}

type cursorOrder struct {
	Terms     []cursorOrderTerm
	Signature string
}

// modelSchema parses and caches the GORM schema for T on this Repository.
func (r *Repository[T]) modelSchema() (*schema.Schema, error) {
	r.schemaOnce.Do(func() {
		if r.db == nil {
			r.schemaErr = errors.New("database: repository has nil db")
			return
		}
		namer := r.db.NamingStrategy
		if namer == nil {
			namer = schema.NamingStrategy{}
		}
		r.modelSchemaValue, r.schemaErr = schema.Parse(new(T), &sync.Map{}, namer)
		if r.schemaErr != nil {
			r.schemaErr = fmt.Errorf("database: parse model schema: %w", r.schemaErr)
		}
	})
	return r.modelSchemaValue, r.schemaErr
}

// ListCursor returns one keyset-paginated page of matching records.
//
// Defaults: Limit 20 (capped at 100), Order "primary key DESC". The query
// fetches Limit+1 rows to compute HasMore without a COUNT unless IncludeTotal
// is set. Sort columns must be non-NULL for rows that need a NextCursor and
// should be immutable while a client walks pages (typical: created_at + id or
// id). Use List for offset/page pagination requiring a total count.
func (r *Repository[T]) ListCursor(ctx context.Context, q CursorQuery) (*CursorResult[T], error) {
	if err := validateWhereLike(q.Where, q.Like); err != nil {
		return nil, err
	}
	if err := validatePreloads(q.Preload); err != nil {
		return nil, err
	}
	sch, err := r.modelSchema()
	if err != nil {
		return nil, err
	}
	order, err := buildCursorOrder(q.Order, sch)
	if err != nil {
		return nil, err
	}
	limit := q.Limit
	if limit < 1 {
		limit = DefaultPageSize
	}
	if limit > MaxPageSize {
		limit = MaxPageSize
	}

	var cursorValues []cursorValue
	if q.Cursor != "" {
		tok, derr := decodeCursorToken(q.Cursor)
		if derr != nil {
			return nil, derr
		}
		if tok.Order != order.Signature {
			return nil, fmt.Errorf("database: cursor order mismatch (cursor %q, query %q)", tok.Order, order.Signature)
		}
		if len(tok.Values) != len(order.Terms) {
			return nil, errors.New("database: cursor has wrong number of order values")
		}
		cursorValues = tok.Values
	}

	base := func() *gorm.DB {
		db := r.conn(ctx).WithContext(ctx).Model(new(T))
		if q.WithTrashed {
			db = db.Unscoped()
		}
		return applyWhereLike(db, q.Where, q.Like)
	}

	var totalPtr *int64
	if q.IncludeTotal {
		var total int64
		if err := base().Count(&total).Error; err != nil {
			return nil, err
		}
		totalPtr = &total
	}

	dialector := r.db.Dialector
	if dialector == nil {
		return nil, errors.New("database: dialector unavailable for cursor pagination")
	}
	itemsDB := order.applyOrder(base())
	for _, p := range q.Preload {
		itemsDB = itemsDB.Preload(p)
	}
	if q.Cursor != "" {
		cond, args, cerr := order.keysetAfter(dialector, cursorValues)
		if cerr != nil {
			return nil, cerr
		}
		itemsDB = itemsDB.Where(cond, args...)
	}

	items := make([]T, 0, limit)
	if err := itemsDB.Limit(limit + 1).Find(&items).Error; err != nil {
		return nil, err
	}
	if items == nil {
		items = make([]T, 0)
	}
	hasMore := len(items) > limit
	if hasMore {
		items = items[:limit]
	}
	res := &CursorResult[T]{
		Items:   items,
		Limit:   limit,
		HasMore: hasMore,
		Total:   totalPtr,
	}
	if hasMore {
		hasNull, nerr := order.hasNull(base(), dialector)
		if nerr != nil {
			return nil, nerr
		}
		if hasNull {
			return nil, errors.New("database: ordered column contains NULL values; cursor pagination requires non-NULL sort columns")
		}
		next, nerr := encodeCursorItem(ctx, order, items[len(items)-1])
		if nerr != nil {
			return nil, nerr
		}
		res.NextCursor = next
	}
	return res, nil
}

func buildCursorOrder(raw string, sch *schema.Schema) (cursorOrder, error) {
	if sch == nil {
		return cursorOrder{}, errors.New("database: model schema unavailable")
	}
	if len(sch.PrimaryFields) == 0 {
		return cursorOrder{}, errors.New("database: cursor pagination requires a model with a primary key")
	}
	raw = strings.TrimSpace(raw)
	var terms []cursorOrderTerm
	seen := map[string]bool{}
	if raw == "" {
		for _, f := range sch.PrimaryFields {
			terms = append(terms, cursorOrderTerm{Name: f.DBName, Desc: true, Field: f, FieldName: f.DBName})
		}
	} else {
		for _, part := range strings.Split(raw, ",") {
			term := strings.TrimSpace(part)
			if term == "" || !cursorOrderTermRe.MatchString(term) {
				return cursorOrder{}, fmt.Errorf("database: invalid cursor order term %q (only columns and ASC/DESC are allowed)", part)
			}
			fields := strings.Fields(term)
			col := fields[0]
			desc := len(fields) == 2 && strings.EqualFold(fields[1], "desc")
			tableName, baseName := "", col
			if i := strings.IndexByte(col, '.'); i >= 0 {
				tableName, baseName = col[:i], col[i+1:]
			}
			f, ok := sch.FieldsByDBName[baseName]
			if !ok {
				return cursorOrder{}, fmt.Errorf("database: cursor order column %q is not a field of the model", col)
			}
			if seen[f.DBName] {
				return cursorOrder{}, fmt.Errorf("database: duplicate cursor order column %q", col)
			}
			seen[f.DBName] = true
			terms = append(terms, cursorOrderTerm{Table: tableName, Name: baseName, Desc: desc, Field: f, FieldName: f.DBName})
		}
	}
	// Append missing primary-key columns as a deterministic tie-breaker. The
	// direction follows the last requested term (defaults to DESC), so
	// "created_at DESC" becomes "created_at DESC, id DESC".
	tieDesc := true
	if len(terms) > 0 {
		tieDesc = terms[len(terms)-1].Desc
	}
	for _, f := range sch.PrimaryFields {
		if seen[f.DBName] {
			continue
		}
		terms = append(terms, cursorOrderTerm{Name: f.DBName, Desc: tieDesc, Field: f, FieldName: f.DBName})
	}
	if len(terms) > maxCursorOrderTerms {
		return cursorOrder{}, fmt.Errorf("database: cursor order has too many terms (%d > %d)", len(terms), maxCursorOrderTerms)
	}
	sigParts := make([]string, len(terms))
	for i, t := range terms {
		dir := "asc"
		if t.Desc {
			dir = "desc"
		}
		sigParts[i] = t.FieldName + " " + dir
	}
	return cursorOrder{Terms: terms, Signature: strings.Join(sigParts, ",")}, nil
}

func (o cursorOrder) applyOrder(db *gorm.DB) *gorm.DB {
	for _, t := range o.Terms {
		db = db.Order(clause.OrderByColumn{
			Column: clause.Column{Table: t.Table, Name: t.Name},
			Desc:   t.Desc,
		})
	}
	return db
}

func (t cursorOrderTerm) quoted(dialector gorm.Dialector) string {
	var b strings.Builder
	if t.Table != "" {
		dialector.QuoteTo(&b, t.Table)
		b.WriteByte('.')
	}
	dialector.QuoteTo(&b, t.Name)
	return b.String()
}

// hasNull reports whether any filtered row has a NULL in an ordered column.
// Daily drivers differ in NULL ordering and ordinary comparison operators
// exclude NULL rows, so a NULL anywhere in the sort key would silently drop
// rows from later cursor pages. Rejecting the query before issuing NextCursor
// keeps pagination lossless and deterministic across databases.
func (o cursorOrder) hasNull(db *gorm.DB, dialector gorm.Dialector) (bool, error) {
	conds := make([]string, len(o.Terms))
	for i, t := range o.Terms {
		conds[i] = t.quoted(dialector) + " IS NULL"
	}
	var rows []int
	if err := db.Where(strings.Join(conds, " OR ")).Select("1").Limit(1).Find(&rows).Error; err != nil {
		return false, err
	}
	return len(rows) > 0, nil
}

// keysetAfter builds an OR-of-AND row comparison condition for mixed ASC/DESC
// order terms:
//
//	(term0 > ?) OR (term0 = ? AND term1 < ?) OR ...
func (o cursorOrder) keysetAfter(dialector gorm.Dialector, values []cursorValue) (string, []any, error) {
	if len(values) != len(o.Terms) {
		return "", nil, errors.New("database: cursor value count mismatch")
	}
	decoded := make([]any, len(values))
	for i, cv := range values {
		v, err := decodeCursorValue(cv, o.Terms[i].FieldName)
		if err != nil {
			return "", nil, err
		}
		decoded[i] = v
	}
	// All terms in the same direction can use SQL row-value comparison
	// (a, b) < (?, ?), which database optimizers can turn into an index range
	// scan; mixed ASC/DESC falls back to the OR-of-AND expansion below.
	if len(o.Terms) > 0 {
		allDesc := true
		allAsc := true
		cols := make([]string, len(o.Terms))
		for i, term := range o.Terms {
			allDesc = allDesc && term.Desc
			allAsc = allAsc && !term.Desc
			cols[i] = term.quoted(dialector)
		}
		if allDesc || allAsc {
			op := ">"
			if allDesc {
				op = "<"
			}
			marks := make([]string, len(o.Terms))
			for i := range marks {
				marks[i] = "?"
			}
			return "(" + strings.Join(cols, ", ") + ") " + op + " (" + strings.Join(marks, ", ") + ")", decoded, nil
		}
	}
	clauses := make([]string, 0, len(o.Terms))
	args := make([]any, 0, len(o.Terms)*(len(o.Terms)+1)/2)
	for i, term := range o.Terms {
		parts := make([]string, 0, i+1)
		for j := 0; j < i; j++ {
			parts = append(parts, o.Terms[j].quoted(dialector)+" = ?")
			args = append(args, decoded[j])
		}
		op := ">"
		if term.Desc {
			op = "<"
		}
		parts = append(parts, term.quoted(dialector)+" "+op+" ?")
		args = append(args, decoded[i])
		clauses = append(clauses, "("+strings.Join(parts, " AND ")+")")
	}
	return "(" + strings.Join(clauses, " OR ") + ")", args, nil
}

func encodeCursorItem(ctx context.Context, order cursorOrder, item any) (string, error) {
	rv := reflect.ValueOf(item)
	if !rv.IsValid() {
		return "", errors.New("database: cannot encode cursor for nil item")
	}
	values := make([]cursorValue, len(order.Terms))
	for i, term := range order.Terms {
		raw, _ := term.Field.ValueOf(ctx, rv)
		cv, err := encodeCursorValue(raw, term.FieldName)
		if err != nil {
			return "", err
		}
		values[i] = cv
	}
	payload, err := json.Marshal(cursorToken{Version: cursorTokenVersion, Order: order.Signature, Values: values})
	if err != nil {
		return "", fmt.Errorf("database: encode cursor: %w", err)
	}
	token := base64.RawURLEncoding.EncodeToString(payload)
	if len(token) > maxCursorTokenBytes {
		return "", fmt.Errorf("database: cursor too large (%d bytes; sort on compact columns)", len(token))
	}
	return token, nil
}

func encodeCursorValue(raw any, column string) (cursorValue, error) {
	if raw == nil {
		return cursorValue{}, fmt.Errorf("database: cursor column %q is NULL; cursor pagination requires non-NULL sort columns", column)
	}
	rv := reflect.ValueOf(raw)
	for rv.IsValid() && (rv.Kind() == reflect.Pointer || rv.Kind() == reflect.Interface) {
		if rv.IsNil() {
			return cursorValue{}, fmt.Errorf("database: cursor column %q is NULL; cursor pagination requires non-NULL sort columns", column)
		}
		rv = rv.Elem()
	}
	if !rv.IsValid() {
		return cursorValue{}, fmt.Errorf("database: cursor column %q is NULL; cursor pagination requires non-NULL sort columns", column)
	}
	if rv.Type() == reflect.TypeOf(time.Time{}) {
		t := rv.Interface().(time.Time)
		// Preserve the scanned location/offset. SQLite stores time.Time as
		// offset-bearing text and compares it lexicographically; normalizing
		// to UTC would make keyset comparisons miss rows on non-UTC hosts.
		return cursorValue{Kind: "time", Value: t.Format(time.RFC3339Nano)}, nil
	}
	switch rv.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return cursorValue{Kind: "int", Value: strconv.FormatInt(rv.Int(), 10)}, nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return cursorValue{Kind: "uint", Value: strconv.FormatUint(rv.Uint(), 10)}, nil
	case reflect.Float32, reflect.Float64:
		f := rv.Float()
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return cursorValue{}, fmt.Errorf("database: cursor column %q cannot sort on NaN/Inf", column)
		}
		return cursorValue{Kind: "float", Value: strconv.FormatFloat(f, 'g', -1, 64)}, nil
	case reflect.String:
		s := rv.String()
		if len(s) > maxCursorTokenBytes/2 {
			return cursorValue{}, fmt.Errorf("database: cursor string column %q is too large", column)
		}
		return cursorValue{Kind: "string", Value: s}, nil
	case reflect.Bool:
		return cursorValue{Kind: "bool", Value: strconv.FormatBool(rv.Bool())}, nil
	case reflect.Slice:
		if rv.Type().Elem().Kind() == reflect.Uint8 {
			if rv.IsNil() {
				return cursorValue{}, fmt.Errorf("database: cursor column %q is NULL; cursor pagination requires non-NULL sort columns", column)
			}
			return cursorValue{Kind: "bytes", Value: base64.RawURLEncoding.EncodeToString(rv.Bytes())}, nil
		}
	}
	return cursorValue{}, fmt.Errorf("database: unsupported cursor column type %T for %q (use offset pagination or a basic scalar/time column)", raw, column)
}

func decodeCursorValue(cv cursorValue, column string) (any, error) {
	switch cv.Kind {
	case "int":
		v, err := strconv.ParseInt(cv.Value, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("database: invalid cursor int for %q: %w", column, err)
		}
		return v, nil
	case "uint":
		v, err := strconv.ParseUint(cv.Value, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("database: invalid cursor uint for %q: %w", column, err)
		}
		return v, nil
	case "float":
		v, err := strconv.ParseFloat(cv.Value, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			if err == nil {
				err = errors.New("non-finite value")
			}
			return nil, fmt.Errorf("database: invalid cursor float for %q: %w", column, err)
		}
		return v, nil
	case "string":
		return cv.Value, nil
	case "bool":
		v, err := strconv.ParseBool(cv.Value)
		if err != nil {
			return nil, fmt.Errorf("database: invalid cursor bool for %q: %w", column, err)
		}
		return v, nil
	case "time":
		v, err := time.Parse(time.RFC3339Nano, cv.Value)
		if err != nil {
			return nil, fmt.Errorf("database: invalid cursor time for %q: %w", column, err)
		}
		return v, nil
	case "bytes":
		v, err := base64.RawURLEncoding.DecodeString(cv.Value)
		if err != nil {
			return nil, fmt.Errorf("database: invalid cursor bytes for %q: %w", column, err)
		}
		return v, nil
	default:
		return nil, fmt.Errorf("database: invalid cursor value kind %q for %q", cv.Kind, column)
	}
}

func decodeCursorToken(token string) (*cursorToken, error) {
	if len(token) > maxCursorTokenBytes {
		return nil, errors.New("database: cursor token too large")
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return nil, fmt.Errorf("database: invalid cursor encoding: %w", err)
	}
	var tok cursorToken
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&tok); err != nil {
		return nil, fmt.Errorf("database: invalid cursor payload: %w", err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return nil, errors.New("database: invalid cursor payload: trailing data")
	}
	if tok.Version != cursorTokenVersion {
		return nil, fmt.Errorf("database: unsupported cursor version %d", tok.Version)
	}
	if tok.Order == "" {
		return nil, errors.New("database: cursor missing order signature")
	}
	return &tok, nil
}
