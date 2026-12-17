# 短信（sms）

> 状态：已确认｜日期：2026-12-16
> 关联代码：`sms/`
> 契约：[framework-overview.md](framework-overview.md) §6
> 取代：无｜被取代：无

## 1. 需求

统一 `Sender` 接口 + 驱动接口注入，内置国内三家 + `log` 驱动；自定义厂商实现 `sms.Driver` 接口并经 `bootstrap.Options.SmsDrivers` 注入。

## 2. 设计

```go
// sms/sms.go
type Sender interface {
    Send(ctx context.Context, req SendRequest) (*SendResult, error)
}

type SendRequest struct {
    Phones     []string          // 手机号
    Sign       string            // 短信签名（缺省用驱动默认签名）
    TemplateID string            // 模板 ID/Code
    Params     []string          // 模板变量（顺序）或 ParamsMap（键值）
    ParamsMap  map[string]string
}

type SendResult struct {
    RequestID string
    BizID     string // 厂商回执 ID，对账用
    Success   int
    Fail      int
}

// 驱动接口注入：自定义厂商 = 实现 Driver 接口（Name() + Open），经 Options.SmsDrivers 注入
type Driver interface {
    Name() string
    Open(cfg *config.SmsConfig) (Sender, error)
}
func New(cfg *config.SmsConfig, drivers ...Driver) (Sender, error) // 按 [sms] driver 实例化
```

| driver | 厂商 | SDK |
|---|---|---|
| `aliyun` | 阿里云短信 | `github.com/alibabacloud-go/dysmsapi-20170525/v4` |
| `tencent` | 腾讯云短信 | `github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/sms/v20210111` |
| `huawei` | 华为云短信 | `github.com/huaweicloud/huaweicloud-sdk-go-v3/services/smsapi/v1`（注：`services/sms` 是 Server Migration Service，非短信） |
| `log` | 本地开发 | 不真发，短信内容写统一日志（生产环境 `app.env=production` 拒绝启动） |

- **签名/模板归一**：三家字段（阿里 sign+templateCode、腾讯 sdkAppId+templateId+signName、华为 signId+sender+templateId）统一收敛到 `SendRequest`，驱动内部映射；签名优先级 `SendRequest.Sign` → `sms.default_sign` → 厂商段 `sign_name`（华为使用 `sign_id`/`sender` 时由驱动按模板参数处理）。
- **参数归一**：`Params`（顺序）与 `ParamsMap`（键值）二选一，驱动按厂商要求转成对应模板变量格式。
- **回执**：发送结果回执（成功/失败明细）由各厂商 HTTP 回调推送，不在 `Send` 内；框架可另提供回调签名校验工具（可选，后续）。

## 3. 配置

```go
type SmsConfig struct {
    Driver      string `mapstructure:"driver"`       // aliyun|tencent|huawei|log
    DefaultSign string `mapstructure:"default_sign"` // 默认短信签名
    Aliyun      AliyunSmsConfig  `mapstructure:"aliyun"`
    Tencent     TencentSmsConfig `mapstructure:"tencent"`
    Huawei      HuaweiSmsConfig  `mapstructure:"huawei"`
}

type AliyunSmsConfig struct {
    AccessKeyID  string `mapstructure:"access_key_id"`
    AccessSecret string `mapstructure:"access_secret"`
    Endpoint     string `mapstructure:"endpoint"` // dysmsapi.aliyuncs.com
    SignName     string `mapstructure:"sign_name"`
}

type TencentSmsConfig struct {
    SecretID  string `mapstructure:"secret_id"`
    SecretKey string `mapstructure:"secret_key"`
    Region    string `mapstructure:"region"` // ap-guangzhou
    SdkAppID  string `mapstructure:"sdk_app_id"`
    SignName  string `mapstructure:"sign_name"`
}

type HuaweiSmsConfig struct {
    AccessKey string `mapstructure:"access_key"`
    SecretKey string `mapstructure:"secret_key"`
    Region    string `mapstructure:"region"`   // cn-north-4
    Endpoint  string `mapstructure:"endpoint"`
    SignID    string `mapstructure:"sign_id"`  // 华为签名 ID（非签名内容）
    Sender    string `mapstructure:"sender"`   // 通道号
}
```

```toml
[sms]
driver = "log"           # 本地开发默认 log，生产切 aliyun/tencent/huawei
default_sign = "【某某】"

[sms.aliyun]
access_key_id = "LTAI..."
access_secret = "..."
endpoint = "dysmsapi.aliyuncs.com"
sign_name = "某某"
```

## 4. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-16 | 短信 | 自有 `Sender` 接口 + 驱动接口注入：阿里云 / 腾讯云 / 华为云 / log，自定义厂商经 `Options.SmsDrivers` 接入 |

## 5. 任务

- T20 短信：`Sender` 接口 + 驱动接口注入 + log 驱动，验收 `go test ./sms -run 'TestLog|TestRegistry'`
- T21 短信云驱动：aliyun/tencent/huawei 三驱动，验收各自单测 mock 走接口（有 AK 则真发一条）
