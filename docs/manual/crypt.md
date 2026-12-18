# 加解密(crypt)

> 状态:已确认|日期:2026-12-17
> 关联代码:`crypt/`、`config/app.go`、`app_crypt.go`、`database/model.go`(Encrypted 字段类型)
> 契约:[crypt.md](../architecture/crypt.md)
> 取代:无|被取代:无

## 1. 配置

```toml
[app]
key = "${APP_KEY}"               # base64(32 字节),必需;生产缺失则拒绝启动(旧模板兼容 AXON_APP_KEY)
# previous_key = "${APP_PREVIOUS_KEY}"       # 单代旧密钥(模板中默认注释,启用后从 .env 读取;兼容 AXON_APP_PREVIOUS_KEY)
# previous_keys = "${APP_PREVIOUS_KEYS:-}"   # 多代旧密钥,逗号分隔、新→旧(模板中默认注释;兼容 AXON_APP_PREVIOUS_KEYS)
```
- 环境变量覆盖:生成模板使用短占位符 `APP_PREVIOUS_KEY`(单代)/`APP_PREVIOUS_KEYS`(逗号分隔,新→旧)，需先取消对应 `config.toml` 行注释；未启用占位符时仍可用自动映射 `AXON_APP_PREVIOUS_KEY` / `AXON_APP_PREVIOUS_KEYS`;配置/环境合并后按 key 内容去重。任何非法 previous key 都会使启动失败(invalid base64/长度不是 32 字节)。
- 用 `axon key:generate` 按 `config.toml` 活跃占位符生成 `.env` 兼容的 `APP_KEY=base64:...` 与 `JWT_SECRET=...`（支持自定义占位符名；旧模板或无法解析配置时回退 `AXON_*` 名称）。
- `app.key` 用于 `crypt.Cipher`(业务加解密、`crypt.Encrypted` 字段、cookie 加密/签名验证);JWT secret 独立,不要复用。
- **格式与元数据(T82)**:新密文格式 `v3:<key-id>:base64(nonce||ciphertext||tag)`,AES-256-GCM;`key-id` 为当前 32 字节密钥 SHA-256 前 8 字节的 16 位 hex(`c.KeyID()`)。解密 `v3` 时按 key-id 精确选择密钥,缺失返回 `crypt.ErrMissingKey`;旧 `v1:`/`v2:`/无前缀密文继续兼容,按 keyring 顺序(当前→previous 新→旧)在 GCM 认证保护下尝试解密,全部失败返回 `ErrMissingKey`。未知版本前缀返回 `crypt.ErrUnknownVersion`。二进制 `EncryptBytes`/`DecryptBytes` 无元数据,写入使用当前 key,读取依次尝试 keyring 全部密钥。
- `keyring` 顺序:`KeyIDs()` 返回当前 + previous(新→旧);重复 previous 跳过;空项忽略。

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
- **应用/DB cipher 作用域(T89)**:`app.DB()` 连接的 `database.Scope` 绑定所属 Application 的 cipher,bootstrap 在 Create/Update/Query/Delete 回调中把 cipher 注入 GORM statement context;`Encrypted.GormValue` 优先使用该 cipher,无 scope 连接才回退兼容全局 `crypt.Default()`。读取 `v3` 密文按内嵌 key-id 从已注册 keyring 精确解析密钥,因此两个不同 key 的 Application 并发写/读互不串扰;所有密钥仍通过 `NewCipherKeyring` 注册用于 metadata 解密。旧 `v1/v2` 密文继续走 `crypt.Default` keyring 兼容路径,无默认 cipher/未知 key id 明确返回 `ErrMissingKey`。`crypt.WithCipher(ctx,c)`/`crypt.CipherFromContext(ctx)` 可显式传递 cipher。
- GORM 查询条件用加密字段比较不可行(每次加密随机 nonce),需要确定性查找时另建哈希列。

## 4. 示例与验证

- 生成项目:`examples/crypto.go`(`CryptDemo`、`HashPasswordDemo`、`SecretRecord`)。
- 测试:`go test ./crypt` 覆盖 Encrypt/Decrypt 轮换/多历史密钥、错误密钥、Encrypted Scan/Value、bcrypt `HashPassword`/`VerifyPassword`、72 字节上限与非法 hash。

## 5. 注意

- **密钥轮换流程(T82)**:
1. 离线备份旧 key;新 key 配置为 `app.key`,旧 key 放入 `previous_keys`(新→旧;生成模板可用短占位符 `APP_PREVIOUS_KEYS` / 单代 `APP_PREVIOUS_KEY`,需取消 `config.toml` 对应行注释;`AXON_APP_PREVIOUS_KEY` / `AXON_APP_PREVIOUS_KEYS` 为兼容自动映射名)。
2. 先执行 dry-run 校验:`go run . crypt:reencrypt --table users --column secret --dry-run`(只校验/统计,不写库、不生成备份)。
3. 执行重加密并保留回滚日志与失败记录:`go run . crypt:reencrypt --table users --column secret --backup-file reencrypt-backup.jsonl --error-file reencrypt-errors.jsonl`。已使用当前 key-id 的 `v3` 行自动跳过(幂等);每批事务提交前先写入并 fsync 该批回滚日志(提交失败时截断回滚日志到原偏移),避免"DB 已提交但备份未落盘"的崩溃窗口;失败批整批回滚并记录失败行;修复后重跑自动续跑。可重复指定 `--column` 或多个表执行。
4. 失败时可回滚已提交批次:`go run . crypt:reencrypt --rollback-file reencrypt-backup.jsonl`(校验当前值等于 journal 的 new 值才恢复;已恢复的行跳过;并发修改冲突会拒绝并回滚该批;校验 JSONL 损坏、`table`/`id_column` 混用、old/new 列字段不一致和完全重复记录);加 `--dry-run` 可先演练。
   - **崩溃尾部恢复(T100)**:备份追加中途崩溃可能留下无换行的末尾半行 JSONL;重跑重加密前会检测并截断该不完整尾部(若末尾是完整 JSON 仅缺换行则补齐),rollback 读取时忽略该显式尾部碎片并向输出写入 `ignored incomplete trailing journal line` 告警;中间行或带换行的损坏行仍直接拒绝,不会静默跳过。文件尾完整 JSON 无换行可正常回滚。T113 将引擎拆为准备/批扫描 pending/journal 事务写入+DB 更新/结果汇总阶段,并将 rollback 拆为批事务与单行恢复 helper;CLI/JSONL/输出与注入 seam 不变。
5. 确认旧数据与旧 cookie 已过期/重写后,从 `previous_keys`/环境变量移除旧 key;保留公司级密钥备份以便灾难恢复。
- 重加密 CLI 支持 `--connection` 指定数据库连接、`--id-column`(默认 `id`)、`--batch-size`(默认 100)、`--force`(生产危险操作确认);表名/列名严格标识符校验;`--backup-file` 以追加 JSONL 保存旧/新密文,支持 `--rollback-file` 恢复;`--error-file` 追加失败记录 JSONL。**production 保护(T95)**:`app.env=production` 时实际重加密与 rollback 必须显式传 `--force`,否则在改动任何数据前拒绝;`--dry-run` 仍可在 production 只读演练。
- cookie 签名使用当前 key,验签会尝试 keyring 中当前及所有 previous key(旧 cookie 在轮换后仍可验证);加密 cookie 使用同一 `v3` 密文与 keyring 解密。
- 不要在错误信息/日志中打印明文或密钥;`logger` 的 `Mask` 不覆盖任意业务日志字符串。
- 加密不可用于校验密码:用独立的 `crypt.HashPassword`/`crypt.VerifyPassword`(bcrypt,不依赖 `app.key`);校验失败统一返回 false/通用错误,避免泄露细节。
- bcrypt 输入上限为 72 字节;`HashPassword` 显式拒绝超长密码,`VerifyPassword` 对超长输入返回 false,不会静默截断。
