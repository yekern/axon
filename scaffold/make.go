package scaffold

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// nameRe restricts a make name to identifier-safe characters (no '/', '\', or
// '.'), so a name can never traverse out of the project directory.
var nameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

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
	Package  string
	FileName string // snake_case
	TypeName string // PascalCase
	Fields   []Field
}

type kindSpec struct {
	template string
	target   string
	ext      string
	pkg      string
}

var kinds = map[string]kindSpec{
	"model":      {"model.go.tmpl", "internal/models", ".go", "models"},
	"handler":    {"handler.go.tmpl", "internal/handlers", ".go", "handlers"},
	"service":    {"service.go.tmpl", "internal/services", ".go", "services"},
	"provider":   {"provider.go.tmpl", "app/providers", ".go", "providers"},
	"middleware": {"middleware.go.tmpl", "app/middleware", ".go", "middleware"},
	"factory":    {"factory.go.tmpl", "database/factories", ".go", "factories"},
	"seeder":     {"seeder.go.tmpl", "database/seeders", ".go", "seeders"},
}

// Kinds lists the supported make kinds.
func Kinds() []string {
	return []string{"model", "handler", "service", "provider", "migration", "middleware", "factory", "seeder"}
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
	if name == "" {
		return fmt.Errorf("scaffold: name is empty")
	}
	if !nameRe.MatchString(name) {
		return fmt.Errorf("scaffold: invalid name %q (must match %s)", name, nameRe)
	}
	if _, err := DetectProject(dir); err != nil {
		return err
	}

	data := makeData{
		FileName: toSnake(name),
		TypeName: toPascal(name),
	}

	if kind == "migration" {
		ts := time.Now().Format("20060102150405.000000") // microsecond → unique version
		for _, dirn := range []string{"up", "down"} {
			src := "templates/make/migration." + dirn + ".sql.tmpl"
			dst := filepath.Join(dir, "migrations", fmt.Sprintf("%s_%s.%s.sql", ts, data.FileName, dirn))
			if err := renderMake(src, dst, data); err != nil {
				return err
			}
		}
		return nil
	}

	spec, ok := kinds[kind]
	if !ok {
		return fmt.Errorf("scaffold: unknown kind %q (want one of %s)", kind, strings.Join(Kinds(), "/"))
	}
	data.Package = spec.pkg
	if kind == "model" {
		fields, err := ParseFields(fieldsSpec)
		if err != nil {
			return err
		}
		data.Fields = fields
	}
	return renderMake("templates/make/"+spec.template, filepath.Join(dir, spec.target, data.FileName+spec.ext), data)
}

func renderMake(src, dst string, data makeData) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return render(src, dst, data)
}
