# 邮件（mail）

> 状态：已确认｜日期：2026-12-16
> 关联代码：`mail/{mail.go,helpers.go,drivers_core.go,driver_*.go,log.go,smtp.go}`、`mail/driver/*`、`mail/drivers/*`、`mail/internal/mailutil/*`
> 契约：[framework-overview.md](framework-overview.md) §6
> 取代：无｜被取代：无

## 1. 需求

统一 `Mailer` 接口 + 驱动接口注入：SMTP + 国内厂商原生 API + `log` 开发驱动。

## 2. 设计

SMTP 用 `github.com/wneessen/go-mail`（现代、活跃，支持 TLS/STARTTLS、HTML、附件、context）；国内厂商走原生 API；`log` 驱动本地不真发。

```go
// mail/mail.go
type Mailer interface {
    Send(ctx context.Context, msg Message) error
}

type Message struct {
    From        string            // 发件人（缺省用驱动默认）
    To          []string
    Cc          []string
    Bcc         []string
    Subject     string
    Text        string            // 纯文本正文
    HTML        string            // HTML 正文（与 Text 至少一个）
    Attachments []Attachment
    ReplyTo     string
    Headers     map[string]string
}

type Attachment struct {
    Filename    string
    ContentType string
    Data        []byte
    Inline      bool // 内嵌图片（cid）
}

// 驱动接口注入：自定义 = 实现 Driver 接口（Name() + Open），经 Options.MailDrivers 注入
type Driver interface {
    Name() string
    Open(cfg *config.MailConfig) (Mailer, error)
}
func New(cfg *config.MailConfig, drivers ...Driver) (Mailer, error)
```

| driver | 后端 | SDK |
|---|---|---|
| `smtp` | 任意 SMTP（自建/企业邮/厂商 SMTP 端点） | `github.com/wneessen/go-mail` |
| `aliyun` | 阿里云 DirectMail | `github.com/alibabacloud-go/dm-20151123/v2` |
| `tencent` | 腾讯云 SES（邮件推送） | `github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/ses/v20201002` |
| `sendcloud` | SendCloud（搜狐畅游） | HTTP API（无官方 Go SDK，直接调） |
| `log` | 本地开发 | 不真发，邮件内容写统一日志（生产环境 `app.env=production` 拒绝启动） |

- **发送归一**：`Message`（From/To/Cc/Bcc/Subject/Text/HTML/Attachments）统一收敛，驱动内部映射各厂商字段（阿里发信地址、腾讯 FromEmailAddress、SendCloud apiUser/from）。
- **模板与直发**：国内厂商多支持模板发信（验证码/触发类）；框架以 `Message` 直接正文为主，厂商强制模板时驱动内部适配，暂不在接口层引入模板概念。
- **异步**：`Send` 同步返回；大批量/营销类邮件走消息队列异步投递（复用 [queue.md](queue.md)），接口本身不内置队列。

- **可选云驱动子包（T119）**：`mail/driver` 是公开叶子 contract(Mailer/Message/Attachment/Driver);阿里云 DirectMail/Tencent SES/SendCloud 实现迁入 `mail/drivers`(各自细粒度 build tags、显式构造器),共享校验/头编码/地址解析在 `mail/internal/mailutil`;public `mail` 保留 `Mailer/Message/Driver/New/CheckProduction` 别名与注册 wrapper,log/smtp 留在核心包;driver 不反向 import public mail。

## 3. 配置

```go
type MailConfig struct {
    Driver string `mapstructure:"driver"` // smtp|aliyun|tencent|sendcloud|log
    From   string `mapstructure:"from"`   // 默认发件人
    SMTP      SMTPMailConfig    `mapstructure:"smtp"`
    Aliyun    AliyunMailConfig  `mapstructure:"aliyun"`
    Tencent   TencentMailConfig `mapstructure:"tencent"`
    SendCloud SendCloudConfig   `mapstructure:"sendcloud"`
}

type SMTPMailConfig struct {
    Host     string `mapstructure:"host"`
    Port     int    `mapstructure:"port"`     // 465 SSL / 587 STARTTLS
    Username string `mapstructure:"username"`
    Password string `mapstructure:"password"`
    SSL      bool   `mapstructure:"ssl"`      // true=465 隐式 TLS，false=587 STARTTLS
}

type AliyunMailConfig struct {
    AccessKeyID  string `mapstructure:"access_key_id"`
    AccessSecret string `mapstructure:"access_secret"`
    Endpoint     string `mapstructure:"endpoint"`     // dm.aliyuncs.com
    AccountName  string `mapstructure:"account_name"` // 发信地址
}

type TencentMailConfig struct {
    SecretID  string `mapstructure:"secret_id"`
    SecretKey string `mapstructure:"secret_key"`
    Region    string `mapstructure:"region"`     // ap-hongkong 等
    FromEmail string `mapstructure:"from_email"` // 发件地址
}

type SendCloudConfig struct {
    APIUser string `mapstructure:"api_user"`
    APIKey  string `mapstructure:"api_key"`
    From    string `mapstructure:"from"`
}
```

```toml
[mail]
driver = "log"            # 本地默认 log，生产切 smtp/aliyun/tencent/sendcloud
from = "noreply@example.com"

[mail.smtp]
host = "smtp.example.com"
port = 465
username = "noreply@example.com"
password = "..."
ssl = true
```

## 4. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-17 | 邮件 | 自有 `Mailer` 接口 + 驱动接口注入：SMTP / 阿里云 DirectMail / 腾讯云 SES / SendCloud / log |

## 5. 任务

- T22 邮件：`Mailer` 接口 + 驱动接口注入 + smtp/go-mail + log 驱动，验收 `go test ./mail -run 'TestSMTP|TestLog|TestRegistry'`
- T23 邮件云驱动：aliyun/tencent/sendcloud 三驱动，验收各自单测 mock 走接口（有 AK 则真发一封）
