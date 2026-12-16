# 验证码（captcha）

> 状态：已确认｜日期：2026-12-16
> 关联代码：`captcha/`
> 契约：[framework-overview.md](framework-overview.md) §6
> 取代：无｜被取代：无

## 1. 需求

两种模式（图片 + 行为式）统一到同一个 `Captcha` 接口，存储复用 gocache（[cache.md](cache.md)）。

## 2. 设计

```go
// captcha/captcha.go
type Captcha interface {
    Generate(ctx context.Context) (id string, p Payload, err error)
    Verify(ctx context.Context, id string, answer string) bool // 一次性，命中即删
}

type Payload struct {
    Mode       string // image | behavior
    Image      string // image：验证码图 base64
    Background string // behavior：主图 base64
    Puzzle     string // behavior：拼图块 base64
    Thumb      string // behavior：缩略图 base64
}
```

| 模式 | 库 | 交互 | 强度 |
|---|---|---|---|
| `image` | `github.com/mojocn/base64Captcha` | 数字/字符/算术/音频 | 低（机器可识别） |
| `behavior` | `github.com/wenlng/go-captcha` | 滑动/拖拽/点选/旋转 | 中（需交互） |

- **behavior 原理**：生成主图 + 拼图块 base64，服务端在存储里记预期偏移/点位；客户端滑动/点选后回传 `x`（或点坐标），服务端与预期比对，容差内通过（`tolerance` 可配）。
- **存储驱动跟随 gocache**：两种引擎的存储都用框架 `cache.CacheInterface` 实现，`[captcha]` 不单独配驱动——`[cache] driver=redis` 则验证码存 redis，`memory` 则存内存，自动一致。
- **一次性**：`Verify` 用 `CacheInterface.GetAndDelete`（[cache.md](cache.md)）原子取出并删除，防并发重复通过；命中即删防重放，TTL 过期失效；配合限流中间件防刷。
- **切换**：`[captcha] mode=image|behavior` 决定下发哪种；商业 SaaS（极验/阿里云/腾讯天御）以后可作为第三种模式接入，走同一接口。

## 3. 配置

```go
type CaptchaConfig struct {
    Mode string `mapstructure:"mode"` // image | behavior
    // image 参数
    Type   string `mapstructure:"type"`   // digit|char|math|audio
    Length int    `mapstructure:"length"` // 验证码长度
    Width  int    `mapstructure:"width"`
    Height int    `mapstructure:"height"`
    // behavior 参数
    BehaviorType string `mapstructure:"behavior_type"` // slide|drag|click|rotate
    Tolerance    int    `mapstructure:"tolerance"`     // 容差（像素）
    // 通用
    TTL int `mapstructure:"ttl"` // 秒，过期时间
}
```

```toml
[captcha]
mode = "image"           # image | behavior

# image 参数
type = "digit"
length = 4
width = 120
height = 40

# behavior 参数（mode = "behavior" 时生效）
behavior_type = "slide"  # slide | drag | click | rotate
tolerance = 5

# 通用
ttl = 120
```

## 4. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-15 | 验证码 | 双模式：`image`（base64Captcha）+ `behavior`（go-captcha 滑动/点选/旋转），存储复用 gocache |

## 5. 任务

- T19 验证码：`Captcha` 接口 + image 模式（base64Captcha）+ gocache Store，验收 `go test ./captcha -run 'TestImage|TestVerify'`
- T19b 行为验证码：behavior 模式（go-captcha 滑动/点选），验收 `go test ./captcha -run 'TestBehaviorSlide|TestBehaviorVerify'`
