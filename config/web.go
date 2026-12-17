package config

// WSConfig holds the WebSocket settings.
type WSConfig struct {
	Enabled          *bool    `mapstructure:"enabled"` // nil/true enabled; false skips WebSocket hub/bus
	Path             string   `mapstructure:"path"`
	HandshakeTimeout int      `mapstructure:"handshake_timeout"`
	Heartbeat        int      `mapstructure:"heartbeat"`
	BusEnabled       bool     `mapstructure:"bus_enabled"`
	BusChannel       string   `mapstructure:"bus_channel"`     // optional Redis pub/sub channel override
	AllowedOrigins   []string `mapstructure:"allowed_origins"` // cross-origin WS allowlist
}

// IsEnabled reports whether WebSocket machinery is enabled (nil defaults true).
func (c WSConfig) IsEnabled() bool { return c.Enabled == nil || *c.Enabled }

// ViewConfig holds the template rendering settings.
type ViewConfig struct {
	Dir string `mapstructure:"dir"`
}

// ViteConfig holds the Vite asset-pipeline settings.
type ViteConfig struct {
	Enabled   bool   `mapstructure:"enabled"`
	PublicDir string `mapstructure:"public_dir"`
	BuildDir  string `mapstructure:"build_dir"`
	HotFile   string `mapstructure:"hot_file"`
}
