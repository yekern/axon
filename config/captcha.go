package config

// CaptchaConfig holds the captcha settings.
type CaptchaConfig struct {
	Mode         string `mapstructure:"mode"` // image|behavior
	Type         string `mapstructure:"type"` // digit|char|math|audio
	Length       int    `mapstructure:"length"`
	Width        int    `mapstructure:"width"`
	Height       int    `mapstructure:"height"`
	BehaviorType string `mapstructure:"behavior_type"` // slide|drag|click|rotate
	Tolerance    int    `mapstructure:"tolerance"`
	TTL          int    `mapstructure:"ttl"`
}
