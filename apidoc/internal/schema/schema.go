package schema

import (
	"encoding"
	"fmt"
	"path"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"
)

type fieldInfo struct {
	Name        string
	Description string
	Example     string
	Required    bool
	Schema      map[string]any
}

// QueryParameter is the schema-layer description of a query parameter.
type QueryParameter struct {
	Name        string
	Description string
	Required    bool
	Schema      any
}

// Builder owns the reflection-to-schema state for one OpenAPI document.
type Builder struct {
	Schemas   map[string]any
	TypeNames map[reflect.Type]string
	Names     map[string]reflect.Type
}

// NewBuilder creates an empty schema builder.
func NewBuilder() *Builder {
	return &Builder{
		Schemas:   map[string]any{},
		TypeNames: map[reflect.Type]string{},
		Names:     map[string]reflect.Type{},
	}
}

// ModelSchema builds the schema for a top-level request/response model. A
// pointer passed as a model is dereferenced (top-level bodies are not marked
// nullable).
func (b *Builder) ModelSchema(model any) (any, error) {
	if model == nil {
		return map[string]any{}, nil
	}
	t := reflect.TypeOf(model)
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return b.TypeSchema(t)
}

func (b *Builder) TypeSchema(t reflect.Type) (map[string]any, error) {
	if t == nil {
		return map[string]any{}, nil
	}
	textMarshaler := reflect.TypeOf((*encoding.TextMarshaler)(nil)).Elem()
	timeType := reflect.TypeOf(time.Time{})
	if t == timeType {
		return map[string]any{"type": "string", "format": "date-time"}, nil
	}
	if t.Kind() == reflect.Pointer {
		elem := t.Elem()
		if elem == timeType {
			return nullableSchema(map[string]any{"type": "string", "format": "date-time"}), nil
		}
		if elem.PkgPath() == "encoding/json" && elem.Name() == "Number" {
			return nullableSchema(map[string]any{"type": "number"}), nil
		}
		if elem.PkgPath() == "encoding/json" && elem.Name() == "RawMessage" {
			return nullableSchema(map[string]any{}), nil
		}
		// json.Marshal/encoding/json checks whether the pointer type itself
		// implements TextMarshaler before dereferencing; preserve that wire
		// format (JSON string) in the schema.
		if t.Implements(textMarshaler) {
			return nullableSchema(map[string]any{"type": "string"}), nil
		}
		s, err := b.TypeSchema(elem)
		if err != nil {
			return nil, err
		}
		return nullableSchema(s), nil
	}
	if t.PkgPath() == "encoding/json" && t.Name() == "Number" {
		return map[string]any{"type": "number"}, nil
	}
	if t.PkgPath() == "encoding/json" && t.Name() == "RawMessage" {
		return map[string]any{}, nil
	}
	if t.Implements(textMarshaler) {
		return map[string]any{"type": "string"}, nil
	}
	switch t.Kind() {
	case reflect.Bool:
		return map[string]any{"type": "boolean"}, nil
	case reflect.Int, reflect.Int64:
		return map[string]any{"type": "integer", "format": "int64"}, nil
	case reflect.Int8, reflect.Int16, reflect.Int32:
		return map[string]any{"type": "integer", "format": "int32"}, nil
	case reflect.Uint, reflect.Uint64, reflect.Uintptr:
		return map[string]any{"type": "integer", "format": "int64", "minimum": 0}, nil
	case reflect.Uint8, reflect.Uint16, reflect.Uint32:
		return map[string]any{"type": "integer", "format": "int32", "minimum": 0}, nil
	case reflect.Float32:
		return map[string]any{"type": "number", "format": "float"}, nil
	case reflect.Float64:
		return map[string]any{"type": "number", "format": "double"}, nil
	case reflect.String:
		return map[string]any{"type": "string"}, nil
	case reflect.Slice, reflect.Array:
		// encoding/json base64-encodes []byte (including named byte slices),
		// but [N]byte arrays encode as JSON arrays of numbers.
		if t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.Uint8 {
			return map[string]any{"type": "string", "format": "byte"}, nil
		}
		items, err := b.TypeSchema(t.Elem())
		if err != nil {
			return nil, err
		}
		return map[string]any{"type": "array", "items": items}, nil
	case reflect.Map:
		if t.Key().Kind() != reflect.String && !t.Key().Implements(textMarshaler) {
			return nil, fmt.Errorf("map key type %s is not a string", t.Key())
		}
		values, err := b.TypeSchema(t.Elem())
		if err != nil {
			return nil, err
		}
		return map[string]any{"type": "object", "additionalProperties": values}, nil
	case reflect.Interface:
		return map[string]any{}, nil
	case reflect.Struct:
		if t.Name() == "" {
			return b.structSchema(t)
		}
		return b.componentSchema(t)
	default:
		return nil, fmt.Errorf("unsupported Go type %s for OpenAPI schema", t)
	}
}

func (b *Builder) componentSchema(t reflect.Type) (map[string]any, error) {
	if name, ok := b.TypeNames[t]; ok {
		return map[string]any{"$ref": "#/components/schemas/" + name}, nil
	}
	base := sanitizeComponentName(t)
	name := base
	if existing, ok := b.Names[name]; ok && existing != t {
		pkgBase := path.Base(t.PkgPath())
		if pkgBase != "." && pkgBase != "" {
			name = sanitizeName(pkgBase) + "_" + base
		}
		for i := 2; ; i++ {
			if existing, ok := b.Names[name]; !ok || existing == t {
				break
			}
			name = fmt.Sprintf("%s_%d", base, i)
		}
	}
	b.TypeNames[t] = name
	b.Names[name] = t
	schema, err := b.structSchema(t)
	if err != nil {
		delete(b.TypeNames, t)
		delete(b.Names, name)
		return nil, err
	}
	b.Schemas[name] = schema
	return map[string]any{"$ref": "#/components/schemas/" + name}, nil
}

func (b *Builder) structSchema(t reflect.Type) (map[string]any, error) {
	cols, err := b.structFields(t)
	if err != nil {
		return nil, err
	}
	props := make(map[string]any, len(cols))
	var required []string
	for _, f := range cols {
		props[f.Name] = f.Schema
		if f.Required {
			required = append(required, f.Name)
		}
	}
	out := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		out["required"] = required
	}
	return out, nil
}

type fieldCandidate struct {
	depth  int
	tagged bool
	order  int
	field  fieldInfo
}

func (b *Builder) structFields(t reflect.Type) ([]fieldInfo, error) {
	candidates := map[string][]fieldCandidate{}
	order := 0
	var walk func(rt reflect.Type, depth int, stack map[reflect.Type]bool) error
	walk = func(rt reflect.Type, depth int, stack map[reflect.Type]bool) error {
		for rt.Kind() == reflect.Pointer {
			rt = rt.Elem()
		}
		if rt.Kind() != reflect.Struct || stack[rt] {
			return nil
		}
		stack[rt] = true
		defer delete(stack, rt)
		for i := 0; i < rt.NumField(); i++ {
			sf := rt.Field(i)
			if sf.PkgPath != "" && !sf.Anonymous {
				continue
			}
			parsedName, opts := parseTag(sf.Tag.Get("json"))
			if parsedName == "-" {
				continue
			}
			// Match encoding/json: an anonymous struct is promoted whenever
			// the parsed tag name is empty, including option-only tags such
			// as `json:",omitempty"`.
			if sf.Anonymous && parsedName == "" {
				ft := sf.Type
				for ft.Kind() == reflect.Pointer {
					ft = ft.Elem()
				}
				if ft.Kind() == reflect.Struct && ft != reflect.TypeOf(time.Time{}) {
					if err := walk(ft, depth+1, stack); err != nil {
						return err
					}
					continue
				}
			}
			name := parsedName
			if name == "" {
				name = sf.Name
			}
			fieldType := sf.Type
			schema, err := b.TypeSchema(fieldType)
			if err != nil {
				return fmt.Errorf("field %s.%s: %w", rt.Name(), sf.Name, err)
			}
			required := applyValidate(schema, sf.Tag.Get("validate"))
			desc := strings.TrimSpace(sf.Tag.Get("doc"))
			var example any
			if ex := strings.TrimSpace(sf.Tag.Get("example")); ex != "" {
				example = exampleValue(fieldType, ex)
			}
			schema = annotateSchema(schema, desc, example)
			_ = opts
			candidates[name] = append(candidates[name], fieldCandidate{
				depth:  depth,
				tagged: parsedName != "",
				order:  order,
				field: fieldInfo{
					Name:        name,
					Description: desc,
					Required:    required,
					Schema:      schema,
				},
			})
			order++
		}
		return nil
	}
	if err := walk(t, 0, map[reflect.Type]bool{}); err != nil {
		return nil, err
	}
	resolved := make([]fieldCandidate, 0, len(candidates))
	for _, list := range candidates {
		minDepth := list[0].depth
		for _, c := range list[1:] {
			if c.depth < minDepth {
				minDepth = c.depth
			}
		}
		atMin := make([]fieldCandidate, 0, len(list))
		for _, c := range list {
			if c.depth == minDepth {
				atMin = append(atMin, c)
			}
		}
		if len(atMin) > 1 {
			tagged := make([]fieldCandidate, 0, len(atMin))
			for _, c := range atMin {
				if c.tagged {
					tagged = append(tagged, c)
				}
			}
			if len(tagged) > 0 {
				atMin = tagged
			}
		}
		// Equal-depth ambiguous fields are omitted, matching encoding/json.
		if len(atMin) == 1 {
			resolved = append(resolved, atMin[0])
		}
	}
	sort.Slice(resolved, func(i, j int) bool { return resolved[i].order < resolved[j].order })
	out := make([]fieldInfo, len(resolved))
	for i, c := range resolved {
		out[i] = c.field
	}
	return out, nil
}

func (b *Builder) QueryParameters(model any) ([]QueryParameter, error) {
	t := reflect.TypeOf(model)
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct {
		return nil, fmt.Errorf("query model must be a struct, got %v", t)
	}
	fields, err := b.structFieldsForQuery(t)
	if err != nil {
		return nil, err
	}
	params := make([]QueryParameter, 0, len(fields))
	for _, f := range fields {
		params = append(params, QueryParameter{
			Name:        f.Name,
			Description: f.Description,
			Required:    f.Required,
			Schema:      f.Schema,
		})
	}
	return params, nil
}

func (b *Builder) structFieldsForQuery(t reflect.Type) ([]fieldInfo, error) {
	var out []fieldInfo
	seen := map[string]bool{}
	var walk func(rt reflect.Type, stack map[reflect.Type]bool) error
	walk = func(rt reflect.Type, stack map[reflect.Type]bool) error {
		for rt.Kind() == reflect.Pointer {
			rt = rt.Elem()
		}
		if rt.Kind() != reflect.Struct || stack[rt] {
			return nil
		}
		stack[rt] = true
		defer delete(stack, rt)
		for i := 0; i < rt.NumField(); i++ {
			sf := rt.Field(i)
			if sf.PkgPath != "" && !sf.Anonymous {
				continue
			}
			name := firstTagName(sf.Tag.Get("query"), sf.Tag.Get("form"), sf.Tag.Get("json"))
			if name == "-" {
				continue
			}
			if sf.Anonymous && name == "" {
				ft := sf.Type
				for ft.Kind() == reflect.Pointer {
					ft = ft.Elem()
				}
				if ft.Kind() == reflect.Struct && ft != reflect.TypeOf(time.Time{}) {
					if err := walk(ft, stack); err != nil {
						return err
					}
					continue
				}
			}
			if name == "" {
				name = sf.Name
			}
			schema, err := b.TypeSchema(sf.Type)
			if err != nil {
				return fmt.Errorf("query field %s.%s: %w", rt.Name(), sf.Name, err)
			}
			required := applyValidate(schema, sf.Tag.Get("validate"))
			desc := strings.TrimSpace(sf.Tag.Get("doc"))
			var example any
			if ex := strings.TrimSpace(sf.Tag.Get("example")); ex != "" {
				example = exampleValue(sf.Type, ex)
			}
			schema = annotateSchema(schema, desc, example)
			if seen[name] {
				continue
			}
			seen[name] = true
			out = append(out, fieldInfo{Name: name, Description: desc, Required: required, Schema: schema})
		}
		return nil
	}
	if err := walk(t, map[reflect.Type]bool{}); err != nil {
		return nil, err
	}
	return out, nil
}

func nullableSchema(s map[string]any) map[string]any {
	if s == nil {
		return map[string]any{"nullable": true}
	}
	if _, ok := s["$ref"]; ok {
		return map[string]any{"allOf": []any{s}, "nullable": true}
	}
	out := make(map[string]any, len(s)+1)
	for k, v := range s {
		out[k] = v
	}
	out["nullable"] = true
	return out
}

func parseTag(tag string) (name string, opts []string) {
	if tag == "" {
		return "", nil
	}
	parts := strings.Split(tag, ",")
	return parts[0], parts[1:]
}

func firstTagName(tags ...string) string {
	for _, tag := range tags {
		name, _ := parseTag(tag)
		if name != "" {
			return name
		}
	}
	return ""
}

func sanitizeComponentName(t reflect.Type) string {
	return sanitizeName(t.Name())
}

func sanitizeName(name string) string {
	if name == "" {
		name = "Object"
	}
	var b strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		out = "Object"
	}
	if out[0] >= '0' && out[0] <= '9' {
		out = "_" + out
	}
	return out
}

func exampleValue(t reflect.Type, raw string) any {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Bool:
		if v, err := strconv.ParseBool(raw); err == nil {
			return v
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil {
			return v
		}
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if v, err := strconv.ParseUint(raw, 10, 64); err == nil {
			return v
		}
	case reflect.Float32, reflect.Float64:
		if v, err := strconv.ParseFloat(raw, 64); err == nil {
			return v
		}
	case reflect.String:
		return raw
	}
	if t == reflect.TypeOf(time.Time{}) {
		if parsed, err := time.Parse(time.RFC3339, raw); err == nil {
			return parsed.Format(time.RFC3339)
		}
	}
	return raw
}

func applyValidate(schema map[string]any, tag string) bool {
	if strings.TrimSpace(tag) == "" {
		return false
	}
	required := false
	typeName, _ := schema["type"].(string)
	for _, raw := range strings.Split(tag, ",") {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		key, val, hasVal := strings.Cut(raw, "=")
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		switch key {
		case "required":
			required = true
		case "omitempty":
		case "email":
			schema["format"] = "email"
		case "url":
			schema["format"] = "uri"
		case "uuid", "uuid3", "uuid4", "uuid5":
			schema["format"] = "uuid"
		case "numeric":
			// Match go-playground/validator numericRegexString.
			schema["pattern"] = `^[-+]?[0-9]+(?:\.[0-9]+)?$`
		case "alpha":
			schema["pattern"] = `^[A-Za-z]+$`
		case "alphanum":
			schema["pattern"] = `^[A-Za-z0-9]+$`
		case "min", "max", "len", "gte", "lte", "gt", "lt":
			if !hasVal {
				continue
			}
			applyBound(schema, typeName, key, val)
		case "oneof":
			if !hasVal {
				continue
			}
			parts := strings.Fields(val)
			if len(parts) > 0 {
				enum := make([]any, 0, len(parts))
				for _, p := range parts {
					enum = append(enum, convertEnumValue(typeName, p))
				}
				schema["enum"] = enum
			}
		}
	}
	return required
}

func applyBound(schema map[string]any, typeName, key, val string) {
	switch typeName {
	case "string":
		n, err := strconv.Atoi(val)
		if err != nil {
			return
		}
		switch key {
		case "min":
			schema["minLength"] = n
		case "max":
			schema["maxLength"] = n
		case "len":
			schema["minLength"] = n
			schema["maxLength"] = n
		case "gte":
			schema["minLength"] = n
		case "lte":
			schema["maxLength"] = n
		case "gt":
			schema["minLength"] = n + 1
		case "lt":
			if n > 0 {
				schema["maxLength"] = n - 1
			}
		}
	case "integer", "number":
		f, err := strconv.ParseFloat(val, 64)
		if err != nil {
			return
		}
		if typeName == "integer" {
			f = float64(int64(f))
		}
		switch key {
		case "min", "gte":
			schema["minimum"] = f
		case "max", "lte":
			schema["maximum"] = f
		case "gt":
			schema["minimum"] = f
			schema["exclusiveMinimum"] = true
		case "lt":
			schema["maximum"] = f
			schema["exclusiveMaximum"] = true
		case "len":
			n := int64(f)
			schema["minimum"] = n
			schema["maximum"] = n
		}
	case "array":
		n, err := strconv.Atoi(val)
		if err != nil {
			return
		}
		switch key {
		case "min":
			schema["minItems"] = n
		case "max":
			schema["maxItems"] = n
		case "len":
			schema["minItems"] = n
			schema["maxItems"] = n
		case "gte":
			schema["minItems"] = n
		case "lte":
			schema["maxItems"] = n
		case "gt":
			schema["minItems"] = n + 1
		case "lt":
			if n > 0 {
				schema["maxItems"] = n - 1
			}
		}
	case "object":
		n, err := strconv.Atoi(val)
		if err != nil {
			return
		}
		switch key {
		case "min", "gte":
			schema["minProperties"] = n
		case "max", "lte":
			schema["maxProperties"] = n
		case "len":
			schema["minProperties"] = n
			schema["maxProperties"] = n
		}
	}
}

// annotateSchema applies description/example metadata. OpenAPI 3.0 Reference
// Objects ignore sibling properties, so a $ref schema is wrapped in allOf
// before annotations are attached.
func annotateSchema(schema map[string]any, desc string, example any) map[string]any {
	if desc == "" && example == nil {
		return schema
	}
	if _, isRef := schema["$ref"]; isRef {
		schema = map[string]any{"allOf": []any{schema}}
	}
	if desc != "" {
		schema["description"] = desc
	}
	if example != nil {
		schema["example"] = example
	}
	return schema
}

func convertEnumValue(typeName, raw string) any {
	switch typeName {
	case "integer":
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil {
			return v
		}
	case "number":
		if v, err := strconv.ParseFloat(raw, 64); err == nil {
			return v
		}
	case "boolean":
		if v, err := strconv.ParseBool(raw); err == nil {
			return v
		}
	}
	return raw
}
