package config

// JWTConfig holds the named JWT guards (multi-guard). Independent account
// systems (admin/api/…) are separate guards, each with its own
// secret/issuer/audience/TTL. Routes select a guard via Route.Guard(name);
// the default guard is used when no guard is named.
type JWTConfig struct {
	Enabled *bool                     `mapstructure:"enabled"` // nil/true enabled; false skips JWT assembly/serve auth
	Default string                    `mapstructure:"default"` // default guard name ("" → "default")
	Secret  string                    `mapstructure:"secret"`  // shorthand: default guard secret when Guards is empty
	Guards  map[string]JWTGuardConfig `mapstructure:"guards"`  // named guards
}

// IsEnabled reports whether JWT assembly is enabled (nil defaults to true).
func (c JWTConfig) IsEnabled() bool { return c.Enabled == nil || *c.Enabled }

// JWTGuardConfig is one guard's signing/validation settings. Algo/TTL/
// RefreshTTL default to HS256/2h/720h when empty; Secret is required (32+
// bytes).
type JWTGuardConfig struct {
	Secret     string `mapstructure:"secret"`
	Algo       string `mapstructure:"algo"` // HS256|HS384|HS512
	Issuer     string `mapstructure:"issuer"`
	Audience   string `mapstructure:"audience"`
	TTL        string `mapstructure:"ttl"`
	RefreshTTL string `mapstructure:"refresh_ttl"`
}

// SessionConfig holds the server-side session settings.
type SessionConfig struct {
	CookieName string `mapstructure:"cookie_name"`
	TTL        int    `mapstructure:"ttl"`
	HttpOnly   bool   `mapstructure:"http_only"`
	Secure     bool   `mapstructure:"secure"`
	SameSite   string `mapstructure:"same_site"` // lax|strict|none
	Domain     string `mapstructure:"domain"`
	Path       string `mapstructure:"path"`
}

// CsrfConfig holds the CSRF middleware settings.
type CsrfConfig struct {
	Enabled     bool     `mapstructure:"enabled"`
	HeaderName  string   `mapstructure:"header_name"`
	FieldName   string   `mapstructure:"field_name"`
	SafeMethods []string `mapstructure:"safe_methods"`
}
