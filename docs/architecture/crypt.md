# 加解密（crypt + 应用密钥）

> 状态：已确认｜日期：2026-12-16
> 关联代码：`crypt/`
> 契约：[framework-overview.md](framework-overview.md) §6
> 取代：无｜被取代：无

## 1. 需求

一个 `app.key`（应用密钥，32 字节 base64，`key:generate` 生成，经环境变量/文件注入，不进仓库）驱动统一加解密，用于敏感字段落库、签名、HMAC 与随机数；**用户密码哈希独立于 `app.key`**，使用 `golang.org/x/crypto/bcrypt` 的 `HashPassword`/`VerifyPassword` 封装。

## 2. 设计

```go
// crypt/cipher.go
func NewCipher(appKey string) (*Cipher, error)         // 解析 base64 key，校验长度
func (c *Cipher) Encrypt(plain string) (string, error) // AES-256-GCM：base64(iv||密文||tag)
func (c *Cipher) Decrypt(cipher string) (string, error)
func (c *Cipher) EncryptBytes(b []byte) ([]byte, error)
func (c *Cipher) DecryptBytes(b []byte) ([]byte, error)
func (c *Cipher) HMAC(data string) string              // HMAC-SHA256 签名/校验
func (c *Cipher) Random(n int) (string, error)         // token/id 随机串（crypto/rand, base64url）
func (c *Cipher) RandomBytes(n int) ([]byte, error)
func NewEncrypted(plain string) Encrypted              // gorm Encrypted 字段构造

// 用户密码哈希（独立函数，不依赖 app.key / Cipher）
func HashPassword(plain string) (string, error)        // bcrypt.DefaultCost；>72 字节返回 error
func VerifyPassword(plain, hash string) bool           // 不匹配/非法 hash/超长返回 false
```

- **敏感字段落库(T89)**：`crypt.Encrypted` 实现 gorm `GormValue`/`Scanner`(保留 driver.Valuer 兼容)，模型字段声明为 `crypt.Encrypted` 即写入前自动加密、读出自动解密，业务无感(`Scan(nil)` 安全)。Database Scope 携带所属 Application cipher;`ApplyScope` 在 GORM Create/Update/Query/Delete 回调中通过 `crypt.WithCipher` 注入 statement context,`GormValue` 优先使用 context cipher、无 scope 回退 `crypt.Default`;`Scan` 对 v3 密文按 key-id 从已注册 keyring 精确解析,旧 v1/v2 走 Default 兼容。多 Application 不同 key 并发写/读加密字段互不串扰,无 cipher/未知 key id 明确错误。
- **key-id 注册表所有权与清理(T98)**：独立 `NewCipher`/`NewCipherKeyring` 以 base 兼容项注册（contextless v3 读取可用）；`Scope`/Application 采用 `AdoptCipher` + `RetainCipher` 引用计数，`Scope.SetDefault(nil)`/`Application.Close` 释放引用，独占 cipher 的 key id 从注册表移除；同一 key id 被存活 keyring 共享时保留可解析路径（关闭旧应用后新 keyring 仍可解旧密文），全部释放后 `Scan` 返回 `ErrMissingKey`。bootstrap 关闭时不会把已关闭 Application 的 cipher 恢复成 `Default`。可观测量/显式清理：`RegisteredKeyIDs`、`RegisteredCipherCount`、`CipherRefCount`、`CipherRegistered`、`RetainCipher`、`ReleaseCipher`、`UnregisterCipher`；全局直接使用 `SetDefault` 时需显式 `ReleaseCipher`/`UnregisterCipher` 收口。
- **密钥来源(T82)**：`app.key` 为当前必需密钥；`previous_key`(兼容单代)与 `previous_keys`(多代数组，新→旧)可选。生成模板使用短占位符 `previous_key = "${APP_PREVIOUS_KEY}"` / `previous_keys = "${APP_PREVIOUS_KEYS:-}"`（需取消注释），`AXON_APP_PREVIOUS_KEY` / `AXON_APP_PREVIOUS_KEYS` 为兼容自动映射名。缺失/非法当前 key 或非法 previous key 在启动期/构造 `NewCipher*` 时明确失败。
- **多代 keyring 与 metadata**：`NewCipherKeyring(current, previous...)` 构造有序 keyring(当前→previous 新→旧,重复去重)；`KeyID()` 为当前密钥 SHA-256 前 8 字节 hex。新密文格式 `v3:<key-id>:base64(nonce||ciphertext||tag)`；`v3` 按 key-id 精确解密，缺失返回 `ErrMissingKey`。旧 `v1/v2/无前缀` 密文在 GCM 认证保护下依次尝试全部 keyring 密钥兼容读取，全部失败返回 `ErrMissingKey`；未知前缀 `ErrUnknownVersion`。`NeedsReencrypt` 用于判断是否为当前 key-id 的 v3；`DecryptBytes` 同样遍历 keyring。HMAC 新增 `VerifyHMAC/VerifyHMACBytes` 遍历 keyring(cookie previous-key 验签)。
- **轮换/重加密工具(T82/T95)**：`crypt:reencrypt`(别名 `reencrypt`)按表/列分批扫描 `crypt.Encrypted` 密文，`--dry-run` 校验统计；每批事务更新并以旧值条件做并发保护；`--backup-file` 在事务提交前整批编码、写入并 fsync JSONL 回滚日志(事务失败时截断回滚日志到提交前偏移，消除 DB 提交成功但备份丢失的崩溃窗口)；`--rollback-file` 校验 JSONL、`table/id_column` 一致性、old/new 列字段一致性和重复记录后恢复；`--error-file` 记录失败行；production 下非 dry-run 重加密与回滚必须显式 `--force`；当前 key-id 的 v3 行幂等跳过，失败批回滚后重跑续跑。
- **崩溃尾部恢复(T100)**：重加密续跑打开 `--backup-file` 前检测无换行的尾部 JSONL：无效半行截断回上一完整行边界并输出 `repaired_incomplete_trailing_backup_journal` 告警；完整 JSON 仅缺换行则补齐换行后继续追加。rollback 读取时仅忽略文件末尾无换行的损坏碎片并输出 `ignored incomplete trailing journal line` 告警；中间行或带换行的损坏行仍直接拒绝，不会静默跳过；保持现有 `--backup-file`/`--rollback-file` JSONL 契约兼容。
- **算法**：对称 AES-256-GCM（带认证，防篡改）；用户密码哈希使用 `golang.org/x/crypto/bcrypt`（`bcrypt.GenerateFromPassword`/`CompareHashAndPassword`，默认 cost=10），不消耗/不依赖 `app.key`；显式拒绝超过 bcrypt 72 字节上限的密码；随机函数拒绝负数长度。

## 3. 配置

应用密钥在 `[app]` 段（见 [framework-overview.md](framework-overview.md) §6）：

```toml
[app]
key = "base64:..."      # key:generate 生成；生产用 ${APP_KEY} 占位符（自动映射兼容 AXON_APP_KEY）
```

## 4. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-11 | 加解密 | 应用密钥 `app.key` + AES-256-GCM + gorm `Encrypted` 类型；用户密码哈希独立使用 bcrypt 封装（不依赖 `app.key`） |

## 5. 任务

- T16 加解密：Cipher(AES-GCM/HMAC/Random) + bcrypt `HashPassword`/`VerifyPassword` + gorm Encrypted，验收 `go test ./crypt -run 'TestCipher|TestEncrypted|TestHashPassword|TestVerifyPassword'`
- T82 多代密钥环与重加密：key-id/v3 密文元数据、多代 keyring、旧 v1/v2 兼容、cookie previous HMAC、`crypt:reencrypt` dry-run/备份/回滚/续跑与密钥轮换文档。
- T89 `crypt.Encrypted` 作用域绑定：DB Scope/GORM statement context 注入 Application cipher、v3 key-id 读取注册表、无 scope 全局 Default 兼容与多应用并发隔离。
- T100 `crypt:reencrypt` WAL 崩溃尾部恢复：续跑前修复尾部半行、rollback 忽略并告警尾部不完整碎片、中间损坏拒绝。
- T113 `crypt:reencrypt` 内部阶段化：`prepareReencryptRun`/`buildReencryptPending`/`applyReencryptBatch`/`writeBackupJournalBatch`/`updateReencryptRows` 与 rollback 的 `rollbackBatch`/`rollbackEntry`；公开 CLI/JSONL/日志与 T95/T100 注入 seam 不变。
- T95 `crypt:reencrypt` 备份日志原子性与生产保护：pre-commit fsync 日志、事务失败截断补偿、rollback 跨批/字段/重复校验、production `--force` 边界。
