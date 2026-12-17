package config

// CookieConfig holds the default attributes for business cookies written via
// the cookie package (cookie.md). Session cookies keep their own session.*
// settings under SessionConfig.
type CookieConfig struct {
	Path     string `mapstructure:"path"`
	Domain   string `mapstructure:"domain"`
	Secure   bool   `mapstructure:"secure"`
	HttpOnly bool   `mapstructure:"http_only"`
	SameSite string `mapstructure:"same_site"` // lax|strict|none
	MaxAge   int    `mapstructure:"max_age"`   // seconds; 0 = session cookie
}
