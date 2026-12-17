package config

// DefaultScalarJSURL is the pinned Scalar standalone bundle used by the
// generated API docs page when api_docs.scalar_js_url is not overridden.
// Production/air-gapped deployments should download this pinned asset and
// point scalar_js_url at a self-hosted path (e.g. /scalar/standalone.js).
const DefaultScalarJSURL = "https://cdn.jsdelivr.net/npm/@scalar/api-reference@1.88.2/dist/browser/standalone.js"

// APIDocsConfig controls generated OpenAPI docs and the optional Scalar UI.
type APIDocsConfig struct {
	Enabled     bool   `mapstructure:"enabled"`
	Path        string `mapstructure:"path"`          // Scalar UI route
	SpecPath    string `mapstructure:"spec_path"`     // OpenAPI JSON route
	UI          string `mapstructure:"ui"`            // scalar|none
	ScalarJSURL string `mapstructure:"scalar_js_url"` // Scalar standalone script URL/path
	Title       string `mapstructure:"title"`         // defaults to <app name> API
	Description string `mapstructure:"description"`
}
