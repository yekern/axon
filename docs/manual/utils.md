# 通用工具（util）

> 状态:已确认|日期:2026-12-17
> 关联代码:`util/`、`scaffold/names.go`、`scaffold/templates/examples/utils.go.tmpl`
> 契约:[framework-overview.md](../architecture/framework-overview.md) §5、[utils.md](../architecture/utils.md)
> 取代:无|被取代:无

框架内置 `github.com/yekern/axon/util`，只依赖 Go 标准库，覆盖 Web 项目高频的字符串、切片、日期时间、数字与参数类型转换。生成项目直接 import 即可，无需额外添加第三方工具库依赖。

```go
import "github.com/yekern/axon/util"
```

## 1. 参数类型转换

适合处理 query/path/form 参数、环境变量、JSON `any` 与 `json.Number` 等：

```go
page, err := util.ToInt(c.Query("page"))          // 失败返回 error
page = util.ToIntDefault(c.Query("page"), 1)      // 失败使用默认值

active, err := util.ToBool(c.PostForm("active"))
limit := util.ToInt64Default(c.Query("limit"), 20)
rate := util.ToFloat64Default(c.Query("rate"), 0)
id := util.ToString(c.Param("id"))
```

| 函数 | 行为 |
|---|---|
| `ToString(v any) string` | nil/typed nil → `""`；支持 string、`[]byte`、bool、全部 int/uint/float、`json.Number`、`time.Time`(RFC3339)、`fmt.Stringer`、`encoding.TextMarshaler`；其它回退 `fmt.Sprint` |
| `ToInt(v any) (int, error)` | 字符串按十进制（TrimSpace）；浮点必须有限且为整数；bool 拒绝；带平台范围校验 |
| `ToInt64` / `ToUint` / `ToUint64` | `ToInt64` 范围为 int64；无符号版本拒绝负数与溢出；浮点同样要求整数 |
| `ToFloat64(v any) (float64, error)` | 字符串 `strconv.ParseFloat`；拒绝 NaN/±Inf |
| `ToBool(v any) (bool, error)` | 接受 `true/false/1/0/t/f/yes/no/y/n/on/off`（大小写不敏感）；数值仅接受 0/1 |
| `ToIntDefault` / `ToInt64Default` / `ToFloat64Default` / `ToBoolDefault` | 转换失败返回 fallback，适合可选参数 |

```go
n, _ := util.ToInt(" 42 ")          // 42
n, _ = util.ToInt(float64(2.0))     // 2（float64 JSON 数字）
_, err := util.ToInt("1.5")         // error：不接受小数
_, err = util.ToInt(math.NaN())     // error
_, err = util.ToUint64(-1)          // error
```

## 2. 字符串处理

```go
if util.IsBlank(name) { /* ... */ }
name = util.Default(name, "anonymous")
title := util.Truncate(longTitle, 20, "…")   // 按 rune 截断，后缀计入预算
tags := util.SplitAndTrim("go, web, , axon", ",") // ["go","web","axon"]
path := util.JoinNonEmpty("/", "api", "", "v1", "users") // "api/v1/users"
ok := util.HasAnyPrefix(kind, "image/", "video/")
ok = util.HasAnySuffix(filename, ".jpg", ".png")
ok = util.ContainsAny(text, "error", "timeout")
rev := util.ReverseString("你好ab") // "ba好你"
```

命名转换（生成器同款实现，`scaffold` 复用）：

```go
util.ToSnakeCase("UserOrder")    // "user_order"
util.ToSnakeCase("HTTPServer")   // "http_server"
util.ToSnakeCase("userID")       // "user_id"
util.ToSnakeCase("user-order")   // "user_order"
util.ToPascalCase("user_order")  // "UserOrder"
util.ToPascalCase("HTTPServer")  // "HTTPServer"
util.ToCamelCase("user_order")   // "userOrder"
util.ToKebabCase("UserOrder")    // "user-order"
```

## 3. 切片处理（泛型）

所有变换函数返回新切片，不修改入参；空切片/空输入返回空结果而不是 panic。

```go
if util.Contains(ids, 7) { /* ... */ }
idx := util.IndexOf(ids, 7)                 // 不存在返回 -1
uniq := util.Unique([]int{1, 2, 1, 3})      // [1 2 3]（保持首次出现顺序）

evens := util.Filter(ids, func(id int) bool { return id%2 == 0 })
names := util.Map(ids, func(id int) string { return util.ToString(id) })
sum := util.Reduce(ids, 0, func(acc, id int) int { return acc + id })
rev := util.Reverse(ids)                    // 逆序副本

chunks := util.Chunk(ids, 100)
all := util.Concat([]int{1}, []int{2, 3})
diff := util.Difference([]int{1, 2, 3}, []int{2}) // [1 3]
both := util.Intersection([]int{1, 2, 2}, []int{2}) // [2 2]

has := util.Any(ids, func(id int) bool { return id > 10 })
ok := util.All(ids, func(id int) bool { return id > 0 }) // 空切片返回 true
first, found := util.Find(ids, func(id int) bool { return id == 7 })
```

## 4. 日期时间处理

```go
t := time.Date(2024, 3, 15, 13, 45, 56, 0, time.UTC)
util.FormatDate(t)               // "2024-03-15"
util.FormatDateTime(t)           // "2024-03-15 13:45:56"
util.Format(t, time.RFC3339)     // 自定义布局；空 layout 默认 DateTimeLayout
util.Format(t, "")               // "2024-03-15 13:45:56"

parsed, err := util.ParseDate("2024-03-15", nil)          // nil 使用 time.Local 兼容回退
parsed, err = util.ParseDateTime("2024-03-15 13:45:56", time.UTC)
parsed, err = util.ParseLayout("2024/03/15", "2006/01/02", time.UTC)
// 多 Application/业务时区请显式传入 app.Location()(或 util.LocationOrDefault):
parsed, err = util.ParseDate("2024-03-15", app.Location())

start := util.StartOfDay(t)      // 00:00:00
end := util.EndOfDay(t)          // 23:59:59.999999999
ms := util.StartOfMonth(t)
me := util.EndOfMonth(t)         // 自动处理大小月/闰年
same := util.IsSameDay(t, parsed)
days := util.DaysBetween(start, t) // 日历日差（UTC 日期比较，不受 DST 影响）
next := util.AddDays(t, 7)

sec := util.ToUnix(t)
msVal := util.ToUnixMilli(t)
t1 := util.UnixToTime(sec)
t2 := util.UnixMilliToTime(msVal)
```

布局常量：`util.DateLayout`(`2006-01-02`)、`util.DateTimeLayout`(`2006-01-02 15:04:05`)、`util.TimeLayout`(`15:04:05`)。

## 5. 数字处理

```go
util.Clamp(120, 0, 100)        // 100（支持整数/浮点泛型）
util.Round(1.235, 2)           // 1.24
util.Round(1234, -2)           // 1200
util.Floor(1.239, 2)           // 1.23
util.Ceil(1.231, 2)            // 1.24
util.FormatFloat(1.2, 2)       // "1.20"
util.FormatFloat(12.6, -1)     // "13"（负 places 视为 0）
util.FormatThousands(-1234567) // "-1,234,567"
v, err := util.Divide(7, 2)    // 3.5；除数为 0 返回 error
```

> `Round`/`Floor`/`Ceil` 基于 `float64`，不用于金融精确计算；金额请存最小货币单位整数或使用 decimal 方案。

## 6. 在生成项目中使用

`axon new` 生成的项目已带示例 `examples/utils.go`：

```go
package examples

import (
	"time"

	"github.com/yekern/axon/util"
)

func UtilsDemo(rawPage, rawActive string) (int, bool, string, []string) {
	page := util.ToIntDefault(rawPage, 1)
	active := util.ToBoolDefault(rawActive, false)
	keywords := util.SplitAndTrim(" axon, web, , toolkit ", ",")
	keywords = util.Unique(keywords)
	names := util.Map(keywords, util.ToPascalCase)
	now := time.Date(2024, 3, 15, 13, 45, 56, 0, time.UTC)
	return util.Clamp(page, 1, 100), active, util.FormatDateTime(now), names
}
```

生成项目不再依赖 `github.com/duke-git/lancet/v2`；`go.mod` 只保留 `github.com/yekern/axon` 与业务显式需要的依赖。

## 7. 验证

```bash
go test ./util ./scaffold
```

框架测试覆盖转换溢出/非法值/NaN/类型化 nil、字符串 rune 截断与命名转换、切片不变性、时间边界（闰月/月底/日差）与数字取整/千分位。
