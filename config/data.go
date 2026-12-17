package config

import "time"

// DatabaseConfig holds the default connection name and the named connections.
type DatabaseConfig struct {
	Default     string                        `mapstructure:"default"`
	Connections map[string]DatabaseConnection `mapstructure:"connections"`
}

// DatabaseConnection is a single named data source.
type DatabaseConnection struct {
	Driver          string            `mapstructure:"driver"` // mysql|postgres|sqlite
	Host            string            `mapstructure:"host"`
	Port            int               `mapstructure:"port"`
	Database        string            `mapstructure:"database"`
	Username        string            `mapstructure:"username"`
	Password        string            `mapstructure:"password"`
	Params          map[string]string `mapstructure:"params"`
	MaxOpenConns    int               `mapstructure:"max_open_conns"`
	MaxIdleConns    int               `mapstructure:"max_idle_conns"`
	ConnMaxLifetime int               `mapstructure:"conn_max_lifetime"`
	LogLevel        string            `mapstructure:"log_level"`
}

// RedisConfig holds the Redis connection settings.
type RedisConfig struct {
	Enabled  *bool  `mapstructure:"enabled"` // nil/true enabled; false skips Redis client/Ping
	Addr     string `mapstructure:"addr"`
	Password string `mapstructure:"password"`
	DB       int    `mapstructure:"db"`
	PoolSize int    `mapstructure:"pool_size"`
}

// IsEnabled reports whether Redis client construction is enabled (nil defaults true).
func (c RedisConfig) IsEnabled() bool { return c.Enabled == nil || *c.Enabled }

// CacheConfig holds the cache backend settings.
type CacheConfig struct {
	Driver     string              `mapstructure:"driver"`      // memory|redis|ristretto|database
	DefaultTTL time.Duration       `mapstructure:"default_ttl"` // parsed from "5m" etc.
	Database   CacheDatabaseConfig `mapstructure:"database"`
}

// CacheDatabaseConfig holds the database-backed cache settings.
type CacheDatabaseConfig struct {
	Table string `mapstructure:"table"`
}
