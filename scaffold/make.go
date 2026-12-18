package scaffold

import (
	"fmt"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// nameRe restricts a make name to identifier-safe characters (no '/', '\', or
// '.'), so a name can never traverse out of the project directory. A leading
// letter is required: names starting with '_' would produce Go-ignored files.
var nameRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)

// dirSegmentRe restricts subdirectory segments to lowercase Go identifiers so
// every generated path stays inside the kind's target directory and the
// last segment is a valid package name.
var dirSegmentRe = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// splitMakeName splits an optional "<dir>/" prefix from a make name. Every Go
// kind accepts a subdirectory; migration stays flat because goose only reads
// the migration directory root (database/migrations/*.sql). pkg is the package name for
// subdirectory output (the last directory segment); it is empty for the flat
// root case.
func splitMakeName(kind, name string) (subdir, base, pkg string, err error) {
	if name == "" {
		return "", "", "", fmt.Errorf("scaffold: name is empty")
	}
	if strings.Contains(name, `\`) {
		return "", "", "", fmt.Errorf("scaffold: invalid name %q (backslash is not allowed)", name)
	}
	parts := strings.Split(name, "/")
	base = parts[len(parts)-1]
	if len(parts) > 1 {
		if kind == "migration" {
			return "", "", "", fmt.Errorf("scaffold: make migration does not support subdirectories (goose reads database/migrations/*.sql at the root)")
		}
		dirs := parts[:len(parts)-1]
		for _, seg := range dirs {
			if !dirSegmentRe.MatchString(seg) || token.IsKeyword(seg) {
				return "", "", "", fmt.Errorf("scaffold: invalid subdirectory %q (use lowercase Go identifier segments such as admin or api/v1)", seg)
			}
		}
		subdir = strings.Join(dirs, "/")
		pkg = dirs[len(dirs)-1]
	}
	if !nameRe.MatchString(base) {
		return "", "", "", fmt.Errorf("scaffold: invalid name %q (must match %s)", base, nameRe)
	}
	return subdir, base, pkg, nil
}

// Field is a parsed model field (name:type from --fields).
type Field struct {
	Name   string // PascalCase Go field name
	Type   string // Go type
	Column string // snake_case gorm/json column
}

// ParseFields parses a "name:type name:type" spec into fields.
func ParseFields(spec string) ([]Field, error) {
	if strings.TrimSpace(spec) == "" {
		return nil, nil
	}
	var fields []Field
	for _, part := range strings.Fields(spec) {
		kv := strings.SplitN(part, ":", 2)
		if len(kv) != 2 || kv[0] == "" || kv[1] == "" {
			return nil, fmt.Errorf("scaffold: invalid field %q (want name:type)", part)
		}
		fields = append(fields, Field{Name: toPascal(kv[0]), Type: kv[1], Column: toSnake(kv[0])})
	}
	return fields, nil
}

// makeData is the substitution context for a make template.
type makeData struct {
	Package     string
	Module      string // go module path from go.mod
	Subdir      string // optional slash-separated subdirectory under the kind's target
	ImportPath  string // generated package import path (for wiring comments)
	ModelImport string // models package import path matching Subdir (for repository)
	FileName    string // snake_case
	TypeName    string // PascalCase
	ResourceKey string // canonical auth policy resource key (letters/digits lowercase)
	Fields      []Field
	Imports     []string // extra imports required by field types (e.g. time)
}

// canonicalResourceKey mirrors auth's policy key canonicalization so generated
// policy registrations always match auth.Can's type lookup (UserProfile and
// user_profile both canonicalize to userprofile).
func canonicalResourceKey(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}

var fieldPkgRe = regexp.MustCompile(`\b([a-z][A-Za-z0-9_]*)\.`)

// modelImports derives the imports needed by model field types. Only the
// standard time package is accepted among qualified types; anything else would
// generate uncompilable code, so fail before writing.
func modelImports(fields []Field) ([]string, error) {
	hasTime := false
	for _, f := range fields {
		for _, m := range fieldPkgRe.FindAllStringSubmatch(f.Type, -1) {
			switch m[1] {
			case "time":
				hasTime = true
			default:
				return nil, fmt.Errorf("scaffold: unsupported package %q in field type %q", m[1], f.Type)
			}
		}
	}
	if hasTime {
		return []string{"time"}, nil
	}
	return nil, nil
}

type kindSpec struct {
	template string
	target   string
	prefix   string
	suffix   string
	ext      string
	pkg      string
}

var kinds = map[string]kindSpec{
	"model":        {"model.go.tmpl", "internal/models", "", "", ".go", "models"},
	"repository":   {"repository.go.tmpl", "internal/repositories", "", "", ".go", "repositories"},
	"handler":      {"handler.go.tmpl", "internal/handlers", "", "", ".go", "handlers"},
	"test":         {"test.go.tmpl", "internal/handlers", "", "_test", ".go", "handlers"},
	"service":      {"service.go.tmpl", "internal/services", "", "", ".go", "services"},
	"provider":     {"provider.go.tmpl", "app/providers", "", "", ".go", "providers"},
	"command":      {"command.go.tmpl", "app/console", "", "", ".go", "console"},
	"middleware":   {"middleware.go.tmpl", "app/middleware", "", "", ".go", "middleware"},
	"event":        {"event.go.tmpl", "internal/events", "", "", ".go", "events"},
	"listener":     {"listener.go.tmpl", "internal/listeners", "", "", ".go", "listeners"},
	"notification": {"notification.go.tmpl", "internal/notifications", "", "", ".go", "notifications"},
	"request":      {"request.go.tmpl", "internal/requests", "", "", ".go", "requests"},
	"policy":       {"policy.go.tmpl", "internal/policies", "", "", ".go", "policies"},
	"job":          {"job.go.tmpl", "internal/jobs", "", "", ".go", "jobs"},
	"task":         {"task.go.tmpl", "internal/tasks", "", "", ".go", "tasks"},
	"factory":      {"factory.go.tmpl", "database/factories", "", "", ".go", "factories"},
	"seeder":       {"seeder.go.tmpl", "database/seeders", "", "", ".go", "seeders"},
}

// Kinds lists the supported make kinds.
func Kinds() []string {
	return []string{
		"model", "repository", "handler", "test", "service", "request", "provider", "command", "middleware",
		"event", "listener", "job", "notification", "policy", "task",
		"migration", "factory", "seeder",
	}
}

// DetectProject verifies dir is a generated project (has a go.mod) and returns
// its module path.
func DetectProject(dir string) (string, error) {
	gomod := filepath.Join(dir, "go.mod")
	b, err := os.ReadFile(gomod)
	if err != nil {
		return "", fmt.Errorf("scaffold: not a project directory (no go.mod at %s)", dir)
	}
	// scaffold layout markers (scaffold.md §2)
	for _, d := range []string{"app", "internal"} {
		if fi, err := os.Stat(filepath.Join(dir, d)); err != nil || !fi.IsDir() {
			return "", fmt.Errorf("scaffold: not an axon project (missing %s/ directory)", d)
		}
	}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "module ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "module ")), nil
		}
	}
	return "", fmt.Errorf("scaffold: go.mod missing module directive")
}

// Make generates a single file of the given kind into the project rooted at
// dir. name may be snake_case or PascalCase; the file name is snake_case and
// the type name PascalCase. fieldsSpec is the --fields string (model only).
func Make(dir, kind, name, fieldsSpec string) error {
	if kind != "migration" {
		if _, ok := kinds[kind]; !ok {
			return fmt.Errorf("scaffold: unknown kind %q (want one of %s)", kind, strings.Join(Kinds(), "/"))
		}
	}
	subdir, baseName, pkg, err := splitMakeName(kind, name)
	if err != nil {
		return err
	}
	module, err := DetectProject(dir)
	if err != nil {
		return err
	}

	data := makeData{
		Module:      module,
		Subdir:      subdir,
		ModelImport: module + "/internal/models",
		FileName:    toSnake(baseName),
		TypeName:    toPascal(baseName),
	}
	if subdir != "" {
		data.ModelImport += "/" + subdir
	}
	data.ResourceKey = canonicalResourceKey(data.TypeName)
	if data.TypeName == "" {
		return fmt.Errorf("scaffold: name %q produces an empty type name", name)
	}

	if kind == "migration" {
		// Goose versions are numeric; milliseconds give a 17-digit
		// millisecond timestamp that still fits in int64. Bump past any
		// existing version so two calls in the same millisecond never
		// collide or overwrite. A per-version lock file makes the reservation
		// atomic across concurrent processes.
		now := time.Now()
		base, err := strconv.ParseInt(fmt.Sprintf("%s%03d", now.Format("20060102150405"), now.Nanosecond()/1e6), 10, 64)
		if err != nil {
			return fmt.Errorf("scaffold: migration version: %w", err)
		}
		src := "templates/make/migration.sql.tmpl"
		migrationsDir := resolveMigrationDir(dir)
		if err := os.MkdirAll(migrationsDir, 0o755); err != nil {
			return err
		}
		for {
			version, release, err := reserveMigrationVersion(migrationsDir, base)
			if err != nil {
				return err
			}
			dst := filepath.Join(migrationsDir, fmt.Sprintf("%d_%s.sql", version, data.FileName))
			out, err := renderBytes(src, dst, data)
			if err != nil {
				release()
				return err
			}
			f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
			if err != nil {
				release()
				if os.IsExist(err) {
					base = version + 1
					continue
				}
				return err
			}
			if _, err := f.Write(out); err != nil {
				_ = f.Close()
				_ = os.Remove(dst)
				release()
				return err
			}
			if err := f.Close(); err != nil {
				_ = os.Remove(dst)
				release()
				return err
			}
			release()
			return nil
		}
	}

	spec := kinds[kind]
	data.Package = spec.pkg
	if pkg != "" {
		data.Package = pkg
	}
	data.ImportPath = module + "/" + path.Join(spec.target, subdir)
	if kind == "model" || kind == "event" || kind == "request" {
		fields, err := ParseFields(fieldsSpec)
		if err != nil {
			return err
		}
		imports, err := modelImports(fields)
		if err != nil {
			return err
		}
		data.Fields = fields
		data.Imports = imports
	}
	dst := filepath.Join(dir, spec.target, subdir, spec.prefix+data.FileName+spec.suffix+spec.ext)
	if _, err := os.Stat(dst); err == nil {
		return fmt.Errorf("scaffold: %s already exists (refusing to overwrite)", dst)
	} else if !os.IsNotExist(err) {
		return err
	}
	return renderMake("templates/make/"+spec.template, dst, data)
}

// resolveMigrationDir returns the project's migration directory. New projects
// use database/migrations; projects generated by older versions keep their
// top-level migrations/ directory until it is migrated manually.
func resolveMigrationDir(projectDir string) string {
	current := filepath.Join(projectDir, "database", "migrations")
	if _, err := os.Stat(current); err == nil {
		return current
	}
	legacy := filepath.Join(projectDir, "migrations")
	if fi, err := os.Stat(legacy); err == nil && fi.IsDir() {
		return legacy
	}
	return current
}

// reserveMigrationVersion atomically claims a numeric goose version by creating
// an exclusive lock file, retrying past versions already reserved/written.
func reserveMigrationVersion(migrationsDir string, base int64) (int64, func(), error) {
	for {
		version, err := nextMigrationVersion(migrationsDir, base)
		if err != nil {
			return 0, nil, err
		}
		lockPath := filepath.Join(migrationsDir, fmt.Sprintf(".%d.lock", version))
		f, err := os.OpenFile(lockPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			if os.IsExist(err) {
				base = version + 1
				continue
			}
			return 0, nil, err
		}
		_ = f.Close()
		return version, func() { _ = os.Remove(lockPath) }, nil
	}
}

// nextMigrationVersion returns the smallest version >= base not present in
// the migration directory, keeping versions strictly increasing within a millisecond.
func nextMigrationVersion(migrationsDir string, base int64) (int64, error) {
	entries, err := os.ReadDir(migrationsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return base, nil
		}
		return 0, err
	}
	v := base
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		prefix, _, ok := strings.Cut(e.Name(), "_")
		if !ok {
			continue
		}
		n, err := strconv.ParseInt(prefix, 10, 64)
		if err != nil {
			continue
		}
		if n >= v {
			v = n + 1
		}
	}
	return v, nil
}

func renderMake(src, dst string, data makeData) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return render(src, dst, data)
}
