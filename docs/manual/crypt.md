# 加解密(crypt)

> 状态:已确认|日期:2026-12-17
> 关联代码:`crypt/`、`config/app.go`、`app_crypt.go`、`database/model.go`(Encrypted 字段类型)
> 契约:[crypt.md](../architecture/crypt.md)
> 取代:无|被取代:无

## 1. 配置

```toml
[app]
key = "${AXON_APP_KEY}"          # base64(32 字节),必需;生产缺失则拒绝启动
```

密钥轮换通过环境变量 `AXON_APP_PREVIOUS_KEY`(临时设置旧密钥,系统会尝试当前+previous 两个版本解密;新写入使用当前密钥的新版本号):
```bash
# .env(临时):AXON_APP_PREVIOUS_KEY=base64:<旧密钥>
```

- 用 `axon key:generate` 生成 `.env` 兼容的 `AXON_APP_KEY=base64:...` 与 `AXON_JWT_GUARDS_DEFAULT_SECRET=...`。
- `app.key` 用于 `crypt.Cipher`(业务加解密、`crypt.Encrypted` 字段、cookie 加密);JWT secret 独立,不要复用。
- 格式:`v1|v2:base64(nonce||ciphertext||tag)`,AES-256-GCM;存在 `AXON_APP_PREVIOUS_KEY` 时新写入 `v2`,否则 `v1`;解密会尝试当前与 previous 密钥(认证保护下),二进制 `DecryptBytes` 同样支持回退。

## 2. 直接使用 Cipher

```go
c := app.Cipher() // *crypt.Cipher

enc, err := c.Encrypt("secret message")
dec, err := c.Decrypt(enc)       // 支持当前/previous 密钥版本

// 字节加密(适合二进制)
raw, err := c.EncryptBytes([]byte{1, 2, 3})
plain, err := c.DecryptBytes(raw)

// 用户密码哈希(bcrypt,独立于 app.key,不需要 Cipher/配置)
hash, err := crypt.HashPassword("password") // bcrypt 哈希(形如 $2a$10$... / $2b$10$...)
ok := crypt.VerifyPassword("password", hash) // 不匹配/非法 hash/超过 72 字节均返回 false

// 安全随机串(32 字节 base64url;RandomHex 为 hex)
s, err := crypt.Random(32)
```

## 3. 模型字段自动加解密

```go
type User struct {
    database.Model
    Email  string          `gorm:"uniqueIndex"`
    Secret crypt.Encrypted `gorm:"type:text" json:"-"`
}

u := &models.User{Email: "a@example.com", Secret: crypt.NewEncrypted("token-value")}
db := app.DB()
_ = db.Create(u).Error   // 写入前加密
var got models.User
_ = db.First(&got, u.ID).Error // 读取后解密;NULL 安全(Scan(nil) 将值清空为空串)
```

- `crypt.Encrypted` 是 gorm Value/Scanner 类型,数据库存密文,Go 侧明文;可直接赋 `crypt.NewEncrypted("...")` 或在加密后再 Scan。
- GORM 查询条件用加密字段比较不可行(每次加密随机 nonce),需要确定性查找时另建哈希列。

## 4. 示例与验证

- 生成项目:`examples/crypto.go`(`CryptDemo`、`HashPasswordDemo`、`SecretRecord`)。
- 测试:`go test ./crypt` 覆盖 Encrypt/Decrypt 轮换/多历史密钥、错误密钥、Encrypted Scan/Value、bcrypt `HashPassword`/`VerifyPassword`、72 字节上限与非法 hash。

## 5. 注意

- 修改/轮换 app.key:先设置 `AXON_APP_PREVIOUS_KEY` 为旧密钥并发布,再解密+重加密旧数据,最后移除旧键;否则历史数据无法读取。
- 不要在错误信息/日志中打印明文或密钥;`logger` 的 `Mask` 不覆盖任意业务日志字符串。
- 加密不可用于校验密码:用独立的 `crypt.HashPassword`/`crypt.VerifyPassword`(bcrypt,不依赖 `app.key`);校验失败统一返回 false/通用错误,避免泄露细节。
- bcrypt 输入上限为 72 字节;`HashPassword` 显式拒绝超长密码,`VerifyPassword` 对超长输入返回 false,不会静默截断。
