package validate

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/go-playground/validator/v10"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/i18n"
)

func testI18n(t *testing.T) *i18n.Manager {
	t.Helper()
	dir := t.TempDir()
	zh := `
validation.required = "{{.Field}} 必填"
validation.email = "{{.Field}} 格式不正确"
validation.min = "{{.Field}} 最小为 {{.Param}}"
validation.mobile = "{{.Field}} 不是有效手机号"
`
	en := `
validation.required = "{{.Field}} is required"
validation.email = "{{.Field}} is not a valid email"
validation.min = "{{.Field}} must be at least {{.Param}}"
validation.mobile = "{{.Field}} is not a valid mobile"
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

type user struct {
	Email string `json:"email,omitempty" validate:"required,email"`
	Name  string `json:"name" validate:"required"`
	Age   int    `json:"age" validate:"min=18"`
}

func TestStruct(t *testing.T) {
	v := New(testI18n(t))

	errs := v.Struct(user{Email: "not-an-email", Age: 10})
	if len(errs) != 3 {
		t.Fatalf("errs = %+v, want 3 field errors", errs)
	}
	byField := map[string]FieldError{}
	for _, e := range errs {
		byField[e.Field] = e
	}
	if e := byField["email"]; e.Tag != "email" {
		t.Errorf("email error = %+v, want tag email", e)
	}
	if e := byField["name"]; e.Tag != "required" {
		t.Errorf("name error = %+v, want tag required", e)
	}
	if e := byField["age"]; e.Tag != "min" || e.Param != "18" {
		t.Errorf("age error = %+v, want tag min param 18", e)
	}

	if errs := v.Struct(user{Email: "a@example.com", Name: "Alice", Age: 20}); len(errs) != 0 {
		t.Fatalf("valid struct errors = %+v", errs)
	}

	// Fields without a json/form tag fall back to the Go field name.
	type raw struct {
		Count int `validate:"min=1"`
	}
	rawErrs := v.Struct(raw{})
	if len(rawErrs) != 1 || rawErrs[0].Field != "Count" || rawErrs[0].Param != "1" {
		t.Fatalf("untagged field error = %+v", rawErrs)
	}

	// Non-struct input surfaces as an invalid error instead of panicking.
	bad := v.Struct("not a struct")
	if len(bad) != 1 || bad[0].Tag != "invalid" {
		t.Fatalf("non-struct = %+v, want one invalid error", bad)
	}

	// Nested struct errors keep their dotted path (no map-key collision).
	type address struct {
		Email string `json:"email" validate:"required,email"`
	}
	type account struct {
		Billing  address `json:"billing"`
		Shipping address `json:"shipping"`
	}
	nested := v.Struct(account{Billing: address{Email: ""}, Shipping: address{Email: "bad"}})
	if len(nested) != 2 {
		t.Fatalf("nested errors = %+v, want 2", nested)
	}
	byPath := map[string]FieldError{}
	for _, e := range nested {
		byPath[e.Field] = e
	}
	if e, ok := byPath["billing.email"]; !ok || e.Tag != "required" {
		t.Errorf("billing.email = %+v", byPath["billing.email"])
	}
	if e, ok := byPath["shipping.email"]; !ok || e.Tag != "email" {
		t.Errorf("shipping.email = %+v", byPath["shipping.email"])
	}
	nestedTr := v.Translate(nested, "en")
	if nestedTr["billing.email"] != "billing.email is required" ||
		nestedTr["shipping.email"] != "shipping.email is not a valid email" {
		t.Errorf("nested translate = %v", nestedTr)
	}
}

func TestTranslate(t *testing.T) {
	v := New(testI18n(t))
	errs := v.Struct(user{Email: "bad", Age: 10})

	zh := v.Translate(errs, "zh")
	if zh["email"] != "email 格式不正确" {
		t.Errorf("zh email = %q", zh["email"])
	}
	if zh["name"] != "name 必填" {
		t.Errorf("zh name = %q", zh["name"])
	}
	if zh["age"] != "age 最小为 18" {
		t.Errorf("zh age = %q", zh["age"])
	}

	en := v.Translate(errs, "en")
	if en["email"] != "email is not a valid email" {
		t.Errorf("en email = %q", en["email"])
	}
	if en["age"] != "age must be at least 18" {
		t.Errorf("en age = %q", en["age"])
	}

	// Unknown language falls back to the default language.
	fr := v.Translate(errs, "fr")
	if fr["name"] != "name 必填" {
		t.Errorf("fallback = %q, want default language", fr["name"])
	}

	// Without an i18n manager, Translate returns the message key.
	noI18n := New(nil)
	if got := noI18n.Translate(errs, "en")["email"]; got != "validation.email" {
		t.Errorf("nil i18n = %q, want validation.email", got)
	}
}

func TestCustom(t *testing.T) {
	v := New(testI18n(t))
	mobileRule := func(fl validator.FieldLevel) bool {
		s := fl.Field().String()
		return len(s) == 11 && strings.HasPrefix(s, "1")
	}
	if err := v.Register("mobile", mobileRule, "validation.mobile"); err != nil {
		t.Fatalf("Register: %v", err)
	}

	type req struct {
		Phone string `json:"phone" validate:"mobile"`
	}
	errs := v.Struct(req{Phone: "12345"})
	if len(errs) != 1 || errs[0].Field != "phone" || errs[0].Tag != "mobile" {
		t.Fatalf("custom error = %+v", errs)
	}
	if got := v.Translate(errs, "zh")["phone"]; got != "phone 不是有效手机号" {
		t.Errorf("zh custom = %q", got)
	}
	if got := v.Translate(errs, "en")["phone"]; got != "phone is not a valid mobile" {
		t.Errorf("en custom = %q", got)
	}
	if errs := v.Struct(req{Phone: "13800000000"}); len(errs) != 0 {
		t.Errorf("valid mobile errors = %+v", errs)
	}

	// Registration validation.
	if err := v.Register("", mobileRule, "validation.x"); err == nil {
		t.Error("empty tag should error")
	}
	if err := v.Register("bad", nil, "validation.x"); err == nil {
		t.Error("nil rule should error")
	}
	// Restricted/invalid tags panic inside validator; Register turns them into
	// errors instead of crashing startup.
	if err := v.Register("required", mobileRule, "validation.x"); err == nil {
		t.Error("restricted tag should error")
	}
	if err := v.Register("bad,tag", mobileRule, "validation.x"); err == nil {
		t.Error("invalid tag should error")
	}

	// An empty msgID resets a previously bound custom key to validation.<tag>.
	noI18n := New(nil)
	if err := noI18n.Register("even", mobileRule, "validation.special"); err != nil {
		t.Fatalf("Register even: %v", err)
	}
	type num struct {
		N string `json:"n" validate:"even"`
	}
	if got := noI18n.Translate(noI18n.Struct(num{N: "x"}), "en")["n"]; got != "validation.special" {
		t.Errorf("custom key = %q, want validation.special", got)
	}
	if err := noI18n.Register("even", mobileRule, ""); err != nil {
		t.Fatalf("re-register even: %v", err)
	}
	if got := noI18n.Translate(noI18n.Struct(num{N: "x"}), "en")["n"]; got != "validation.even" {
		t.Errorf("reset key = %q, want validation.even", got)
	}

	// Concurrent validation and registration are race-free.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = v.Struct(req{Phone: "13800000000"})
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = v.Register("even", mobileRule, "validation.mobile")
	}()
	wg.Wait()
}
