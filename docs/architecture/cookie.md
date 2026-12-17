# Cookie(业务 cookie 封装)

> 状态:已确认|日期:2026-12-17
> 关联代码:`cookie/`、`config/cookie.go`、`app_cookie.go`、`router/context_cookie.go`、`support/keys.go`、`bootstrap/bootstrap.go`
> 契约:[framework-overview.md](framework-overview.md) §6、[session.md](session.md)
> 取代:无|被取代:无

## 1. 需求

服务端 session 只负责会话 ID cookie(`session.cookie_name`),业务还需要存普通 cookie(主题、语言偏好、remember-me、consent 等)。直接拼 `http.Cookie` 需要每处重复设置 Path/HttpOnly/SameSite/Secure,也缺少防篡改/加密能力。提供统一 `cookie` 包:

- 统一默认属性(`[cookie]` 配置),单次调用可覆盖;
- 支持原始值、HMAC 签名、AES-256-GCM 加密三种写入方式;
- 与 `crypt.Cipher` 共用 `app.key`,密文版本前缀支持密钥轮换;
- bootstrap 装配到 `Application.Cookie()`,请求级通过 `c.Cookies()` 获取;
- **不改动** session 自己的 cookie 逻辑(SessionConfig 保持不变)。

## 2. 设计

### 2.1 配置

```go
type CookieConfig struct {
    Path     string `mapstructure:"path"`      // 默认 "/"
    Domain   string `mapstructure:"domain"`
    Secure   bool   `mapstructure:"secure"`    // 生产 HTTPS 应为 true
    HttpOnly bool   `mapstructure:"http_only"` // 默认 true
    SameSite string `mapstructure:"same_site"` // lax|strict|none;默认 lax
    MaxAge   int    `mapstructure:"max_age"`   // 秒;0 表示会话 cookie
}
```

```toml
[cookie]
path = "/"
domain = ""
secure = false
http_only = true
same_site = "lax"
max_age = 0
```

启动校验: `same_site` 只能是 `lax|strict|none`;`same_site=none` 要求 `secure=true` 且非生产也校验(浏览器会拒绝无 Secure 的 None);`max_age` 必须 `>= 0`(删除 cookie 使用 `Delete`,不是负数配置)。

### 2.2 API

```go
// cookie/cookie.go
func New(cfg config.CookieConfig, cipher *crypt.Cipher) *Manager

// *gin.Context 作为参数,router 层通过 c.Cookies() 获取 Manager
func (m *Manager) Get(gc *gin.Context, name string) (string, bool)
func (m *Manager) Set(gc *gin.Context, name, value string, opts ...Option) error
func (m *Manager) Delete(gc *gin.Context, name string, opts ...Option) error
func (m *Manager) SetSigned(gc *gin.Context, name, value string, opts ...Option) error
func (m *Manager) GetSigned(gc *gin.Context, name string) (string, bool)
func (m *Manager) SetEncrypted(gc *gin.Context, name, value string, opts ...Option) error
func (m *Manager) GetEncrypted(gc *gin.Context, name string) (string, bool)
```

- **单次覆盖选项**: `WithPath/WithDomain/WithMaxAge/WithHttpOnly/WithSecure/WithSameSite`;`WithSameSite` 传非法值使 `Set`/`Delete` 返回错误。
- **签名格式**: `base64url(value).base64url(HMAC-SHA256(payload))`,新签使用当前 `crypt.Cipher.HMAC`;验签通过 `VerifyHMACBytes` 依次尝试当前与 previous keyring 密钥并恒定时间比较(T82 previous-key cookie HMAC 兼容);篡改/缺失返回 `("", false)`。
- **加密格式**: 直接存 `crypt.Cipher.Encrypt(value)` 输出(`v3:<key-id>:base64(nonce||ciphertext||tag)`,兼容读取旧 `v1/v2`),自动获得 keyring 元数据与密钥轮换兼容;篡改/错密钥/缺失 key `GetEncrypted` 返回 `("", false)`。
- **重复写替换**: 同一请求内重复 Set 同名 cookie 时替换已有 `Set-Cookie`,不产生重复头(与 session 的 cookie 写入策略一致)。
- **删除**: `Max-Age=-1` 且 `Expires` 为过去时间,兼容旧客户端。
- **请求接入**:
  - `Application.Cookie() *cookie.Manager`(bootstrap 构造,无需 close hook);
  - `router.Context.Cookies()` 从请求 KV `support.CookieKey` 取 manager,未安装返回 nil;
  - 用法:`c.Cookies().Set(c.Context, "pref", "zh", cookie.WithMaxAge(86400))`。

### 2.3 装配与边界

- bootstrap 在 `crypt.NewCipher` 之后构造 `cookie.New(cfg.Cookie, cipher)` 并 `app.SetCookie(...)`;可用 `bootstrap.Options.Cookie` 构造期注入自定义 Cookie Manager;`finalizeRouter` 的 per-request injector 注入 `support.CookieKey`。
- 与 `router.Context` 内嵌 gin 的 `Cookie/SetCookie` **不重名**,业务使用 `c.Cookies()` 访问新 API;gin 原语仍可直接使用。
- 安全边界:HttpOnly/Secure/SameSite 默认值来自配置;签名只防篡改不保密,需要保密时使用 `SetEncrypted`;签名/加密值长度受浏览器单 cookie ~4KB 限制,不用于大对象。

## 3. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-35 | 业务 Cookie | 独立 `cookie` 包 + `[cookie]` 默认配置;支持 raw/HMAC 签名/AES-GCM 加密;不改 session cookie |

## 4. 任务

- T40 Cookie 能力:`cookie.Manager` + `CookieConfig` 默认/校验 + bootstrap/Application/Context 接入 + 文档与测试。
  - 文件:`cookie/{cookie.go,cookie_test.go}`、`config/{cookie.go,config.go,defaults.go,config_test.go}`、`app.go`、`app_cookie.go`、`router/{context_cookie.go,context_cookie_test.go}`、`support/keys.go`、`bootstrap/{bootstrap.go,bootstrap_test.go}`。
  - 验收线:`go test ./cookie ./router ./bootstrap ./config` 全绿;测试覆盖默认属性/单次覆盖/重复 Set 去重/删除/签名篡改拒绝/加密与错密钥拒绝/无 cipher 报错/Context 注入。

## 5. 验收

```bash
go test ./cookie
go test ./router -run TestContextCookies
go test ./bootstrap -run TestBootstrapCookie
go test ./config -run TestDefaults
```

验收点:默认 `path=/`、`http_only=true`、`same_site=lax`、`max_age=0`;Set/Get/Delete 的 Set-Cookie 属性正确;签名/加密篡改返回缺失;`c.Cookies()` 未注入时返回 nil,注入后可读写 cookie;非法 `same_site` 启动失败。
