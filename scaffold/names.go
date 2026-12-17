package scaffold

import "github.com/yekern/axon/util"

// toSnake converts a name to snake_case (PascalCase, camelCase, snake_case,
// kebab-case and space-separated inputs are normalized).
func toSnake(s string) string {
	return util.ToSnakeCase(s)
}

// toPascal converts a name to PascalCase (snake_case input → CamelCase; an
// already-PascalCase input is preserved).
func toPascal(s string) string {
	return util.ToPascalCase(s)
}
