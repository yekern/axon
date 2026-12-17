# 邮件(mail)

> 状态:已确认|日期:2026-12-17
> 关联代码:`mail/{mail.go,helpers.go,driver_*.go,log.go,smtp.go}`、`mail/driver/*`、`mail/drivers/*`、`mail/internal/mailutil/*`、`config/message.go`、`app_mail.go`
> 契约:[mail.md](../architecture/mail.md)
> 取代:无|被取代:无

## 1. 配置

```toml
[mail]
driver = "log"                 # log | smtp | aliyun | tencent | sendcloud
from   = "noreply@example.com"

[mail.smtp]
host = "smtp.example.com"
port = 465                     # 0 = 按 ssl 推导(465 隐式 TLS / 587 STARTTLS)
username = "noreply@example.com"
password = "..."
ssl = true

# [mail.aliyun]
# access_key_id = "LTAI..."
# access_secret = "..."
# endpoint = "dm.aliyuncs.com"
# account_name = "noreply@example.com"
# [mail.tencent]
# secret_id = "AKID..." ; secret_key = "..." ; region = "ap-hongkong" ; from_email = "noreply@example.com"
# [mail.sendcloud]
# api_user = "..." ; api_key = "..." ; from = "noreply@example.com"
```

- `log` 驱动只打印日志,适合本地;`app.env=production` 时启动校验拒绝 `log`。
- 发送人取 `Message.From`,为空时回退 `[mail] from`/驱动配置。

## 2. 发送邮件

```go
msg := mail.Message{
    To:      []string{"user@example.com"},
    Cc:      []string{"boss@example.com"},
    Bcc:     []string{"audit@example.com"},
    Subject: "订单已发货",
    Text:    "纯文本正文",
    HTML:    "<h1>订单已发货</h1>",
    ReplyTo: "support@example.com",
    Attachments: []mail.Attachment{
        {Filename: "invoice.pdf", Data: pdfBytes},
        {Filename: "logo.png", Data: pngBytes, Inline: true}, // Content-ID = Filename
    },
}
err := app.Mailer().Send(ctx, msg)
```

- `app.Mailer()` 由 bootstrap 按 `[mail] driver` 构造;也可自定义 `mail.Driver` 通过 `bootstrap.Options.MailDrivers` 注入。
- 多通道场景优先使用 `notification`(见 [notification.md](notification.md)),不必在业务里重复编排。

- **可选云驱动边界（T119）**：aliyun/tencent/sendcloud 实现位于 `mail/drivers` 子包,公开契约在 `mail/driver`,共享校验在 `mail/internal/mailutil`;默认完整构建自动注册全部驱动,细粒度标签 `axon_mail_aliyun/axon_mail_tencent/axon_mail_sendcloud` 或 `axon_no_mail_*` 可按需编译;`mail.AliyunDriver()` 等显式构造器与 `bootstrap.Options.MailDrivers` 注入兼容,`log` production 拒绝与凭据校验行为不变。

## 3. 驱动差异与注意事项

| 驱动 | 附件 | Inline 嵌入 | 备注 |
|---|---|---|---|
| `smtp` | 支持 | 支持 | 通用,推荐生产使用 TLS |
| `aliyun` | 不支持(返回错误) | 不支持 | DirectMail API 限制 |
| `tencent` | 支持 | 不支持(返回错误,建议 SMTP) | SES SDK |
| `sendcloud` | 支持 | 支持(`embeddedImage`+`embeddedCid`) | v2 API |
| `log` | 仅日志(不发送) | 仅日志 | local/dev |

- `From` 为空会回退驱动默认配置;生产建议显式配置。
- 邮件发送失败直接返回 error;调用方决定重试(队列 job / notification)。
- `Message` 的地址/主题/自定义 Header/附件文件名会拒绝 CR/LF,自定义 Header 名必须是合法 RFC 头字段名,防止 SMTP 头注入。

## 4. 示例与验证

```go
// 本地 log 驱动:只打印到日志,不真正发信
app.Logger().Info("mail skipped") // 实际调用:
_ = app.Mailer().Send(context.Background(), mail.Message{
    To: []string{"dev@example.com"}, Subject: "Test", Text: "hello",
})
```

生成项目:`examples/notification.go` 演示邮件通知(默认 log);`go test ./mail` 覆盖驱动构建/发送/附件。

## 5. 常见问题

- **生产启动失败**:检查 `driver` 不是 `log`,并补齐对应驱动凭据。
- **SMTP 端口/SSL**:端口 0 时 `ssl=true` 自动用 465 隐式 TLS,`ssl=false` 用 587 STARTTLS;自定义端口按原值连接。
- **收件人/发件人非法**:驱动会返回错误;可在发送前自行校验地址格式。
