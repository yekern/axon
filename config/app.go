package config

// AppConfig holds app identity and run-mode settings.
type AppConfig struct {
	Name          string   `mapstructure:"name"`
	Env           string   `mapstructure:"env"`            // local|dev|production
	URL           string   `mapstructure:"url"`            // public base URL
	Key           string   `mapstructure:"key"`            // encryption key (base64, 32 bytes)
	PreviousKey   string   `mapstructure:"previous_key"`   // legacy single previous key (optional, temporary)
	PreviousKeys  []string `mapstructure:"previous_keys"`  // ordered previous keyring generations, newest first
	Timezone      string   `mapstructure:"timezone"`       // global timezone; default UTC
	IDStrategy    string   `mapstructure:"id_strategy"`    // snowflake|auto
	SnowflakeNode int64    `mapstructure:"snowflake_node"` // per-instance snowflake node id (0..1023)
}

// ServerConfig holds the HTTP server settings.
type ServerConfig struct {
	Host              string   `mapstructure:"host"`
	Port              int      `mapstructure:"port"`
	ReadTimeout       int      `mapstructure:"read_timeout"`
	WriteTimeout      int      `mapstructure:"write_timeout"`
	ReadHeaderTimeout int      `mapstructure:"read_header_timeout"`
	IdleTimeout       int      `mapstructure:"idle_timeout"`
	ShutdownTimeout   int      `mapstructure:"shutdown_timeout"`
	MaxBodyBytes      int64    `mapstructure:"max_body_bytes"`
	TrustedProxies    []string `mapstructure:"trusted_proxies"`
}
