# 工厂与数据填充（factory + faker + seeder）

> 状态：已确认｜日期：2026-12-16
> 关联代码：`factory/`、`seed/`、`cmd/seed.go`
> 契约：无独立配置（纯代码能力）
> 取代：无｜被取代：无

## 1. 需求

测试与开发 seed 需要假数据：测试造数（factory）、随机假数据（faker）、批量初始化（seeder）。

## 2. faker（假数据）

引用 `github.com/brianvoe/gofakeit/v7`（Go 事实标准，活跃维护），**直接引用、不封装**（同 lancet）：

- 业务/测试代码 `import "github.com/brianvoe/gofakeit/v7"` 即用；`axon new` 生成的 `go.mod` 直接带该依赖（归入 T9）。
- **确定性**：`faker := gofakeit.New(seed)`，同 seed 同数据，测试可复现。
- **结构体填充**：`gofakeit.Struct(&model)` 按字段名/类型推断填充（复杂/关联字段建议在 factory 里显式写）。

## 3. Factory（模型工厂）

框架提供轻量工厂（泛型），解决「测试里反复手写构造模型」：

```go
// factory/factory.go
type Definition[T any] struct{ /* name, build, states */ }

func Define[T any](name string, build func(f *gofakeit.Faker) T) *Definition[T]
func (d *Definition[T]) State(name string, apply func(T) T) *Definition[T]

func Make[T any](name string, opts ...Option) T                       // 内存构建，不落库
func Create[T any](name string, db *gorm.DB, opts ...Option) T        // 构建并落库
func Count[T any](name string, n int, db *gorm.DB, opts ...Option) []T // 批量

// Option：WithState("admin")、WithOverrides(func(T) T)、WithSeed(n)（确定性）
```

- **Make**（内存）/ **Create**（落库）/ **Count**（批量）；`State` 定义命名变体（admin/active）。
- **确定性**：`WithSeed(n)` 同 seed 产出相同数据，测试可复现。
- 定义放项目的 `database/factories/`（`make factory` 生成），框架只提供 `factory` 机制与选项。

## 4. Seeder（数据填充）

```go
// seed/seeder.go
type Seeder interface {
    Run(ctx context.Context) error
}

func Register(name string, s Seeder) // 注册（可按顺序多次调用）
```

- 命令：`axon seed`（全量）、`axon seed --only users`（单个）。
- 按注册顺序执行；依赖顺序用 `--only` 手动控制；任一 seeder 返回 error 则中止并报错。
- **生产保护**：`app.env=production` 下需显式 `--force`（防误刷生产库，与 migrate 同款保护）。
- 定义放项目 `database/seeders/`（`make seeder` 生成），框架提供 `Seeder` 接口 + 注册表 + `seed` 命令。

## 5. make 命令

| 命令 | 生成文件 |
|---|---|
| `axon make factory <Name>` | `database/factories/<name>.go`（`Define` 骨架 + gofakeit 填充） |
| `axon make seeder <Name>` | `database/seeders/<name>.go`（`Seeder` 骨架） |

## 6. 决策

| 编号 | 问题 | 结论 |
|---|---|---|
| Q-22 | 工厂/填充 | faker 用 gofakeit/v7 直接引用；框架提供轻量 Factory + Seeder + `axon seed` |

## 7. 任务

- T28 工厂与填充：`factory`（Define/Make/Create/Count/State/WithSeed）+ `seed`（Seeder 接口 + Register + `axon seed [--only][--force]`）+ `make factory`/`make seeder`。
