package config

// I18nConfig holds the localization settings.
type I18nConfig struct {
	Default   string   `mapstructure:"default"`
	Languages []string `mapstructure:"languages"`
	Dir       string   `mapstructure:"dir"`
}
