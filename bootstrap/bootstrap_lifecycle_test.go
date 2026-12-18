package bootstrap_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/brianvoe/gofakeit/v7"
	"github.com/gin-gonic/gin"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/grpc"

	"github.com/yekern/axon"
	"github.com/yekern/axon/bootstrap"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/crypt"
	"github.com/yekern/axon/database"
	"github.com/yekern/axon/factory"
	"github.com/yekern/axon/router"
	"github.com/yekern/axon/support"
	"github.com/yekern/axon/tracing"
)

func TestApplicationLifecycleHookAndProbeIsolation(t *testing.T) {
	app := axon.NewApplication("lifecycle", "0.0.0")
	var order []string
	app.OnClose(nil)
	app.RegisterProbe("", nil)
	app.RegisterProbe("nil-probe", nil)
	app.RegisterProbe("bad", func() error { return errors.New("bad probe") })
	app.RegisterProbe("panic", func() error { panic("probe exploded") })
	app.OnClose(func() { order = append(order, "first") })
	app.OnClose(func() { panic("hook exploded") })
	app.OnClose(func() { order = append(order, "last") })
	app.Close()
	if len(order) != 2 || order[0] != "last" || order[1] != "first" {
		t.Fatalf("close hook order = %v, want [last first]", order)
	}
	app.Close() // idempotent: hooks already consumed
	if len(order) != 2 {
		t.Fatalf("second Close executed hooks again: %v", order)
	}
	failures := app.RunProbes()
	if len(failures) != 2 {
		t.Fatalf("probe failures = %v, want bad + panic", failures)
	}
	if err := failures["bad"]; err == nil || err.Error() != "bad probe" {
		t.Fatalf("bad probe failure = %v", err)
	}
	if err := failures["panic"]; err == nil || !strings.Contains(err.Error(), "panic") {
		t.Fatalf("panic probe failure = %v, want panic error", err)
	}
	if _, ok := failures["nil-probe"]; ok {
		t.Fatalf("nil probe was registered: %v", failures)
	}
}

func TestApplicationLifecycleMultiAppIsolation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	appA, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "app-a", Version: "0.0.0", ConfigPath: testConfig(t, mr.Addr()),
	})
	if err != nil {
		t.Fatalf("Bootstrap A: %v", err)
	}
	appB, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "app-b", Version: "0.0.0", ConfigPath: testConfig(t, mr.Addr()),
	})
	if err != nil {
		appA.Close()
		t.Fatalf("Bootstrap B: %v", err)
	}
	t.Cleanup(func() {
		appA.Close()
		appB.Close()
		bootstrap.RunCloseHooks()
	})

	var closedA, closedB int
	var orderA []string
	appA.OnClose(func() { orderA = append(orderA, "a1") })
	appA.OnClose(func() { panic("a hook panic") })
	appA.OnClose(func() { orderA = append(orderA, "a2") })
	appA.OnClose(func() { closedA++ })
	appB.OnClose(func() { closedB++ })
	probeACalls, probeBCalls := 0, 0
	appA.RegisterProbe("only-a", func() error { probeACalls++; return nil })
	appB.RegisterProbe("only-b", func() error { probeBCalls++; return errors.New("b failed") })

	failuresA := appA.RunProbes()
	failuresB := appB.RunProbes()
	if probeACalls != 1 || probeBCalls != 1 {
		t.Fatalf("probe calls A=%d B=%d, want 1/1", probeACalls, probeBCalls)
	}
	if _, ok := failuresA["only-b"]; ok {
		t.Fatal("app A ran app B's probe")
	}
	if _, ok := failuresB["only-a"]; ok {
		t.Fatal("app B ran app A's probe")
	}
	if err := failuresB["only-b"]; err == nil {
		t.Fatal("app B missing its probe failure")
	}

	appA.Close()
	if closedA != 1 || closedB != 0 {
		t.Fatalf("after A.Close hooks: A=%d B=%d, want 1/0", closedA, closedB)
	}
	if len(orderA) != 2 || orderA[0] != "a2" || orderA[1] != "a1" {
		t.Fatalf("A hook order after panic recovery = %v, want [a2 a1]", orderA)
	}
	appB.Close()
	if closedB != 1 {
		t.Fatalf("after B.Close B hooks = %d, want 1", closedB)
	}
}

func TestBootstrapReadyzRecoversPanicProbe(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "readyz-panic", Version: "0.0.0", ConfigPath: testConfig(t, mr.Addr()),
		Providers: []axon.Provider{func(a *axon.Application) error {
			a.RegisterProbe("panic", func() error { panic("probe exploded") })
			return nil
		}},
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	t.Cleanup(func() {
		app.Close()
		bootstrap.RunCloseHooks()
	})
	w := httptest.NewRecorder()
	app.Router().Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("/readyz status = %d, want 503 (body=%s)", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "panic") {
		t.Fatalf("/readyz body missing panic detail: %s", w.Body.String())
	}
}

type scopedPolicyA struct{}
type scopedPolicyB struct{}
type scopeFactoryUser struct {
	ID   uint
	Name string
}
type scopeRecord struct {
	database.Model
	Name string
}

type scopeEncrypted struct {
	database.Model
	Secret crypt.Encrypted
}

func (scopeEncrypted) TableName() string { return "scope_encrypted" }

type scopeSeeder struct{ called *bool }

func (s scopeSeeder) Run(context.Context) error {
	*s.called = true
	return nil
}

type allowScopedPolicy struct{}

func (allowScopedPolicy) Authorize(*support.Identity, string, any) bool { return true }

func TestTwoApplicationsScopedStateIsolation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgA := testConfig(t, mr.Addr())
	cfgB := testConfig(t, mr.Addr())
	appA, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "app-a", Version: "0.0.0", ConfigPath: cfgA,
		Configure: func(cfg *config.Config) error {
			cfg.App.Name = "app-a"
			cfg.App.Env = "local"
			cfg.App.Timezone = "UTC"
			cfg.App.SnowflakeNode = 11
			cfg.App.Key = "base64:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Bootstrap A: %v", err)
	}
	appB, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "app-b", Version: "0.0.0", ConfigPath: cfgB,
		Configure: func(cfg *config.Config) error {
			cfg.App.Name = "app-b"
			cfg.App.Env = "dev"
			cfg.App.Timezone = "Asia/Shanghai"
			cfg.App.SnowflakeNode = 22
			cfg.App.Key = "base64:AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Bootstrap B: %v", err)
	}
	t.Cleanup(func() {
		appA.Close()
		appB.Close()
		bootstrap.RunCloseHooks()
	})
	if appA.Env() != "local" || appB.Env() != "dev" {
		t.Fatalf("env isolation: A=%q B=%q", appA.Env(), appB.Env())
	}
	if appA.Location().String() != "UTC" || appB.Location().String() != "Asia/Shanghai" {
		t.Fatalf("location isolation: A=%s B=%s", appA.Location(), appB.Location())
	}
	if appA.Cron() == nil || appB.Cron() == nil ||
		appA.Cron().Location().String() != "UTC" || appB.Cron().Location().String() != "Asia/Shanghai" {
		t.Fatalf("cron location isolation: A=%v B=%v", appA.Cron().Location(), appB.Cron().Location())
	}
	if appA.SnowflakeNode() != 11 || appB.SnowflakeNode() != 22 {
		t.Fatalf("node isolation: A=%d B=%d", appA.SnowflakeNode(), appB.SnowflakeNode())
	}
	if appA.Logger() == nil || appB.Logger() == nil || appA.Logger() == appB.Logger() {
		t.Fatal("logger instances are not isolated")
	}
	if appA.Cipher() == appB.Cipher() || appA.CryptScope().Default() != appA.Cipher() || appB.CryptScope().Default() != appB.Cipher() {
		t.Fatal("cipher scope isolation failed")
	}
	ctA, err := appA.Cipher().Encrypt("a-secret")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := appA.CryptScope().Default().Decrypt(ctA); err != nil || got != "a-secret" {
		t.Fatalf("appA scoped decrypt = %q, %v", got, err)
	}
	if _, err := appB.Cipher().Decrypt(ctA); err == nil {
		t.Fatal("appB cipher decrypted appA ciphertext")
	}

	// Policy registries are per Application while still seeing the default
	// compatibility registry fallback.
	appA.RegisterPolicy("scopedPolicyA", allowScopedPolicy{})
	id := &support.Identity{UserID: "u1"}
	if !appA.PolicyRegistry().Can(id, nil, "read", scopedPolicyA{}) {
		t.Fatal("appA scoped policy not visible to appA")
	}
	if appB.PolicyRegistry().Can(id, nil, "read", scopedPolicyA{}) {
		t.Fatal("appA scoped policy leaked into appB")
	}
	appB.RegisterPolicy("scopedPolicyB", allowScopedPolicy{})
	if appA.PolicyRegistry().Can(id, nil, "read", scopedPolicyB{}) {
		t.Fatal("appB scoped policy leaked into appA")
	}

	// Factory registries are per Application.
	factory.DefineIn(appA.Factories(), "scope_user_a", func(f *gofakeit.Faker) scopeFactoryUser {
		return scopeFactoryUser{Name: f.Name()}
	})
	gotUser := factory.MakeIn[scopeFactoryUser](appA.Factories(), "scope_user_a")
	if gotUser.Name == "" {
		t.Fatal("appA factory produced empty name")
	}
	for _, name := range appB.Factories().Names() {
		if name == "scope_user_a" {
			t.Fatal("appA factory definition leaked into appB")
		}
	}

	// Seeder registries are per Application.
	seeded := false
	appA.Seeders().Register("scope_seed_a", scopeSeeder{called: &seeded})
	if err := appA.Seeders().Run(context.Background(), "scope_seed_a"); err != nil || !seeded {
		t.Fatalf("appA seeder run = %v, called=%v", err, seeded)
	}
	for _, name := range appB.Seeders().Names() {
		if name == "scope_seed_a" {
			t.Fatal("appA seeder leaked into appB")
		}
	}

	// Database Model ID/NowFunc scope is per Application even though the
	// compatibility globals currently point at appB.
	if err := appA.DB().AutoMigrate(&scopeRecord{}); err != nil {
		t.Fatal(err)
	}
	if err := appB.DB().AutoMigrate(&scopeRecord{}); err != nil {
		t.Fatal(err)
	}
	recA := scopeRecord{Name: "a"}
	if err := appA.DB().Create(&recA).Error; err != nil {
		t.Fatal(err)
	}
	recB := scopeRecord{Name: "b"}
	if err := appB.DB().Create(&recB).Error; err != nil {
		t.Fatal(err)
	}
	nodeA := (uint64(recA.ID) >> 12) & 0x3ff
	nodeB := (uint64(recB.ID) >> 12) & 0x3ff
	if nodeA != 11 || nodeB != 22 {
		t.Fatalf("database node scope leaked: A=%d B=%d", nodeA, nodeB)
	}
	if appA.DB().Config.NowFunc().Location().String() != "UTC" ||
		appB.DB().Config.NowFunc().Location().String() != "Asia/Shanghai" {
		t.Fatal("database timestamp location scope leaked")
	}

	// Encrypted GORM fields use each Application's cipher scope, independent
	// of whichever Application owns the global compatibility default.
	if err := database.AutoMigrate(appA.DB(), &scopeEncrypted{}); err != nil {
		t.Fatalf("migrate encrypted A: %v", err)
	}
	if err := database.AutoMigrate(appB.DB(), &scopeEncrypted{}); err != nil {
		t.Fatalf("migrate encrypted B: %v", err)
	}
	prevDefault := crypt.Default()
	defer crypt.SetDefault(prevDefault)
	crypt.SetDefault(appA.Cipher())
	encA := scopeEncrypted{Secret: crypt.NewEncrypted("secret-a")}
	if err := appA.DB().Create(&encA).Error; err != nil {
		t.Fatalf("create encrypted A: %v", err)
	}
	encB := scopeEncrypted{Secret: crypt.NewEncrypted("secret-b")}
	if err := appB.DB().Create(&encB).Error; err != nil {
		t.Fatalf("create encrypted B: %v", err)
	}
	var rawA, rawB string
	if err := appA.DB().Raw("SELECT secret FROM scope_encrypted WHERE id = ?", encA.ID).Scan(&rawA).Error; err != nil {
		t.Fatal(err)
	}
	if err := appB.DB().Raw("SELECT secret FROM scope_encrypted WHERE id = ?", encB.ID).Scan(&rawB).Error; err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(rawA, "v3:"+appA.Cipher().KeyID()+":") ||
		!strings.HasPrefix(rawB, "v3:"+appB.Cipher().KeyID()+":") {
		t.Fatalf("encrypted cipher scope leaked: A=%q B=%q", rawA, rawB)
	}
	crypt.SetDefault(appA.Cipher())
	var readA, readB scopeEncrypted
	if err := appA.DB().First(&readA, encA.ID).Error; err != nil || readA.Secret.String() != "secret-a" {
		t.Fatalf("read encrypted A = %q, %v", readA.Secret.String(), err)
	}
	if err := appB.DB().First(&readB, encB.ID).Error; err != nil || readB.Secret.String() != "secret-b" {
		t.Fatalf("read encrypted B = %q, %v", readB.Secret.String(), err)
	}
	if err := appA.DB().Model(&readA).Update("secret", crypt.NewEncrypted("secret-a2")).Error; err != nil {
		t.Fatalf("update encrypted A: %v", err)
	}
	if err := appA.DB().Raw("SELECT secret FROM scope_encrypted WHERE id = ?", encA.ID).Scan(&rawA).Error; err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(rawA, "v3:"+appA.Cipher().KeyID()+":") {
		t.Fatalf("updated encrypted A key = %q", rawA)
	}

	// Failed startup with conflicting scoped config must restore compatibility
	// globals and leave the running Application's scoped state intact.
	failPath := testConfig(t, mr.Addr())
	_, err = bootstrap.Bootstrap(bootstrap.Options{
		Name: "app-fail", Version: "0.0.0", ConfigPath: failPath,
		Configure: func(cfg *config.Config) error {
			cfg.App.Name = "app-fail"
			cfg.App.Env = "local"
			cfg.App.Timezone = "UTC"
			cfg.App.SnowflakeNode = 99
			return nil
		},
		Providers: []axon.Provider{func(*axon.Application) error {
			return errors.New("provider fail after scope apply")
		}},
	})
	if err == nil {
		t.Fatal("expected failing Bootstrap")
	}
	if appA.SnowflakeNode() != 11 || appB.SnowflakeNode() != 22 || appA.Location().String() != "UTC" {
		t.Fatal("failed bootstrap mutated existing Application scoped state")
	}
	if database.SnowflakeNodeID() != 22 {
		t.Fatalf("failed bootstrap did not restore global compatibility node: %d", database.SnowflakeNodeID())
	}
}

func TestBootstrapDefaultCipherOwnership(t *testing.T) {
	gin.SetMode(gin.TestMode)
	prev := crypt.Default()
	t.Cleanup(func() { crypt.SetDefault(prev) })
	prevCipher, err := crypt.NewCipher("base64:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	if err != nil {
		t.Fatal(err)
	}
	crypt.SetDefault(prevCipher)
	assertDefaultRoundTrip := func(t *testing.T, want, plain string) {
		t.Helper()
		if crypt.Default() == nil {
			t.Fatalf("%s: default cipher is nil", want)
		}
		ct, err := crypt.NewEncrypted(plain).Value()
		if err != nil {
			t.Fatalf("%s: Value: %v", want, err)
		}
		var got crypt.Encrypted
		if err := got.Scan(ct); err != nil {
			t.Fatalf("%s: Scan: %v", want, err)
		}
		if got.String() != plain {
			t.Fatalf("%s: round trip = %q, want %q", want, got.String(), plain)
		}
	}

	// Failed startup after cipher assembly must restore the prior cipher.
	mr := miniredis.RunT(t)
	_, err = bootstrap.Bootstrap(bootstrap.Options{
		Name: "cipher-fail", Version: "0.0.0", ConfigPath: testConfig(t, mr.Addr()),
		Providers: []axon.Provider{func(*axon.Application) error {
			return errors.New("provider failed after cipher")
		}},
	})
	if err == nil {
		t.Fatal("expected provider failure")
	}
	if crypt.Default() != prevCipher {
		t.Fatal("failed startup did not restore previous default cipher")
	}
	assertDefaultRoundTrip(t, "previous after failure", "keep-working")

	// Successful close restores the prior cipher only when this app still owns
	// the default; a later owner must not be clobbered.
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "cipher-close", Version: "0.0.0", ConfigPath: testConfig(t, miniredis.RunT(t).Addr()),
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	if crypt.Default() == prevCipher {
		t.Fatal("successful Bootstrap did not install its cipher")
	}
	app.Close()
	if crypt.Default() != prevCipher {
		t.Fatal("successful close did not restore previous default cipher")
	}
	assertDefaultRoundTrip(t, "previous after close", "still-working")

	app2, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "cipher-owner", Version: "0.0.0", ConfigPath: testConfig(t, miniredis.RunT(t).Addr()),
	})
	if err != nil {
		t.Fatalf("Bootstrap app2: %v", err)
	}
	otherCipher, err := crypt.NewCipher("base64:BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB=")
	if err != nil {
		app2.Close()
		t.Fatal(err)
	}
	crypt.SetDefault(otherCipher)
	app2.Close()
	if crypt.Default() != otherCipher {
		t.Fatal("closing app2 clobbered a later cipher owner")
	}
	crypt.SetDefault(prevCipher)
}

func TestPackageShimsIgnoreClosedActiveApplication(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "closed-active", Version: "0.0.0", ConfigPath: testConfig(t, mr.Addr()),
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	app.RegisterProbe("closed-app-probe", func() error { return errors.New("closed app probe") })
	app.Close()
	failures := bootstrap.RunProbes()
	if _, ok := failures["closed-app-probe"]; ok {
		t.Fatal("package probe shim targeted a closed Application")
	}
	bootstrap.RegisterProbe("closed-active-fallback-probe", func() error {
		return errors.New("fallback probe")
	})
	failures = bootstrap.RunProbes()
	if err := failures["closed-active-fallback-probe"]; err == nil {
		t.Fatal("package probe shim did not fall back after active app closed")
	}
}

func TestBootstrapLifecycleConcurrentCloseAndLateHook(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	app, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "lifecycle-race", Version: "0.0.0", ConfigPath: testConfig(t, mr.Addr()),
	})
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	t.Cleanup(func() { app.Close(); bootstrap.RunCloseHooks() })

	var preRuns atomic.Int32
	app.OnClose(func() { preRuns.Add(1) })
	const hooks = 16
	var total atomic.Int64
	var duplicates atomic.Int32
	perHook := make([]atomic.Int32, hooks)
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(hooks + 3)
	for i := range hooks {
		go func() {
			defer wg.Done()
			<-start
			app.OnClose(func() {
				if perHook[i].Add(1) != 1 {
					duplicates.Add(1)
				}
				total.Add(1)
			})
		}()
	}
	for range 3 {
		go func() { defer wg.Done(); <-start; app.Close() }()
	}
	close(start)
	wg.Wait()
	if preRuns.Load() != 1 || duplicates.Load() != 0 || total.Load() > hooks {
		t.Fatalf("hook results pre=%d duplicates=%d total=%d", preRuns.Load(), duplicates.Load(), total.Load())
	}
	before := total.Load()
	app.Close()
	app.Close()
	if total.Load() != before {
		t.Fatal("repeated Close executed hooks again")
	}
	var late atomic.Bool
	app.OnClose(func() { late.Store(true) })
	bootstrap.RunCloseHooks()
	if late.Load() || !app.Closed() {
		t.Fatalf("late hook ran=%v closed=%v", late.Load(), app.Closed())
	}
}

func TestFailedBootstrapRestoresActiveAppAndTracing(t *testing.T) {
	gin.SetMode(gin.TestMode)
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := grpc.NewServer()
	col := &bootstrapTraceCollector{}
	coltracepb.RegisterTraceServiceServer(srv, col)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)

	appendTracing := func(path, service string) {
		t.Helper()
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = fmt.Fprintf(f, "\n[tracing]\nenabled = true\nendpoint = %q\nsample_ratio = 1\nservice_name = %q\n", lis.Addr().String(), service)
		_ = f.Close()
	}

	mr := miniredis.RunT(t)
	cfgA := testConfig(t, mr.Addr())
	appendTracing(cfgA, "app-old")
	appA, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "app-old", Version: "0.0.0", ConfigPath: cfgA,
		Providers: []axon.Provider{func(a *axon.Application) error {
			a.Router().GET("/trace-old", func(c *router.Context) { c.String(http.StatusOK, "ok") })
			return nil
		}},
	})
	if err != nil {
		t.Fatalf("Bootstrap old: %v", err)
	}
	t.Cleanup(func() {
		appA.Close()
		bootstrap.RunCloseHooks()
	})
	oldProbeRan := false
	appA.RegisterProbe("old-active-probe", func() error {
		oldProbeRan = true
		return nil
	})
	if !tracing.Enabled() {
		t.Fatal("first bootstrap tracing not enabled")
	}

	cfgB := testConfig(t, mr.Addr())
	appendTracing(cfgB, "app-fail")
	if _, err := bootstrap.Bootstrap(bootstrap.Options{
		Name: "app-fail", Version: "0.0.0", ConfigPath: cfgB,
		Providers: []axon.Provider{func(*axon.Application) error {
			return errors.New("provider failed after tracing")
		}},
	}); err == nil || !strings.Contains(err.Error(), "provider failed after tracing") {
		t.Fatalf("failed Bootstrap error = %v", err)
	}
	if !tracing.Enabled() {
		t.Fatal("failed bootstrap disabled previous tracing provider")
	}
	bootstrap.RunProbes()
	if !oldProbeRan {
		t.Fatal("failed bootstrap did not restore previous active Application")
	}

	w := httptest.NewRecorder()
	appA.Router().Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/trace-old", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /trace-old = %d %q", w.Code, w.Body.String())
	}
	bootstrap.RunCloseHooks()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if sp, ok := col.find("GET /trace-old"); ok {
			if sp.service != "app-old" {
				t.Fatalf("span service = %q, want app-old", sp.service)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("restored tracing provider did not export span")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestConcurrentBootstrapSerialized(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	cfgPath := testConfig(t, mr.Addr())
	started := make(chan struct{})
	release := make(chan struct{})
	appACh := make(chan *axon.Application, 1)
	errACh := make(chan error, 1)
	go func() {
		app, err := bootstrap.Bootstrap(bootstrap.Options{
			Name: "serial-a", Version: "0.0.0", ConfigPath: cfgPath,
			Providers: []axon.Provider{func(*axon.Application) error {
				close(started)
				<-release
				return nil
			}},
		})
		appACh <- app
		errACh <- err
	}()
	<-started

	appBCh := make(chan *axon.Application, 1)
	errBCh := make(chan error, 1)
	go func() {
		app, err := bootstrap.Bootstrap(bootstrap.Options{
			Name: "serial-b", Version: "0.0.0", ConfigPath: cfgPath,
		})
		appBCh <- app
		errBCh <- err
	}()
	select {
	case <-errBCh:
		t.Fatal("second Bootstrap overlapped the first (boot serialization missing)")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	appA := <-appACh
	errA := <-errACh
	appB := <-appBCh
	errB := <-errBCh
	if errA != nil || errB != nil {
		t.Fatalf("Bootstrap errors: A=%v B=%v", errA, errB)
	}
	t.Cleanup(func() {
		appA.Close()
		appB.Close()
		bootstrap.RunCloseHooks()
	})
	bProbeRan := false
	appB.RegisterProbe("serial-b-probe", func() error {
		bProbeRan = true
		return nil
	})
	bootstrap.RunProbes()
	if !bProbeRan {
		t.Fatal("active Application should be the last serialized bootstrap")
	}
}
