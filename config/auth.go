package config

// JWTConfig holds the JWT signing/validation settings.
type JWTConfig struct {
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
