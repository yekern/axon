# 测试(testutil)

> 状态:已确认|日期:2026-12-17
> 关联代码:`testutil/`、`docs/architecture/testing.md`
> 契约:[testing.md](../architecture/testing.md)
> 取代:无|被取代:无

## 1. 配置

无生产配置段;测试使用 Go `testing` + `net/http/httptest` + 框架 `testutil`,依赖 mock 用 `github.com/stretchr/testify/mock`。

## 2. HTTP Handler 测试

`testutil.NewApp(t, opts...)` 构造轻量组合根:

- 默认 sqlite 内存数据库(cache/redis 用 test stub/可选);
- 可注入 `WithConfig`、`WithMiddleware`、`WithAuth`、`WithProviders` 等选项(以实现导出为准);
- `app.Router` 可直接注册路由。

```go
package handlers_test

import (
    "net/http"
    "testing"
    "github.com/yekern/axon/testutil"
)

func TestHello(t *testing.T) {
    app := testutil.NewApp(t)
    app.Router.GET("/hello", func(c *router.Context) {
        c.Success(map[string]string{"msg": "hi"})
    })

    app.GET("/hello").Do().AssertStatus(http.StatusOK).AssertCode(0)
    // 或捕获 JSON:
    var env struct {
        Code int                    `json:"code"`
        Data map[string]string      `json:"data"`
    }
    app.GET("/hello").Do().AssertStatus(http.StatusOK).JSON(&env)
    if env.Data["msg"] != "hi" { t.Fatalf("data = %+v", env.Data) }
}
```

`Request` harness 支持 `GET/POST/PUT/DELETE`、header、JSON body、query、cookie;`WithAuth` 可注入 `support.Identity` 模拟已登录用户;响应断言 `AssertStatus`、`AssertCode`、`AssertData`、`JSON` 等。

## 3. 数据库测试

```go
func TestUserRepository(t *testing.T) {
    db := testutil.TestDB(t) // 独立 sqlite 内存库 + Migrator 迁移
    repo := database.NewRepository[models.User](db)
    u := &models.User{Name: "alice"}
    if err := repo.Create(context.Background(), u); err != nil { t.Fatal(err) }
    var got models.User
    if err := repo.FirstByID(context.Background(), u.ID, &got); err != nil { t.Fatal(err) }
    if got.Name != "alice" { t.Fatalf("got %+v", got) }
}
```

- 每个测试独立内存库(`file:testutil-<n>?mode=memory&cache=shared` 唯一命名),默认单连接避免 SQLite shared-cache 锁;TestDB 自动 `AutoMigrate` 传入模型,测试结束清理。
- 需要真实 mysql/postgres 语义时用 `TestDB`/选项指定外部连接(显式 Driver/DSN)。

## 4. 运行测试

```bash
go test ./...
go test -race ./router ./cookie ./cache ./queue ./session ./websocket
go test ./handler_pkg -run TestHello -v
```

- 生成项目示例:`scripts` 无;按需为 handler/service 补 `_test.go`;框架自身测试可作为参照:
  - `testutil/testutil_test.go`(App/Request/WithAuth/Assert/TestDB)
  - `router/*_test.go`、`bootstrap/*_test.go`、各能力包 `*_test.go`。

## 5. 注意

- `testutil` 的 `NewApp` 不运行生产静态/中间件完整链;需要端到端中间件行为时用 `bootstrap.Bootstrap` + `miniredis`/temp sqlite(参考 `bootstrap/bootstrap_test.go`)。
- 测试中若调用 `bootstrap.Bootstrap`,务必 `defer bootstrap.RunCloseHooks()` 清理 hooks/probes。
- 并发测试注意全局 `time.Local`/全局 tracing/logger 的隔离(框架新增 bootstrap 用例单独 `-race` 验证时注意已知 `applyEnv` 全局时区写入问题)。
