# 自研通用工具包并移除 lancet 依赖快照(2026-12-17)

> 状态:已实现|日期:2026-12-17
> 关联代码:`util/`、`scaffold/names.go`、`scaffold/templates/go.mod.tmpl`、`scaffold/templates/examples/utils.go.tmpl`、`scaffold/scaffold_test.go`
> 契约:[utils.md](../../architecture/utils.md)、[manual/utils.md](../../manual/utils.md)、[framework-overview.md](../../architecture/framework-overview.md) §5
> 取代:原引入 `github.com/duke-git/lancet/v2` 的方案|被取代:无

## 1. 新增包 `github.com/yekern/axon/util`

仅依赖 Go 标准库、纯函数、无包级可变状态：

| 文件 | 主要 API |
|---|---|
| `util/convert.go` | `ToString`、`ToInt`/`ToInt64`/`ToUint`/`ToUint64`/`ToFloat64`/`ToBool` 及 `ToIntDefault`/`ToInt64Default`/`ToFloat64Default`/`ToBoolDefault` |
| `util/string.go` | `IsBlank`、`Default`、`Truncate`(rune 预算)、`SplitAndTrim`、`JoinNonEmpty`、`HasAnyPrefix`/`HasAnySuffix`/`ContainsAny`、`ReverseString`、`ToSnakeCase`/`ToPascalCase`/`ToCamelCase`/`ToKebabCase` |
| `util/slice.go` | 泛型 `Contains`/`IndexOf`/`Unique`/`Filter`/`Map`/`Reduce`/`Reverse`/`Chunk`/`Concat`/`Difference`/`Intersection`/`Any`/`All`/`Find` |
| `util/datetime.go` | `FormatDate`/`FormatDateTime`/`Format`、`ParseDate`/`ParseDateTime`/`ParseLayout`、`StartOfDay`/`EndOfDay`/`StartOfMonth`/`EndOfMonth`、`IsSameDay`/`DaysBetween`/`AddDays`、Unix 秒/毫秒互转 |
| `util/number.go` | 泛型 `Clamp`、`Round`/`Floor`/`Ceil`(指定小数位)、`FormatFloat`、`FormatThousands`、`Divide` |

实现要点：

- 转换严格校验:整数拒绝小数/NaN/Inf/溢出/bool；无符号拒绝负数；`ToBool` 接受常见真假字面量与 0/1；浮点转换拒绝 NaN/Inf。
- `ToString` 处理 nil、typed nil、`[]byte`、基础类型、`json.Number`、`time.Time`(RFC3339)、`fmt.Stringer`、`encoding.TextMarshaler`。
- 切片变换不修改入参；`Chunk` 的块独立拷贝；`Unique` 保序。
- 日期解析显式传入 `*time.Location`(nil 用 `time.Local`)；`DaysBetween` 用 UTC 日历日期比较，避免 DST 影响；闰年/月底由 `time.Date` 归一化处理。

## 2. 移除 lancet

- 删除 `scaffold/templates/go.mod.tmpl` 中的 `github.com/duke-git/lancet/v2` 依赖；生成项目 `go.mod` 不再包含 lancet。
- `scaffold/names.go` 改为直接委托 `util.ToSnakeCase` / `util.ToPascalCase`，保持 `TestNaming` 用例兼容。
- 新增生成项目示例 `examples/utils.go`(`UtilsDemo`) 展示参数转换/字符串/切片/时间/数字 helpers，并写入生成项目 README 与能力示例表。
- 更新架构/手册：`docs/architecture/{utils.md,framework-overview.md,scaffold.md,factory.md,testing.md}`、`docs/manual/{utils.md,README.md}`、`docs/project/tasks.md`、`docs/README.md`、根 `README.md`。
- `scaffold_test.go` 校验生成 `go.mod` 不再依赖 lancet，并校验 `examples/utils.go` 编译示例内容。

## 3. 验证

- `go test ./util ./scaffold -count=1` 通过
- `go test -race ./util ./scaffold -count=1` 通过
- `go build ./...`、`go vet ./...`、`go test ./...` 35 个包全部通过
- 实际生成项目 `axon new example.com/utilcheck` + 本地 replace + `go mod tidy`:
  - `go.mod` 不含 `duke-git/lancet`
  - `go build ./...` 通过
  - `go test ./...` 通过
- 文档链接检查 `ALL_LINKS_OK`
