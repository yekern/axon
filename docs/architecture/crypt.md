# 加解密（crypt + 应用密钥）

> 状态：已确认｜日期：2026-12-16
> 关联代码：`crypt/`
> 契约：[framework-overview.md](framework-overview.md) §6
> 取代：无｜被取代：无

## 1. 需求

一个 `app.key`（应用密钥，32 字节 base64，`key:generate` 生成，经环境变量/文件注入，不进仓库）驱动统一加解密，用于敏感字段落库、签名、哈希与随机数。

## 2. 设计

```go
// crypt/cipher.go
func NewCipher(appKey string) (*Cipher, error)         // 解析 base64 key，校验长度
func (c *Cipher) Encrypt(plain string) (string, error) // AES-256-GCM：base64(iv||密文||tag)
func (c *Cipher) Decrypt(cipher string) (string, error)
func (c *Cipher) EncryptBytes(b []byte) ([]byte, error)
func (c *Cipher) DecryptBytes(b []byte) ([]byte, error)
func (c *Cipher) HMAC(data string) string              // HMAC-SHA256 签名/校验
func (c *Cipher) Hash(plain string) (string, error)    // 密码哈希 argon2id（固定 t=3,m=64MiB,p=4）
func (c *Cipher) VerifyHash(plain, hash string) bool
func (c *Cipher) Random(n int) (string, error)         // token/id 随机串（crypto/rand, base64url）
func (c *Cipher) RandomBytes(n int) ([]byte, error)
func NewEncrypted(plain string) Encrypted              // gorm Encrypted 字段构造
```

- **敏感字段落库**：`crypt.Encrypted` 实现 gorm `Valuer/Scanner`，模型字段声明为 `crypt.Encrypted` 即写入前自动加密、读出自动解密，业务无感（`Scan(nil)` 安全）。
- **密钥来源**：`app.key`（config 或 `AXON_APP_KEY` 环境变量），`key:generate` 生成 32 字节 base64；缺失时启动期校验失败（不进半启动）。**唯一必需密钥**，无 `hash_algo`/`previous_key` 等常驻配置项。
- **密钥轮换**：密文带版本前缀 `v1:`（当前密钥）或 `v2:`（存在 `AXON_APP_PREVIOUS_KEY` 时新写入）；旧 key 经环境变量 `AXON_APP_PREVIOUS_KEY` **临时**注入。解密时在 GCM 认证保护下依次尝试当前与 previous 密钥，因此字符串 `Decrypt` 与二进制 `DecryptBytes` 都能跨一次轮换回读；版本前缀仅作提示，不拒绝多轮轮换后的 `v1/v2`。迁移完成后移除该变量——不设常驻 `previous_key` 配置项。
- **算法**：对称 AES-256-GCM（带认证，防篡改）；哈希固定 argon2id（`VerifyHash` 对未信任 hash 参数做上限校验，防内存/CPU 放大）；随机函数拒绝负数长度。

## 3. 配置

应用密钥在 `[app]` 段（见 [framework-overview.md](framework-overview.md) §6）：

```toml
[app]
key = "base64:..."      # key:generate 生成；生产用 AXON_APP_KEY
```

## 4. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-11 | 加解密 | 应用密钥 `app.key` + AES-256-GCM + 固定 argon2id + gorm `Encrypted` 类型 |

## 5. 任务

- T16 加解密：Cipher(AES-GCM/HMAC/Hash/Random) + gorm Encrypted，验收 `go test ./crypt -run 'TestCipher|TestEncrypted'`
