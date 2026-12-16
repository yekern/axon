package config

// CronConfig holds the scheduler settings.
type CronConfig struct {
	Enabled  bool   `mapstructure:"enabled"`
	Timezone string `mapstructure:"timezone"` // empty follows app.timezone
	LockTTL  int    `mapstructure:"lock_ttl"`
}
