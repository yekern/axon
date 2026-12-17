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

## 2. 选择磁盘与基本操作

```go
fs := app.Filesystem()             // *filesystem.Filesystem
disk, err := fs.Disk("local")      // 空名 "" 选择 default 盘
if err != nil { return err }
// fs.Default() 直接取默认盘;fs.Names() 列出所有盘名

ctx := context.Background()

// 写入(大小已知;local 拒绝负数 size 并要求实际写入字节数严格等于声明 size)
err = disk.Put(ctx, "uploads/avatar.png", bytes.NewReader(data), int64(len(data)))
// 云盘可传 content-type/ACL(OSS/COS/OBS 支持 ACL;local/S3 对不支持的选项会明确报错而非静默忽略)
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
