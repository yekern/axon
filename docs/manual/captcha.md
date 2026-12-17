# 验证码(captcha)

> 状态:已确认|日期:2026-12-17
> 关联代码:`captcha/`、`config/captcha.go`、`app_captcha.go`
> 契约:[captcha.md](../architecture/captcha.md)
> 取代:无|被取代:无

## 1. 配置

```toml
[captcha]
mode = "image"             # image | behavior
type = "digit"             # image 模式:digit | char | math | audio
length = 6                 # 图片字符数
width = 240
height = 80
behavior_type = "slide"    # behavior 模式:slide | drag | click | rotate
tolerance = 5              # behavior 容差(像素/百分比按实现)
ttl = 300                  # 秒;验证码缓存在当前 [cache] 后端的有效期
```

- 验证码状态存 `[cache]` 后端(一次性 `GetAndDelete` 原子消费,不可重放);多实例必须使用共享 cache(`redis`/`database`)。
- bootstrap 自动创建 `app.Captcha()`;cache 为 nil 时 `captcha.New` 返回错误。

## 2. 生成与校验

```go
// 生成:返回 id + 挑战数据(图片/行为验证码 base64)
id, payload, err := app.Captcha().Generate(ctx)
if err != nil { return err }
// payload.Mode: "image" | "behavior"
// payload.Image / Background / Puzzle / Thumb 为 base64 图片
c.Success(map[string]any{"id": id, "payload": payload})

// 校验:答案正确且未过期/未使用才返回 true;并发校验只有一个成功
ok := app.Captcha().Verify(ctx, id, answer)
if !ok { c.Fail(http.ErrBadRequest); return }
```

常见接口流程:

1. `GET /api/captcha` 调 `Generate`,返回 `{id, payload}`;
2. 前端渲染图片/拼图,用户输入答案;
3. 登录/注册请求携带 `id` + `answer`,handler 调 `Verify`;验证码被消费后不能复用。

## 3. 示例与验证

- 生成项目:`examples/captcha_ws.go` 的 `CaptchaDemo(app, ctx)`(返回 id;可用 `payload` 渲染)。
- 测试:`go test ./captcha` 覆盖 image/behavior 两种模式的 Generate/Verify、TTL 过期、并发一次性消费、错误答案。

## 4. 注意

- `Verify` 失败通常返回 400(`ErrBadRequest`),前端需要允许刷新验证码。
- 验证码图片 base64 体积较大,不需写入日志(避免日志膨胀);`ttl` 不宜过大。
- behavior 模式前端交互/坐标校验协议以 `captcha.Payload` 字段与测试为准;服务端只存答案并一次性校验。
