package config

// StorageConfig holds the default disk name and the named disks.
type StorageConfig struct {
	Default string                 `mapstructure:"default"`
	Disks   map[string]StorageDisk `mapstructure:"disks"`
}

// StorageDisk is a single storage backend.
type StorageDisk struct {
	Driver    string `mapstructure:"driver"` // local|s3|oss|cos|obs|kodo
	Path      string `mapstructure:"path"`
	Endpoint  string `mapstructure:"endpoint"`
	Region    string `mapstructure:"region"`
	Bucket    string `mapstructure:"bucket"`
	AccessKey string `mapstructure:"access_key"`
	SecretKey string `mapstructure:"secret_key"`
	SecretID  string `mapstructure:"secret_id"`
	Domain    string `mapstructure:"domain"`
	UseSSL    bool   `mapstructure:"use_ssl"`
	ACL       string `mapstructure:"acl"`
}
