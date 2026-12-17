# 文件存储(storage / filesystem)

> 状态:已确认|日期:2026-12-17
> 关联代码:`filesystem/`、`config/storage.go`、`app_filesystem.go`
> 契约:[storage.md](../architecture/storage.md)
> 取代:无|被取代:无

## 1. 配置

```toml
[storage]
default = "local"

[storage.disks.local]
driver = "local"
path = "/storage"             # URL 前缀(app.url + path + key);文件固定存放在 ./storage/objects
domain = ""                   # local 驱动忽略 domain

# 云盘示例(凭据为空时自动退化为 memory mock,方便测试)
# [storage.disks.oss]
# driver = "oss"
# endpoint = "oss-cn-hangzhou.aliyuncs.com"
# bucket = "my-bucket"
# access_key = "..." ; secret_key = "..."
# domain = "cdn.example.com"
# [storage.disks.s3]
# driver = "s3" ; endpoint = "s3.amazonaws.com" ; region = "us-east-1"
# bucket = "..." ; access_key = "..." ; secret_key = "..." ; use_ssl = true
# (S3 不支持 acl 选项;使用 bucket policy 控制访问)
# [storage.disks.cos] driver = "cos" ; endpoint/region/bucket/secret_id/secret_key/domain
# [storage.disks.obs] driver = "obs" ; endpoint/bucket/access_key/secret_key/domain
# [storage.disks.kodo] driver = "kodo" ; bucket/access_key/secret_key/domain
```

- 支持驱动:`local`、`s3`、`oss`、`cos`、`obs`、`kodo`;自定义驱动实现 `filesystem.Driver`(`Name() string`, `Open(cfg config.StorageDisk, baseURL string) (Storage, error)`)并通过 `bootstrap.Options.FilesystemDrivers` 注入。
- OSS/OBS/Kodo 强制 HTTPS(Kodo 签名使用 `MakePrivateURLv2`,key 自动转义);本地驱动固定对象根目录 `./storage/objects`(与 SQLite `storage/app.db`、日志 `./storage/logs/` 分离),`path` 是 URL 前缀。
- `Options.Configure` 可在启动时动态追加磁盘(TOML map key 限制场景)。
- 本地驱动用 Go `os.Root` 执行所有读写/删除/复制/移动/列表操作:拒绝 `..`、绝对路径、symlink 逃逸及解析后被替换的 TOCTOU;合法 symlink 根目录可正常使用。`Put`/`Copy` 使用同目录临时文件 + 原子 rename,失败或 context 取消时保留旧对象并清理临时文件;`Put` 拒绝负数 size 且要求实际字节数等于声明 size。
- 本地驱动不支持逐对象 ACL 和 content-type 元数据:配置 `acl`、`WithACL`、`WithContentType` 会明确返回错误(不再静默忽略);需要 ACL/content-type 请使用云盘驱动或文件系统权限/静态服务配置。
- `domain` 可带 scheme;各云驱动统一去除已有 `http(s)://` 后拼接,避免出现双 scheme。
- **云端统一上传契约(T85)**:
  - 阈值统一为 `filesystem.CloudMultipartThreshold = 16 MiB`(分片大小 `CloudMultipartPartSize = 8 MiB`):`size > 16 MiB` 或 `size = -1`(未知长度流式,支持时)走分片/流式路径;`size < -1` 返回 `ErrInvalidUpload`;`Content-Type` 统一校验(拒绝控制字符/非 `type/subtype`);声明的 `size` 由流式 reader 严格校验(过短/过长 `ErrSizeMismatch`)。
  - 校验和通过 `filesystem.WithChecksum("md5:<hex|base64>" | "sha256:<hex|base64>")` 提供,流式读取时验证,不整文件缓冲;不匹配返回 `ErrChecksumMismatch` 并中止上传。`FileInfo.ETag` 是云端实体标签(去引号):单分片通常为 MD5,但 multipart/composite ETag 是不透明值,**不能当内容校验和**。
  - 加密通过 `filesystem.WithEncryption("AES256")` 请求服务端加密(S3/OSS/COS 支持 SSE AES256;OBS 通过当前 API 明确永久不支持逐对象 SSE AES256,错误提示配置 OBS bucket 默认 SSE-KMS/SSE-C 或迁移到 s3/oss/cos);其它模式或驱动返回 `ErrUnsupported`。上传契约/流式校验/分片重试实现由 T115 抽入 `filesystem/internal/cloudupload`,公开 API/错误身份/行为不变;T116 后可选云驱动实现位于 `filesystem/drivers`,共享契约在 `filesystem/driver`、云辅助在 `filesystem/internal/cloudutil`,外部只通过 public `filesystem` 或 driver 子包使用,build tags 与构造器兼容。能力矩阵:

| 驱动 | 逐对象 ACL | SSE AES256 | 流式 `size=-1` | Multipart | 校验和(客户端流式) |
|---|---|---|---|---|---|
| `s3` | 不接受(`ErrUnsupported`,用 bucket policy) | 支持(SSE-S3) | 支持(SDK 自动 16 MiB 分片) | 支持 | 支持 |
| `oss` | 支持 | 支持 | 支持 | 支持(>16 MiB 手动分片) | 支持 |
| `cos` | 支持 | 支持 | 支持 | 支持(>16 MiB 手动分片) | 支持 |
| `obs` | 支持 | 不支持(`ErrUnsupported`) | 支持 | 支持(>16 MiB 手动分片) | 支持 |
| `kodo` | 不支持(`ErrUnsupported`) | 不支持(`ErrUnsupported`) | 支持(SDK ResumeUploader `PutWithoutSize`) | 支持(>16 MiB 走 SDK ResumeUploader 分片) | 支持 |

  - 失败处理:OSS/COS/OBS 手动分片失败/取消会调用 Abort 清理远端分片;每分片有界重试(最多 3 次尝试)后失败即中止;S3 SDK 自动分片并在错误时中止;Kodo 小对象表单上传单请求,超过 16 MiB 或 size=-1 使用 SDK `ResumeUploader.PutWithoutSize` 分片/流式上传(无独立 Abort API,失败分块由服务端过期回收;客户端取消/尺寸/校验和错误直接返回)。单分片 PUT 失败由各 SDK/服务端保证不完成对象替换,框架不会在 generic 失败时误删已有对象。
  - `local` 与 `memory` 行为保持原状;测试覆盖统一校验/阈值/分片重试/取消/Abort 清理/能力矩阵和 mock 构造,不声称已验证云厂商真实线上往返。
  - **真实 S3 兼容集成测试(T90)**:`scripts/storage-integration.sh` 使用 Docker Compose 启动 S3 兼容 SeaweedFS(受当前 registry mirror 限制,MinIO 镜像不可拉取)并创建 `axon-it` bucket,执行 `TestCloudStorageIntegration/s3`:小对象 Content-Type/checksum、Stat/List/Copy/Move/Delete、ACL/KMS 拒绝边界及 16 MiB+ multipart 上传/校验通过。也可通过 `AXON_TEST_S3_*` 指向 MinIO/AWS。
  - **可选云真实验收(T97)**:OSS/COS/OBS/Kodo 仅在提供各自 `AXON_TEST_<PROVIDER>_*` 凭据时运行(使用 `scripts/storage-integration.sh --no-compose` 可只运行已配置云厂商,不强制启动本地 S3;未配置项逐项明确 skip 原因);无凭据环境不会把 SDK mock/helper 结果写成云厂商真实结论。本地已验证 Kodo 16 MiB+/流式分派、OBS SSE 明确拒绝与各驱动取消/校验和边界;云厂商真实凭据路径需在具备账号环境执行并记录结果。

## 2. 选择磁盘与基本操作

```go
fs := app.Filesystem()             // *filesystem.Filesystem
disk, err := fs.Disk("local")      // 空名 "" 选择 default 盘
if err != nil { return err }
// fs.Default() 直接取默认盘;fs.Names() 列出所有盘名

ctx := context.Background()

// 写入(大小已知;local 拒绝负数 size 并要求实际写入字节数严格等于声明 size)
err = disk.Put(ctx, "uploads/avatar.png", bytes.NewReader(data), int64(len(data)))
// 云盘可传 content-type/ACL(OSS/COS/OBS 支持 ACL;S3/Kodo 对 ACL 明确返回 ErrUnsupported;详见上方矩阵)
// err = disk.Put(ctx, "uploads/avatar.png", bytes.NewReader(data), int64(len(data)),
//     filesystem.WithContentType("image/png"))
// err = disk.Put(ctx, "private/secret.txt", strings.NewReader("hello"), 5,
//     filesystem.WithACL("private"))

// 读取/删除/存在/信息
rc, err := disk.Get(ctx, "uploads/avatar.png")
if err == nil { defer rc.Close(); /* io.ReadAll */ }
ok, err := disk.Exists(ctx, "uploads/avatar.png")
fi, err := disk.Stat(ctx, "uploads/avatar.png") // Key/ETag/ContentType/Size/LastModified
err = disk.Delete(ctx, "uploads/avatar.png")

// 复制/移动/列表
err = disk.Copy(ctx, "a.txt", "b.txt")
err = disk.Move(ctx, "b.txt", "c.txt")
files, err := disk.List(ctx, "uploads/", 100) // limit<=0 表示不限制;云盘完整分页
```

错误:`filesystem.ErrNotFound`、`filesystem.ErrUnsupported`(可选操作不支持,如 local `SignedURL/UploadURL`)。

## 3. URL 与临时上传/下载

```go
// 公开静态 URL(无公开端点返回 "")
u := disk.URL(ctx, "uploads/avatar.png")

// 临时签名下载 URL(云盘;local 返回 ErrUnsupported)
signed, err := disk.SignedURL(ctx, "private/report.pdf", 15*time.Minute)

// 前端直传签名 URL(可选能力,不支持返回 ErrUnsupported,可降级为服务端代理上传)
upload, err := disk.UploadURL(ctx, "uploads/new.png", 10*time.Minute)
```

## 4. 示例与验证

- 生成项目:`examples/storage_http.go` 的 `StorageDemo`(默认 local 盘写文件并取 URL)。
- 测试:`go test ./filesystem` 覆盖 local/memory mock、云盘构造与 URL(scheme 归一化)、local 符号链接逃逸与根目录、presign TTL 校验、`Disk("")`、生产凭据校验等;云厂商真实请求/分页/ACL 行为未做线上集成测试,以对应 SDK 契约为准。

## 5. 注意

- `size` 参数对 local 必须是非负已知值并与实际写入字节数一致(短读/长读/负数均报错);云盘按各 SDK 语义处理,未知长度流式上传可能触发分片/错误。
- 本地 `Put`/`Copy` 是原子替换(同目录临时文件 + rename),失败/取消保留旧对象;本地静态文件服务不保存 content-type,需要响应头请由 Web 服务/反代配置。
- S3 驱动不支持逐对象 ACL(`disk.acl` 或 `WithACL` 非空会返回错误),请使用 bucket policy 或其它驱动。
- `URL` 只在有公开 endpoint/domain 时有意义;私有文件用 `SignedURL`;所有云驱动(含 S3)的 `SignedURL`/`UploadURL` 在调用 SDK 前统一校验 TTL 必须在 `[1s, 7天]` 内(非正或超长直接报错,不会发起网络/SDK 签名调用)。
- OSS/COS/OBS/Kodo 凭据为空时在本地构造为 `memory` mock(便于本地/测试),不要把 mock 误用于生产;S3 不退化 mock,需要 endpoint/bucket,生产环境要求凭据(access_key/secret_key)。
- 云盘客户端 transport 设置 dial/TLS/响应头超时与连接池上限(不设整体超时以支持流式传输);`public/` 静态文件 wrapper 会解析符号链接并拒绝指向根目录外的文件。
- 本地对象根目录固定为 `./storage/objects`,与 SQLite `storage/app.db`、日志 `./storage/logs/` 隔离;升级旧项目时请将原 `./storage` 下已有业务对象迁移到 `./storage/objects`(或在升级前完成对象迁移),避免本地读取找不到旧对象。
