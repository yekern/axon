# 短信(sms)

> 状态:已确认|日期:2026-12-17
> 关联代码:`sms/{sms.go,helpers.go,driver_*.go,log.go}`、`sms/driver/*`、`sms/drivers/*`、`sms/internal/smsutil/*`、`config/message.go`、`app_sms.go`
> 契约:[sms.md](../architecture/sms.md)
> 取代:无|被取代:无

## 1. 配置

```toml
[sms]
driver = "log"                 # log | aliyun | tencent | huawei
default_sign = ""

# [sms.aliyun]
# access_key_id = "LTAI..." ; access_secret = "..." ; endpoint = "dysmsapi.aliyuncs.com" ; sign_name = "Axon"
# [sms.tencent]
# secret_id = "AKID..." ; secret_key = "..." ; region = "ap-guangzhou" ; sdk_app_id = "1400..." ; sign_name = "Axon"
# [sms.huawei]
# access_key = "..." ; secret_key = "..." ; region = "cn-north-4" ; endpoint = "" ; sign_id = "..." ; sender = "1069..."
```

- 本地默认 `log` 驱动,只写日志不发送;`app.env=production` 启动校验拒绝 `log` 驱动。
- 签名优先级:`SendRequest.Sign` → `sms.default_sign` → 厂商 `sign_name`(配置了 `default_sign` 时覆盖厂商段)。

## 2. 发送短信

```go
res, err := app.SMS().Send(ctx, sms.SendRequest{
    Phones:   []string{"13800138000"},
    TemplateID: "SMS_123456",
    ParamsMap: map[string]string{
        "code": "123456",
        "ttl":  "5",
    },
    // 或按模板占位符顺序:Params: []string{"123456", "5"}
})
if err != nil { return err }
_ = res // *sms.SendResult:Success 数量、BizID、厂商原始信息等
```

- `Params` 与 `ParamsMap` **不能同时提供**(驱动统一拒绝,`validateParams`);阿里云模板变量是命名的,必须用 `ParamsMap`,其它厂商二者均可(二选一)。
- 手机号为空返回 `sms: no recipient phones`;多个手机号一次请求由各驱动批量发送。
- 结果契约:全成功 `(res, nil)`;部分号码失败返回 `(res, *sms.PartialError)`(可用 `errors.As` 识别,`res.Failures` 含失败 `Phone/Code/Message`);全部失败返回 `(res, *sms.AllFailedError)`;SDK/网络错误返回 `(nil, error)`。阿里云同步批量 API 无逐号码状态,`Code=OK` 按整批接受,非 `OK` 按全部失败并填 `Failures`。
- 自定义厂商通过 `bootstrap.Options.SmsDrivers` 注入(实现 `sms.Driver`: `Name() string` + `Open(cfg *config.SmsConfig) (Sender, error)`);自定义 `Send` 在部分失败时应返回 `*sms.PartialError`。

- **可选云驱动边界（T120）**：aliyun/tencent/huawei 实现位于 `sms/drivers` 子包,公开契约在 `sms/driver`,共享参数/结果 helper 在 `sms/internal/smsutil`;默认完整构建自动注册全部驱动,细粒度标签 `axon_sms_aliyun/axon_sms_tencent/axon_sms_huawei` 或 `axon_no_sms_*` 可按需编译;`sms.AliyunDriver()` 等显式构造器与 `bootstrap.Options.SmsDrivers` 注入兼容,`log` production 拒绝与凭据校验行为不变。

## 3. 示例与验证

```go
// 本地日志驱动
_, _ = app.SMS().Send(ctx, sms.SendRequest{
    Phones: []string{"13800138000"}, TemplateID: "demo", ParamsMap: map[string]string{"code": "1234"},
})
```

```bash
go test ./sms
# 覆盖驱动 mock、参数归一化、生产拒绝 log、混合大小写驱动名
```

多通道通知:使用 [notification.md](notification.md) 的 `sms` 通道(`Sms() *sms.SendRequest`),由 `Notifier` 负责失败隔离与异步队列。

## 4. 常见问题

- **模板变量顺序不一致**:优先用 `ParamsMap`;需要有序 `Params` 时只传一种。
- **生产启动失败**:切换真实厂商驱动并配置凭据;检查 `default_sign`/厂商签名。
- **返回业务失败**:`Send` 返回 error;`SendResult` 含成功/失败数量、失败明细与厂商请求 ID,可按需记录/审计。部分失败时 `res` 仍非 nil,先检查 `err` 再读取 `res.Failures`。通知通道只有在 `Success==总数 && Fail==0` 时才写入 dedup marker,部分失败会令该通道返回错误并在队列重试。
