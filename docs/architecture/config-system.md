# 配置系统(类型化配置段 + 多源合并)

> 状态:已确认|日期:2026-12-17
> 关联代码:`config/{config.go,section.go,section_loader.go,aliases.go}`、`config/types/*`、`config/internal/{defaults,load,sections}/*`、`bootstrap/{options.go,bootstrap.go}`、`scaffold/templates/config/`、`app.go`
> 契约:[framework-overview.md](framework-overview.md) §6、[core-architecture.md](core-architecture.md)、[configuration.md](../manual/configuration.md)
> 取代:无|被取代:无

## 1. 需求

业务接入第三方服务(如支付)时需要一组强类型配置，并同时支持：

1. **Go 类型定义**：生成项目 `config/*.go` 中声明结构体、默认值和校验(如 `config/payment.go`)。
2. **多文件合并**：同一配置段既可以写在 `config.toml` 的 `[payment]`，也可以放在独立 `payment.toml`，不应强制全部塞进一个文件。
3. **环境/密钥覆盖**：敏感密钥放 `.env`/进程环境，通过 `${PAYMENT_PRIVATE_KEY}` 或 `AXON_PAYMENT_*` 覆盖。
4. **单一读取 API**：业务代码不需要维护 `[custom.*]` 无类型 map，也不需要在静态配置与独立动态配置包之间切换。
5. **动态覆盖可选**：需要在线调整的功能开关/阈值可对同一配置段做临时 TTL 覆盖/持久运行时覆盖，并支持监听变更。

## 2. 设计

### 2.1 框架内置段 + 业务段

- 框架内置配置仍由 `config.Config` 强类型字段承载(`App`、`Server`、`Database`、...)。
- 业务配置使用泛型 `config.Section[T]` 声明:

```go
// config/payment.go (生成项目)
type Payment struct {
	Driver     string        `mapstructure:"driver"`
	AppID      string        `mapstructure:"app_id"`
	PrivateKey string        `mapstructure:"private_key"`
	Timeout    time.Duration `mapstructure:"timeout"`
	Enabled    bool          `mapstructure:"enabled"`
}

var PaymentSection = axonconfig.NewSection("payment", Payment{
	Driver: "log", Timeout: 10 * time.Second,
}).WithValidator(func(p Payment) error { ... })

func init() { Register(PaymentSection) }
```

- 生成项目 `config/config.go` 提供 `Register`/`Sections()`;`main.go` 把 `ConfigSections: config.Sections()` 传给 `bootstrap.Options`。新增 `config/xxx.go` 并 `init` 注册即可自动参与加载，无需修改 `config.Config`。
- 段名必须小写 `[a-z][a-z0-9_]*`，不能与内置段名冲突，重复注册在启动时报错。
- `config.toml` 中出现未注册的顶层段(且非内置段)会在启动时报错，避免拼写错误被静默忽略。

### 2.2 合并优先级(低 → 高)

1. `config/payment.go` 中 `NewSection` 的 Go 默认值
2. `config.toml` 的 `[payment]`(全局框架配置文件中该段可省略)
3. 同目录 `payment.toml`(与 `config.toml` 同目录；若不存在则回退 `config/payment.toml`)；支持两种格式：
   - 顶层 key：`driver = "alipay"`
   - 单表包装：`[payment]\ndriver = "alipay"`
4. `${VAR:-default}` / `${VAR}` 占位符展开(来源为默认值/TOML 字符串；`${VAR:-default}` 在变量未设置或为空时用默认值，`${VAR}` 未设置时为空，普通 `$`/`$VAR` 保留；生成模板优先使用短名如 `${PAYMENT_DRIVER:-alipay}`) 与 `AXON_<SECTION>_<FIELD>` 环境变量覆盖(嵌套字段用下划线，如 `AXON_PAYMENT_RETRY_MAX`)
5. 运行时覆盖(进程内，线程安全)：`Section.SetTemp` > `Section.Set` > 上面合并的静态配置；`Section.Reset` 回到静态合并值

- 合并的 map 会递归合并嵌套表，例如 `config.toml` 提供 `[payment.retry] max=4`，`payment.toml` 只覆盖 `backoff_ms=300`，两者合并保留。
- 业务段解码使用 `mapstructure` tag + `${}` 外的强类型转换(duration/list 等): `WeaklyTypedInput` 仅用于兼容 TOML 数值/环境变量字符串，未知 key 严格报错(`ErrorUnused:true`)。
- `AXON_PAYMENT_DRIVER` 覆盖 `driver`，`AXON_PAYMENT_RETRY_MAX` 覆盖 `retry.max`;映射由结构体字段 tag 自动推导，不要求为业务段手动注册 viper 默认键。可覆盖路径由 Section 的 Go 类型推导：仅标量、slice/array 与嵌套 struct 字段；map 字段（含空 map/动态 key）不参与 env 路径发现，已注册 Section 前缀下未知/不支持的 `AXON_<SECTION>_*` 变量在加载期明确报错。
- **键大小写契约**：Viper 会递归小写内置配置 key，因此框架在内置配置合并前校验动态 map key——`database.connections.<name>`、`storage.disks.<name>`、`jwt.guards.<name>` 与 `database.connections.<name>.params.<key>` 必须全小写；大写/混合大小写 TOML key 在 `config.Load` 返回明确错误而不是被静默改写。Section 加载绕过 Viper，递归合并时保留嵌套 map 的原始 key 大小写（如 `headers.Authorization`）。
- `${VAR:-default}` / `${VAR}` 占位符展开在 Section 合并（默认值/TOML）后、环境变量覆盖前执行；`AXON_*` 值按字面覆盖。生成项目 `config.toml` 推荐短名占位符并把推荐短名列入 `.env.example`；内置配置同样支持（占位符展开后仍由 `AXON_*` 自动映射兜底）。

### 2.3 运行时覆盖与 atomic snapshot

- `Config` 内部持有一个 `internal/sections.Store`，保存：
  - `base`：加载期合并出的强类型段值(每个已注册段一份)
  - `runtime`：`Section.Set` 持久覆盖
  - `temp`：`Section.SetTemp` TTL 覆盖(到期自动回退到 runtime/base)
- 读取路径使用 `atomic.Pointer` 发布不可变快照：`Section.Get(cfg)` 无锁读取，最多三层 map 查找；`temp` 不存在时不读取时钟。
- 写入路径互斥锁保护，复制受影响的 map 层后一次性原子替换并递增版本号。
- 单 timer 管理所有段的最早过期时间；到期回调移除 temp 覆盖、重建快照并通知 watcher。
- `Section.Watch(cfg, func(SectionChange[T]))` 提供强类型变更回调(异步、提交顺序、panic 隔离、cancel 幂等)。覆盖来源变化或值变化都触发；无变化不触发。
- `Config.Close()` 停止 timer、关闭 watcher 并等待 notifyLoop 退出(内部上限 2s)：关闭后不再接纳新的 watcher 回调，pending 变更丢弃；若业务 watcher 阻塞超过上限，Close 有界返回并通过标准 `log` 输出超时与仍在执行的回调数量(不阻塞进程退出)。Bootstrap 在启动清理 defer 后注册 `OnClose(app.Config().Close)`，失败启动/命令退出/serve 优雅退出均执行。
- 运行时覆盖是**进程内**的；多实例共享动态配置需外部广播后调用各实例 `Section.Set`/`Reset`。静态框架字段(`Database`/`Redis`/`JWT`/router 中间件等)仍是启动快照，不热替换。

### 2.4 Viper Watch 的取舍

Viper 自身支持 `WatchConfig`/`OnConfigChange`，但框架**不启用整树热替换**：

- 框架启动装配出的 logger/DB/Redis/JWT/queue/cron/router 中间件都引用启动时的强类型 `Config` 字段；仅重新读取文件不能重建这些资源。
- 环境变量/.env 变化也不会触发 Viper watch；直接覆盖共享 `Config` 会与并发读取产生 data race，且缺少重新校验/回滚/资源关闭语义。
- 参考 `laravel-go-framework` 同样在启动时从环境构造一次强类型 `Config`，运行期不替换配置对象；本框架的业务配置动态能力收敛到 `Section.Set/SetTemp/Watch`，使用 atomic snapshot 保证安全。
- 如果后续需要「改 TOML 文件自动更新业务段」，应实现候选文件解析 → 校验 → 仅对允许动态的段原子应用，而不是覆盖整棵 `Config`。

## 3. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-43 | 配置合并与动态覆盖 | 框架内置段保持强类型字段；业务段使用 `config.Section[T]` 在 `config/*.go` 定义并注册；按 Go 默认 < `config.toml [section]` < `<section>.toml` < 环境变量 < 运行时 `Set/SetTemp` 合并；读取走 atomic snapshot，支持 TTL/typed watcher；不启用 Viper 整树热替换 |

## 4. 任务与验收

- 实现:`config/section.go`(类型/解码/校验)、`config/section_loader.go`(多文件/环境合并)、`config/internal/sections/`(atomic snapshot/TTL/watch/clone)、`config/internal/load/`(snapshot/merge/expand/.env/decode)、`config/internal/defaults/`(按域 defaults)、`config/types/`(分段配置值类型)、`bootstrap.Options.ConfigSections`、生成项目 `config/{config.go,payment.go}` 与 `main.go` 接线。
- T109 包边界:T109 将分段值类型移至 `config/types` 并用类型别名兼容，defaults 拆分到 `config/internal/defaults`，原始 snapshot/load 机制放入 `config/internal/load`，section store/clone 放入 `config/internal/sections`；`config.Config` 根(含未导出状态/方法)和泛型 `Section[T]` 保留 public facade。
- 验收:
  - `go test ./config -run 'TestSection'`:类型化默认/`config.toml`/`payment.toml`/环境覆盖优先级、嵌套合并、严格未知 key、validator、未知/保留/重复段报错、运行时 Set/SetTemp TTL/Watch/Reset/Close。
  - `go test ./bootstrap ./scaffold`:配置段注册/模板生成/编译通过。
  - 生成项目 `payment.toml` + `config/payment.go` + `config.PaymentSection.Get(app.Config())` smoke 通过。
