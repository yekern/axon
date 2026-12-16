package config

// SmsConfig holds the SMS driver settings.
type SmsConfig struct {
	Driver      string           `mapstructure:"driver"` // aliyun|tencent|huawei|log
	DefaultSign string           `mapstructure:"default_sign"`
	Aliyun      AliyunSmsConfig  `mapstructure:"aliyun"`
	Tencent     TencentSmsConfig `mapstructure:"tencent"`
	Huawei      HuaweiSmsConfig  `mapstructure:"huawei"`
}

// AliyunSmsConfig holds the Aliyun SMS settings.
type AliyunSmsConfig struct {
	AccessKeyID  string `mapstructure:"access_key_id"`
	AccessSecret string `mapstructure:"access_secret"`
	Endpoint     string `mapstructure:"endpoint"`
	SignName     string `mapstructure:"sign_name"`
}

// TencentSmsConfig holds the Tencent SMS settings.
type TencentSmsConfig struct {
	SecretID  string `mapstructure:"secret_id"`
	SecretKey string `mapstructure:"secret_key"`
	Region    string `mapstructure:"region"`
	SdkAppID  string `mapstructure:"sdk_app_id"`
	SignName  string `mapstructure:"sign_name"`
}

// HuaweiSmsConfig holds the Huawei SMS settings.
type HuaweiSmsConfig struct {
	AccessKey string `mapstructure:"access_key"`
	SecretKey string `mapstructure:"secret_key"`
	Region    string `mapstructure:"region"`
	Endpoint  string `mapstructure:"endpoint"`
	SignID    string `mapstructure:"sign_id"`
	Sender    string `mapstructure:"sender"`
}

// MailConfig holds the mail driver settings.
type MailConfig struct {
	Driver    string            `mapstructure:"driver"` // smtp|aliyun|tencent|sendcloud|log
	From      string            `mapstructure:"from"`
	SMTP      SMTPMailConfig    `mapstructure:"smtp"`
	Aliyun    AliyunMailConfig  `mapstructure:"aliyun"`
	Tencent   TencentMailConfig `mapstructure:"tencent"`
	SendCloud SendCloudConfig   `mapstructure:"sendcloud"`
}

// SMTPMailConfig holds the SMTP mail settings.
type SMTPMailConfig struct {
	Host     string `mapstructure:"host"`
	Port     int    `mapstructure:"port"`
	Username string `mapstructure:"username"`
	Password string `mapstructure:"password"`
	SSL      bool   `mapstructure:"ssl"`
}

// AliyunMailConfig holds the Aliyun DirectMail settings.
type AliyunMailConfig struct {
	AccessKeyID  string `mapstructure:"access_key_id"`
	AccessSecret string `mapstructure:"access_secret"`
	Endpoint     string `mapstructure:"endpoint"`
	AccountName  string `mapstructure:"account_name"`
}

// TencentMailConfig holds the Tencent SES settings.
type TencentMailConfig struct {
	SecretID  string `mapstructure:"secret_id"`
	SecretKey string `mapstructure:"secret_key"`
	Region    string `mapstructure:"region"`
	FromEmail string `mapstructure:"from_email"`
}

// SendCloudConfig holds the SendCloud mail settings.
type SendCloudConfig struct {
	APIUser string `mapstructure:"api_user"`
	APIKey  string `mapstructure:"api_key"`
	From    string `mapstructure:"from"`
}
