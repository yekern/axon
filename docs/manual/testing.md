# 测试(testutil)

> 状态:已确认|日期:2026-12-17
> 关联代码:`testutil/`、`docs/architecture/testing.md`
> 契约:[testing.md](../architecture/testing.md)
> 取代:无|被取代:无

## 1. 配置

无生产配置段;测试使用 Go `testing` + `net/http/httptest` + 框架 `testutil`。框架本身不强制依赖 mock 库:需要 mock 时优先使用接口 fake,业务项目可按需自行引入 `github.com/stretchr/testify/mock`。

## 2. HTTP Handler 测试

`testutil.NewApp(t, opts...)` 构造轻量 HTTP harness(不运行完整 bootstrap/providers):

- 选项:`WithConfig(cfg)`(router base URL、max body、注入 `support.ConfigKey`(`"axon:config"`) KV)、`WithMiddleware(mws...)`、`WithAuthFactory(authFactory, permFactory...)`(覆盖鉴权/权限工厂,默认允许已注入 identity 的请求通过权限检查)。
- 请求级:`WithAuth(id)` 注入 `*support.Identity` 绕过 JWT、`WithHeader(k,v)`、`WithJSON(body)`。
- `app.Router` 可直接注册路由。

```go
package handlers_test

import (
    "net/http"
    "testing"

    "github.com/yekern/axon/router"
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
        Code int               `json:"code"`
        Data map[string]string `json:"data"`
    }
    app.GET("/hello").Do().AssertStatus(http.StatusOK).JSON(&env)
    if env.Data["msg"] != "hi" {
        t.Fatalf("data = %+v", env.Data)
    }
}
```

`Request` harness 支持 `GET/POST/PUT/DELETE`、`WithHeader`、`WithJSON`、`WithAuth`(注入 `support.Identity` 模拟已登录用户);query 直接写在路径中(如 `/x?page=2`)。响应断言为 `AssertStatus`、`AssertCode`、`JSON`(没有 `AssertData`;需要取字段时用 `JSON` 解码)。

## 3. 数据库测试

```go
package repository_test

import (
    "context"
    "testing"

    "github.com/yekern/axon/database"
    "github.com/yekern/axon/testutil"
)

type User struct {
    ID   uint `gorm:"primaryKey"`
    Name string
}

func TestUserRepository(t *testing.T) {
    // 独立 sqlite 内存库;WithModels 自动 AutoMigrate,或用 WithMigrations(dir) 跑 goose 迁移
    db := testutil.TestDB(t, testutil.WithModels(&User{}))
    repo := database.NewRepository[User](db)
    u := &User{Name: "alice"}
    if err := repo.Create(context.Background(), u); err != nil {
        t.Fatal(err)
    }
    var got User
    if err := repo.FirstByID(context.Background(), u.ID, &got); err != nil {
        t.Fatal(err)
    }
    if got.Name != "alice" {
        t.Fatalf("got %+v", got)
    }
}
```

- 每个测试独立内存库(`file:testutil-<n>?mode=memory&cache=shared` 唯一命名),默认单连接避免 SQLite shared-cache 锁;测试结束自动关闭连接。
- `WithModels(...)` 调用 `database.AutoMigrate`;`WithMigrations(dir)` 执行版本化 SQL;`WithConnection(conn)` 可指定真实 mysql/postgres 测试库(显式 Driver/DSN)。
- 生成 handler 测试:`axon make handler User && axon make test User` 生成 `internal/handlers/user_test.go`(基于 `testutil.NewApp`,断言 `AssertStatus/AssertCode`);若改动了 handler 构造依赖需同步调整测试构造调用。

## 4. 运行测试

```bash
go test ./...
go test -race ./router ./cookie ./cache ./queue ./session ./websocket
go test ./bootstrap -run TestBootstrapCookie -v   # 单个测试示例(框架仓库内)
```
生成项目内测试示例：`go test ./internal/handlers -run TestUser -v`（先执行 `axon make handler User && axon make test User`）。

- 生成项目示例:`scripts` 无;按需为 handler/service 补 `_test.go`;框架自身测试可作为参照:
  - `testutil/testutil_test.go`(App/Request/WithAuth/Assert/TestDB)
  - `router/*_test.go`、`bootstrap/*_test.go`、各能力包 `*_test.go`。

## 5. 注意

- `testutil` 的 `NewApp` 不运行生产静态/中间件完整链;需要端到端中间件行为时用 `bootstrap.Bootstrap` + `miniredis`/temp sqlite(参考 `bootstrap/bootstrap_test.go`)。
- 例如:限流失败回退、通知丢头重投去重、Redis 延迟原子迁移、WebSocket 入站回调、`SetCache` 传播等用例覆盖了框架近期边界;并发敏感包在改动后应运行 `go test -race ./bootstrap ./router ./session ./queue ./auth ./notification ./websocket`。
- 测试中若调用 `bootstrap.Bootstrap`,务必 `defer bootstrap.RunCloseHooks()` 清理 hooks/probes。
- 并发测试注意全局 `time.Local`/全局 tracing/logger 的隔离;`bootstrap.Bootstrap` 仅在时区变化时写 `time.Local`,且会等待 websocket bus 订阅 goroutine 退出,`go test -race ./bootstrap ./router` 已通过。
