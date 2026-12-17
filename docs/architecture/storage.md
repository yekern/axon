# 文件存储（Storage）

> 状态：已确认｜日期：2026-12-16
> 关联代码:`filesystem/{storage.go,filesystem.go,helpers.go,upload_adapter.go,local.go,memory.go,driver_*.go}`、`filesystem/driver/*`、`filesystem/drivers/*`、`filesystem/internal/{cloudupload,cloudutil}/*`
> 契约：[framework-overview.md](framework-overview.md) §6
> 取代：无｜被取代：无

## 1. 需求

统一 `Storage` 接口 + 多驱动，用「盘（disk）」组织多套存储后端（本地、云），默认盘 + 具名盘可切换：本地开发用 local，生产切云盘只改配置。

## 2. 设计

```go
// filesystem/storage.go
type Storage interface {
    Put(ctx context.Context, key string, r io.Reader, size int64, opts ...PutOption) error
    Get(ctx context.Context, key string) (io.ReadCloser, error)
    Delete(ctx context.Context, key string) error
    Exists(ctx context.Context, key string) (bool, error)
    Stat(ctx context.Context, key string) (FileInfo, error)
    List(ctx context.Context, prefix string, limit int) ([]FileInfo, error)
    Copy(ctx context.Context, src, dst string) error
    Move(ctx context.Context, src, dst string) error
    URL(ctx context.Context, key string) string                                         // 公开访问 URL
    SignedURL(ctx context.Context, key string, ttl time.Duration) (string, error)       // 私有临时签名 URL
    UploadURL(ctx context.Context, key string, ttl time.Duration) (string, error)       // 直传签名（可选能力；local 返回 ErrUnsupported，S3 支持 PresignedPutObject）
}

type FileInfo struct {
    Key, ETag, ContentType string
    Size                   int64
    LastModified           time.Time
}
```

```go
// filesystem/filesystem.go —— 多盘管理器
type Filesystem struct {
    defaultDisk string
    disks       map[string]Storage
}
func (f *Filesystem) Disk(name string) (Storage, error) // 具名盘
func (f *Filesystem) Default() Storage                  // 默认盘（等同 Disk("")）
```

| driver | 后端 | SDK |
|---|---|---|
| `local` | 本地文件系统 | 标准库 `os`/`io` |
| `s3` | AWS S3 / MinIO / 任意 S3 兼容 | `github.com/minio/minio-go/v7` |
| `oss` | 阿里云 OSS | `github.com/aliyun/aliyun-oss-go-sdk/oss` |
| `cos` | 腾讯云 COS | `github.com/tencentyun/cos-go-sdk-v5` |
| `obs` | 华为云 OBS | `github.com/huaweicloud/huaweicloud-sdk-go-obs/obs` |
| `kodo` | 七牛云 Kodo | `github.com/qiniu/go-sdk/v7` |

要点：

- **装配**：bootstrap 读 `storage.disks.*`，按 driver 实例化全部盘并绑定 `Filesystem`；可用 `bootstrap.Options.Filesystem` 构造期注入自定义 Filesystem；未配置的盘不实例化（懒连接，避免本地开发连不上云）；T93 后 Provider `SetFilesystem` 返回迁移错误。
- **路径安全（root-safe）**：`local` 驱动固定对象根目录 `./storage/objects`（与 SQLite `storage/app.db`、日志 `./storage/logs/` 隔离），对 key 做词法 `Clean`/`..`/绝对路径校验后，所有读写/删除/新增/复制/移动/列表操作都经 Go `os.Root`（openat 语义）执行：拒绝 symlink 逃逸、父目录解析后被替换的 TOCTOU，Delete/Move/Copy 不会触碰根目录外目标；根目录本身为合法 symlink 时正常跟随并在该真实根内受限操作。临时文件与重命名也在目标父目录的 `os.Root` 句柄内完成。
- **原子写与校验**：`local.Put`/`Copy` 在目标同目录创建临时文件，完整成功后再 `Rename` 原子替换；失败/reader 错误/context 取消会清理临时文件并保留旧对象。`Put` 拒绝负数 size，并校验实际读取字节数严格等于声明 size（过短或过长都报错）；`Put`/`Copy` 在拷贝循环中响应 context 取消。
- **local 选项边界**：local 不支持逐对象 ACL 与 content-type 元数据；`disk.acl`、`WithACL` 或 `WithContentType` 非空会明确报错而非静默忽略（需要 ACL 请用云驱动或文件系统权限，需要 content-type 请用云驱动）。
- **签名 URL**：`SignedURL`（下载）与 `UploadURL`（前端直传）按各 SDK 实现；local 的 `SignedURL/UploadURL` 返回 `ErrUnsupported`，S3 支持 `PresignedPutObject`，其它不支持的驱动返回 `ErrUnsupported` 由调用方降级为「服务端中转上传」。所有云驱动（含 S3）在调用 SDK 前统一通过 `validateTTL` 校验 presign TTL ∈ [1s, 7 天]。
- **URL 生成**：local `URL(key)` = `app.url + path + key`（`app.url` 见 [framework-overview.md](framework-overview.md) §6；`path` 是 URL 前缀而非磁盘目录，`domain` 被忽略）；云盘 `URL(key)` = `https://<domain>/<key>`（配了 `domain`）或厂商默认域名（bucket+endpoint/region）；`SignedURL` 独立签名。所有云盘域名（s3/oss/cos/obs/kodo/memory mock）统一去除已有 scheme 后拼接强制 HTTPS（不会出现双 scheme）；Kodo 使用 `MakePrivateURLv2` 对 key 转义；COS Copy 由 SDK 单次转义；COS/OBS/OSS 云盘 List 完整分页。
- **云端统一上传契约(T85/T97/T115)**：公开 `filesystem/storage.go` 保持 `CloudMultipartThreshold=16 MiB`、`CloudMultipartPartSize=8 MiB`、`WithChecksum`/`WithEncryption`/`WithACL`/`WithContentType`、`Capabilities`、`DriverCapabilities` 与哨兵错误 API;底层实现迁入 `filesystem/internal/cloudupload`(`contract.go` 选项/能力/错误、`plan.go` prepare/checksum、`reader.go` 流式 size/checksum/cancel、`multipart.go` 分片重试/Abort)。`filesystem` 通过错误/常量/类型别名与薄适配保持 err identity 和行为兼容;OSS/COS/OBS 使用手动分片,S3 使用 SDK 自动分片,Kodo 超过阈值或未知长度使用 SDK `ResumeUploader.PutWithoutSize` 分片/流式上传(无显式 Abort API,失败分块由服务端回收);OBS 当前 API 对逐对象 SSE AES256 明确永久不支持并提示 bucket 默认 SSE-KMS/SSE-C 或迁移 s3/oss/cos。`FileInfo.ETag` 保留 provider 语义(多分片 ETag 不是内容 MD5);local/memory 行为不变。测试不虚构云厂商线上往返。
- **云盘 HTTP 边界**：OSS/COS/OBS/Kodo 的 HTTP transport 统一配置 dial/TLS/响应头超时与连接池上限（不设置整体 Client.Timeout，避免中断流式上传/下载）；生产环境 `CheckProduction` 要求所有云盘（含 s3）具备 access_key/secret_key。
- **T115 边界**:上传契约实现位于 `filesystem/internal/cloudupload`,不 import public `filesystem`;`filesystem/helpers.go` 只保留域名/HTTP transport/凭据/URL/TTL 等 driver 基础设施,`upload_adapter.go` 仅为内部驱动与回归测试保留薄转发。
- **T116 driver 子包**:公开 contract 位于 `filesystem/driver`(`Storage`/`FileInfo`/`Driver`/`PutOption`/`Capabilities`/错误别名);可选云驱动实现位于 `filesystem/drivers`(s3/oss/cos/obs/kodo 与细粒度 build tags),共享云辅助位于 `filesystem/internal/cloudutil`;public `filesystem` 通过薄 wrapper/type alias 保持 `S3Driver()` 等显式注册、`Options.FilesystemDrivers`、`New` 无凭据 memory fallback 与能力矩阵;独立导入 driver 不反向依赖 public filesystem。
- **真实 S3 兼容验收(T90/T97)**：`scripts/storage-integration.sh` + SeaweedFS S3 真实服务执行 `TestCloudStorageIntegration/s3` 通过小对象/校验和/Content-Type、列表复制移动删除、ACL/加密拒绝边界及 multipart；MinIO/AWS 可通过 `AXON_TEST_S3_*` 接入，OSS/COS/OBS/Kodo 在提供 `AXON_TEST_<PROVIDER>_*` 凭据时执行（`--no-compose` 不强制启动本地 S3），无凭据逐项显式 skip；未把本地 S3 兼容或 SDK mock 验证写成各云厂商线上结论。

## 3. 配置

```go
type StorageConfig struct {
    Default string                    `mapstructure:"default"`
    Disks   map[string]StorageDisk    `mapstructure:"disks"`
}

type StorageDisk struct {
    Driver    string `mapstructure:"driver"`     // local|s3|oss|cos|obs|kodo
    Path      string `mapstructure:"path"`       // local URL 前缀，映射到固定对象目录 ./storage/objects；默认 /storage
    Endpoint  string `mapstructure:"endpoint"`   // s3/oss/obs
    Region    string `mapstructure:"region"`     // s3/cos
    Bucket    string `mapstructure:"bucket"`
    AccessKey string `mapstructure:"access_key"`
    SecretKey string `mapstructure:"secret_key"`
    SecretID  string `mapstructure:"secret_id"`  // cos
    Domain    string `mapstructure:"domain"`     // 自定义绑定域名/CDN（可选，s3/oss/cos/obs/kodo 通用）
    UseSSL    bool   `mapstructure:"use_ssl"`    // s3/兼容 S3 用 HTTPS；oss/cos/obs/kodo 恒 HTTPS（忽略此字段）
    ACL       string `mapstructure:"acl"`        // 默认私有/公开读（oss/cos/obs；s3 不支持逐对象 ACL）
}
```

```toml
[storage]
default = "local"

[storage.disks.local]
driver = "local"
path = "/storage"       # URL 前缀，文件存框架固定目录 ./storage/objects（URL 由 local 驱动生成，静态路由由业务自挂或反向代理提供）

[storage.disks.s3]
driver = "s3"
endpoint = "s3.amazonaws.com"   # 自建 MinIO 改 "127.0.0.1:9000"
region = "us-east-1"
bucket = "my-bucket"
access_key = "AKIA..."
secret_key = "..."
use_ssl = true                  # AWS/公网 HTTPS；本地 MinIO 可设 false
domain = ""                     # 可选：自定义绑定域名/CDN
# S3 不支持逐对象 acl；需要公开读请配置 bucket policy
```

## 4. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-7 | 文件存储 | 内置 local + S3 兼容 + OSS / COS / OBS / Kodo，统一 `Storage` 接口 + 多盘管理 |

## 5. 任务

- T10 文件存储：`Storage` 接口 + `Filesystem` 多盘 + local/s3 驱动，验收 `go test ./filesystem -run 'TestLocal|TestS3'`
- T11 云存储驱动：oss/cos/obs/kodo 四驱动，验收各驱动用对应云 AK 做一次 Put/Get/Delete 往返（无 AK 则单测 mock 走接口）
- T85 云存储上传/校验/加密语义：统一 16 MiB multipart 阈值、流式大小/校验和、Content-Type/ACL/加密能力矩阵、分片重试与失败 Abort 清理。
