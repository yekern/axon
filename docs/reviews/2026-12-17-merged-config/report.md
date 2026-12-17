# 类型化配置段与多文件合并重构快照(2026-12-17)

> 状态:已实现|日期:2026-12-17
> 关联代码:`config/{section.go,section_loader.go,section_store.go,config.go}`、`bootstrap/{options.go,bootstrap.go}`、`scaffold/templates/{main.go.tmpl,config/}`、`app.go`
> 契约:[config-system.md](../../architecture/config-system.md)、[configuration.md](../../manual/configuration.md)、[framework-overview.md](../../architecture/framework-overview.md) §6 / Q-43

## 1. 设计修正

- 移除上一版两个割裂概念:`runtimeconfig` 独立包(及 `app.RuntimeConfig()`)和 `[custom.*]`/`config.Custom[T]` 无类型 map。
- 统一为**类型化配置段**:
  - 生成项目 `config/` 包提供 `Register`/`Sections()`;`config/payment.go` 示例定义 `Payment` 结构体、默认值、validator、`NewSection("payment", ...)` 并 `init` 注册。
  - `main.go` 把 `ConfigSections: appconfig.Sections()` 传给 `bootstrap.Options`;新增 `config/xxx.go` 仿照 `payment.go` 即可自动纳入,不需要修改框架 `Config` 结构或 main。
  - 同一段合并来源(低 → 高):**Go 默认值 < `config.toml` `[section]` < 同目录 `<section>.toml`(或 `config/<section>.toml`) < `${VAR}`/`AXON_<SECTION>_<FIELD>` 环境变量 < 运行时 `Section.SetTemp` > `Section.Set`**;嵌套表递归合并。
  - `payment.toml` 支持顶层 key 或单个 `[payment]` 表;`config.toml` 中出现未注册的顶层段启动报错;未知 key/类型/validator 失败均启动/写入报错。
  - 运行时覆盖仍使用同一类型化段:`Section.Set/SetTemp/Reset/Watch`,内部 `atomic.Pointer` 不可变快照 + 互斥写 + 单 timer TTL + FIFO watcher;`Config.Close()` 由 bootstrap 关闭钩子调用。
- 框架内置段仍由 `config.Config` 强类型字段承载,启动期静态不变;Viper 整树 `WatchConfig` 不启用(原因与替代方案写入 [manual/configuration.md](../../manual/configuration.md) 的「Viper Watch 与热重载说明」)。
- 参考 `/private/tmp/laravel-go-framework` 的配置模型:强类型 `Config` 启动构造、按 domain 的 Go 配置文件;本框架保留 TOML/环境覆盖能力并将其扩展为可注册的业务段。

## 2. 模板与文档

- 生成项目新增 `config/config.go`、`config/payment.go`;`main.go` 传 `ConfigSections`;`config.toml` 增加 `[payment]` / `payment.toml` 合并示例与 `${PAYMENT_PRIVATE_KEY}` 提示;README 更新业务配置段说明。
- 移除 `examples/runtimeconfig.go` 模板示例及 `docs/manual/runtime-config.md`、`docs/architecture/runtime-config.md`、对应旧快照。
- 新增 `docs/architecture/config-system.md`;重写 `docs/manual/configuration.md` 自定义配置与 Viper Watch/热重载章节;更新 `README.md`、`docs/README.md`、`docs/manual/README.md`、`core-architecture.md`、`framework-overview.md`、`scaffold.md`、`cli-scaffold.md`、`getting-started.md`、`project-structure.md`。

## 3. 验证

- `go build ./...`、`go vet ./...` 通过。
- `go test ./...` 37 个包全部通过。
- `go test -race ./...` 37 个包全部通过。
- `go test ./config -run TestSection`:默认/`config.toml`/`payment.toml`/嵌套合并/`${}`/`AXON_*` 覆盖、严格未知 key、validator、未知/保留/重复段、运行时 Set/SetTemp TTL/Watch/Reset/Close、panic 隔离/顺序通过。
- `go test ./bootstrap -run TestBootstrapMergesConfigSections`:Bootstrap 注入 `ConfigSections`、`payment.toml` + `config.toml [payment]` 合并、运行时覆盖/关闭通过。
- 生成项目 smoke:添加 `payment.toml` + `[payment]` 后 `PaymentSection.Get(app.Config())` 合并值正确;`SetTemp`/`Reset` 回退正确;`go build ./...`、`go test ./...` 通过。
- 文档链接检查通过(旧文档 inline code 误报除外)。
