package config

// I18nConfig holds the localization settings.
type I18nConfig struct {
	Enabled   *bool    `mapstructure:"enabled"` // nil/true enabled; false skips bundle loading
	Default   string   `mapstructure:"default"`
	Languages []string `mapstructure:"languages"`
	Dir       string   `mapstructure:"dir"`
}

// IsEnabled reports whether i18n bundle loading is enabled (nil defaults true).
func (c I18nConfig) IsEnabled() bool { return c.Enabled == nil || *c.Enabled }
