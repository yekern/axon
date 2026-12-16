package router

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/i18n"
	"github.com/yekern/axon/validate"
)

func testValidateI18n(t *testing.T) *i18n.Manager {
	t.Helper()
	dir := t.TempDir()
	zh := `
validation.required = "{{.Field}} 必填"
validation.email = "{{.Field}} 格式不正确"
validation.min = "{{.Field}} 最小为 {{.Param}}"
`
	en := `
validation.required = "{{.Field}} is required"
validation.email = "{{.Field}} is not a valid email"
validation.min = "{{.Field}} must be at least {{.Param}}"
`
	if err := os.WriteFile(filepath.Join(dir, "zh.toml"), []byte(zh), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "en.toml"), []byte(en), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := i18n.New(config.I18nConfig{Default: "zh", Languages: []string{"zh", "en"}, Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

type createUserReq struct {
	Email string `json:"email" form:"email" validate:"required,email"`
	Age   int    `json:"age" form:"age" validate:"min=18"`
}

type errorBody struct {
	Code int               `json:"code"`
	Data map[string]string `json:"data"`
}

func TestContextValidate(t *testing.T) {
	r := newTestRouter(t)
	m := testValidateI18n(t)
	r.SetI18n(m)
	r.SetValidator(validate.New(m))

	r.POST("/users", func(c *Context) {
		if l := c.Query("lang"); l != "" {
			c.SetLang(l)
		}
		var in createUserReq
		if !c.BindAndValidate(&in) {
			return
		}
		c.Success(in)
	})

	// Invalid JSON → 422 envelope with localized field errors (default zh).
	w := doRequestBody(t, r, "POST", "/users", "application/json", `{"email":"bad","age":10}`)
	if w.Code != 422 {
		t.Fatalf("status = %d, want 422; body=%s", w.Code, w.Body.String())
	}
	var body errorBody
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if body.Code != 10001 {
		t.Errorf("code = %d, want 10001", body.Code)
	}
	if body.Data["email"] != "email 格式不正确" {
		t.Errorf("zh email = %q", body.Data["email"])
	}
	if body.Data["age"] != "age 最小为 18" {
		t.Errorf("zh age = %q", body.Data["age"])
	}

	// English via c.SetLang (same path the lang middleware uses).
	w = doRequestBody(t, r, "POST", "/users?lang=en", "application/json", `{"email":"bad","age":10}`)
	if w.Code != 422 {
		t.Fatalf("status = %d, want 422", w.Code)
	}
	body = errorBody{}
	json.Unmarshal(w.Body.Bytes(), &body)
	if body.Data["email"] != "email is not a valid email" || body.Data["age"] != "age must be at least 18" {
		t.Errorf("en data = %v", body.Data)
	}

	// Form binding runs through the same validation path.
	w = doRequestBody(t, r, "POST", "/users?lang=en", "application/x-www-form-urlencoded", "email=bad&age=10")
	if w.Code != 422 {
		t.Fatalf("form status = %d, want 422; body=%s", w.Code, w.Body.String())
	}
	body = errorBody{}
	json.Unmarshal(w.Body.Bytes(), &body)
	if body.Data["email"] != "email is not a valid email" || body.Data["age"] != "age must be at least 18" {
		t.Errorf("form data = %v", body.Data)
	}

	// Valid request proceeds to the handler and returns success.
	w = doRequestBody(t, r, "POST", "/users", "application/json", `{"email":"a@example.com","age":20}`)
	if w.Code != 200 {
		t.Fatalf("valid status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"email":"a@example.com"`) {
		t.Errorf("valid body = %s", w.Body.String())
	}

	// Malformed JSON → generic 422 (not field validation).
	w = doRequestBody(t, r, "POST", "/users", "application/json", `{"email":`)
	if w.Code != 422 {
		t.Fatalf("malformed status = %d, want 422", w.Code)
	}
}
