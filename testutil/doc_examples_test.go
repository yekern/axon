package testutil_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/yekern/axon/database"
	"github.com/yekern/axon/router"
	"github.com/yekern/axon/testutil"
)

// Keep the HTTP handler example in docs/manual/testing.md compile-checked.
func TestManualHelloExample(t *testing.T) {
	app := testutil.NewApp(t)
	app.Router.GET("/hello", func(c *router.Context) {
		c.Success(map[string]string{"msg": "hi"})
	})

	app.GET("/hello").Do().AssertStatus(http.StatusOK).AssertCode(0)
	var env struct {
		Code int               `json:"code"`
		Data map[string]string `json:"data"`
	}
	app.GET("/hello").Do().AssertStatus(http.StatusOK).JSON(&env)
	if env.Data["msg"] != "hi" {
		t.Fatalf("data = %+v", env.Data)
	}
}

type manualUser struct {
	ID   uint `gorm:"primaryKey"`
	Name string
}

// Keep the DB/Repository example in docs/manual/testing.md compile-checked.
func TestManualRepositoryExample(t *testing.T) {
	db := testutil.TestDB(t, testutil.WithModels(&manualUser{}))
	repo := database.NewRepository[manualUser](db)
	u := &manualUser{Name: "alice"}
	if err := repo.Create(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	var got manualUser
	if err := repo.FirstByID(context.Background(), u.ID, &got); err != nil {
		t.Fatal(err)
	}
	if got.Name != "alice" {
		t.Fatalf("got %+v", got)
	}
}
