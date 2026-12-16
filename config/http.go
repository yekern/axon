package config

// HttpClientConfig holds the outbound HTTP client settings.
type HttpClientConfig struct {
	Timeout        int    `mapstructure:"timeout"`
	ConnectTimeout int    `mapstructure:"connect_timeout"`
	Retry          int    `mapstructure:"retry"`
	RetryWait      string `mapstructure:"retry_wait"`
	RetryMaxWait   string `mapstructure:"retry_max_wait"`
	MaxIdleConns   int    `mapstructure:"max_idle_conns"`
	MaxIdlePerHost int    `mapstructure:"max_idle_conns_per_host"`
	SkipVerify     bool   `mapstructure:"skip_verify"`
}

// CorsConfig holds the CORS middleware settings.
type CorsConfig struct {
	AllowedOrigins   []string `mapstructure:"allowed_origins"`
	AllowedMethods   []string `mapstructure:"allowed_methods"`
	AllowedHeaders   []string `mapstructure:"allowed_headers"`
	ExposedHeaders   []string `mapstructure:"exposed_headers"`
	AllowCredentials bool     `mapstructure:"allow_credentials"`
	MaxAge           int      `mapstructure:"max_age"`
}

// RateLimitConfig holds the rate-limit middleware settings.
type RateLimitConfig struct {
	Enabled    bool   `mapstructure:"enabled"`
	Driver     string `mapstructure:"driver"` // memory|redis
	Requests   int    `mapstructure:"requests"`
	Window     string `mapstructure:"window"`
	KeyBy      string `mapstructure:"key_by"` // ip|user|ip+user
	TrustProxy bool   `mapstructure:"trust_proxy"`
}
