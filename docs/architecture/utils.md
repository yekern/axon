# 通用工具（util）

> 状态:已确认|日期:2026-12-17
> 关联代码:`util/`、`scaffold/names.go`、`scaffold/templates/examples/utils.go.tmpl`
> 契约:[framework-overview.md](framework-overview.md) §5
> 取代:原引入第三方 `github.com/duke-git/lancet/v2` 的方案|被取代:无

## 1. 需求

Web 项目高频使用的小工具需要统一提供、可直接 import：字符串清洗/命名转换、泛型切片处理、日期时间格式化与解析、数字裁剪/取整/格式化，以及请求参数常见的类型转换（query/form/JSON 值 → int/int64/uint/float64/bool/string）。不引入体积较大的通用函数库依赖，避免生成项目为少量常用函数背上外部 API 与版本升级成本。

## 2. 设计

选型：框架内置 `github.com/yekern/axon/util`，**只依赖 Go 标准库**，无第三方依赖、无初始化副作用，全部为纯函数（除显式传入的时间/切片外不修改入参；`Reverse`/`Filter`/`Map`/`Chunk` 返回新切片）。

按领域拆文件：

| 文件 | 能力 |
|---|---|
| `util/convert.go` | `ToString`/`ToInt`/`ToInt64`/`ToUint`/`ToUint64`/`ToFloat64`/`ToBool`,以及 `ToIntDefault`/`ToInt64Default`/`ToFloat64Default`/`ToBoolDefault` 容错版本 |
| `util/string.go` | `IsBlank`/`Default`/`Truncate`/`SplitAndTrim`/`JoinNonEmpty`/前缀后缀判断/`ReverseString`/`ToSnakeCase`/`ToPascalCase`/`ToCamelCase`/`ToKebabCase` |
| `util/slice.go` | 泛型 `Contains`/`IndexOf`/`Unique`/`Filter`/`Map`/`Reduce`/`Reverse`/`Chunk`/`Concat`/`Difference`/`Intersection`/`Any`/`All`/`Find` |
| `util/datetime.go` | `FormatDate`/`FormatDateTime`/`Format`/`ParseDate`/`ParseDateTime`/`ParseLayout`/日/月边界/`IsSameDay`/`DaysBetween`/`AddDays`/Unix 秒毫秒互转 |
| `util/number.go` | 泛型 `Clamp`/`Round`/`Floor`/`Ceil`/`FormatFloat`/`FormatThousands`/`Divide` |

约定：

- `support/` 继续只放跨包共享的**值类型与 context key**（零依赖）；`util/` 放**无状态纯函数**。二者不互相替代。
- 类型转换遵循显式失败：`ToInt` 拒绝小数、NaN/Inf、溢出、bool；`ToBool` 仅接受常见真假字面量及数值 0/1；需要默认值时使用 `ToIntDefault`/`ToBoolDefault` 等。
- `ParseDate`/`ParseDateTime` 必须收到 `*time.Location`，nil 使用 `time.Local`；时间格式化不隐式改变时区。
- 命名转换 `ToSnakeCase("HTTPServer") == "http_server"`、`ToSnakeCase("userID") == "user_id"`；`ToPascalCase("user_order") == "UserOrder"`。脚手架 `scaffold/names.go` 直接复用这两个函数。
- `util` 不替代 [crypt.md](crypt.md)（应用密钥/HMAC/哈希/GORM `Encrypted`），不替代 [queue.md](queue.md) 的 ack/重试/死信，不替代 [event.md](event.md) worker pool（panic 恢复中间件）；大文件/IO/HTTP 客户端仍由对应能力负责。

## 3. 边界

- 不追求通用函数库的"700+ 函数"规模；只覆盖 Web 业务常用且语义稳定的部分，避免 API 面过大与维护负担。
- `Round`/`Floor`/`Ceil` 基于 `float64` 的二进制表示，不用于金融精确计算（金额请用整数最小单位或 decimal 方案）。
- 不提供全局可变状态与隐式缓存；并发安全依赖调用方不共享可变入参（函数本身不写包级状态）。

## 4. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-14 | 通用工具 | 自研 `github.com/yekern/axon/util` 零外部依赖；移除 lancet 依赖与生成项目 `go.mod` 中的 lancet 声明；生成项目示例 `examples/utils.go` 展示用法 |

## 5. 验收

- `go test ./util ./scaffold` 通过；覆盖转换边界（int/uint/float 溢出、非法 bool、NaN/Inf、json.Number、typed nil）、命名转换、切片不修改入参、时间边界、数字取整/千分位。
- `axon new example.com/demo` 生成项目后 `go mod tidy && go build ./...` 通过，`go.mod` 不含 `github.com/duke-git/lancet`。
