package config

// LogConfig holds the logging settings.
type LogConfig struct {
	Level     string        `mapstructure:"level"`  // debug|info|warn|error
	Format    string        `mapstructure:"format"` // json|console
	Output    string        `mapstructure:"output"` // stdout|stderr|file|both
	GormLevel string        `mapstructure:"gorm_level"`
	SlowSQL   int           `mapstructure:"slow_sql"`
	File      LogFileConfig `mapstructure:"file"`
}

// LogFileConfig holds the rotation settings.
type LogFileConfig struct {
	Path       string `mapstructure:"path"`
	MaxSize    int    `mapstructure:"max_size"`
	MaxAge     int    `mapstructure:"max_age"`
	MaxBackups int    `mapstructure:"max_backups"`
	Daily      bool   `mapstructure:"daily"`
	LocalTime  bool   `mapstructure:"local_time"`
	Compress   bool   `mapstructure:"compress"`
}

// TracingConfig holds the OpenTelemetry settings.
type TracingConfig struct {
	Enabled     bool    `mapstructure:"enabled"`
	Endpoint    string  `mapstructure:"endpoint"`
	ServiceName string  `mapstructure:"service_name"`
	SampleRatio float64 `mapstructure:"sample_ratio"`
}
