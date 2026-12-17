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
path = "./storage"            # 本地磁盘根目录;URL 前缀为 app.url/storage
domain = ""                   # 配置后 URL 使用 domain(可带 scheme)

# 云盘示例(凭据为空时自动退化为 memory mock,方便测试)
# [storage.disks.oss]
# driver = "oss"
# endpoint = "oss-cn-hangzhou.aliyuncs.com"
# bucket = "my-bucket"
# access_key = "..." ; secret_key = "..."
# domain = "cdn.example.com"
# [storage.disks.s3]
# driver = "s3" ; endpoint = "https://s3.amazonaws.com" ; region = "us-east-1"
# bucket = "..." ; access_key = "..." ; secret_key = "..." ; use_ssl = true
# [storage.disks.cos] driver = "cos" ; endpoint/region/bucket/secret_id/secret_key/domain
# [storage.disks.obs] driver = "obs" ; endpoint/bucket/access_key/secret_key/domain
# [storage.disks.kodo] driver = "kodo" ; bucket/access_key/secret_key/domain
```

- 支持驱动:`local`、`s3`、`oss`、`cos`、`obs`、`kodo`;自定义驱动实现 `filesystem.Driver`(`Name() string`, `Open(cfg config.StorageDisk, baseURL string) (Storage, error)`)并通过 `bootstrap.Options.FilesystemDrivers` 注入。
- OSS/OBS/Kodo 强制 HTTPS(Kodo 签名使用 `MakePrivateURLv2`,key 自动转义);本地 `path` 限制在根目录内,防止 `..` 逃逸。
- `Options.Configure` 可在启动时动态追加磁盘(TOML map key 限制场景)。

## 2. 选择磁盘与基本操作

```go
fs := app.Filesystem()             // *filesystem.Filesystem
disk, err := fs.Disk("local")      // 空名 "" 选择 default 盘
if err != nil { return err }
// fs.Default() 直接取默认盘;fs.Names() 列出所有盘名

ctx := context.Background()

// 写入(大小已知;按流式读取,size 为字节数;未知大小可传 -1,依驱动实现)
err = disk.Put(ctx, "uploads/avatar.png", bytes.NewReader(data), int64(len(data)),
    filesystem.WithContentType("image/png"),
)
err = disk.Put(ctx, "private/secret.txt", strings.NewReader("hello"), 5,
    filesystem.WithACL("private"), // 驱动支持时使用
)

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
- 测试:`go test ./filesystem` 覆盖 local/memory mock、云盘构造与 URL(scheme 归一化)、COS Copy 转义、分页、`Disk("")`、ACL 默认值等。

## 5. 注意

- `size` 参数对部分云盘/本地校验重要;未知长度流式上传按驱动实现处理,可能触发分片/错误。
- `URL` 只在有公开 endpoint/domain 时有意义;私有文件用 `SignedURL`。
- 云盘凭据为空时构造为 `memory` mock(便于本地/测试),不要把 mock 误用于生产。
