package scaffold

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
)

// TestGeneratedProjectBuilds compiles and runs the generated skeleton through
// the real Go toolchain and process lifecycle: tidy/build/test, migrate, seed,
// serve health/API/OpenAPI smoke, then graceful SIGTERM exit 0. Development
// checkouts must automatically wire the local module replace; release builds
// resolve the pinned framework version from the proxy.
func TestGeneratedProjectBuilds(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping generated project build in -short mode")
	}
	dir := filepath.Join(t.TempDir(), "demo")
	if err := Generate(dir, "example.com/demo", ""); err != nil {
		t.Fatalf("Generate: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "replace github.com/yekern/axon =>") {
		t.Skip("test binary was built from a published release; generated project resolves via module proxy")
	}
	for _, gen := range []struct{ kind, name string }{
		{"factory", "User"},
		{"seeder", "User"},
		{"policy", "UserProfile"},
		{"model", "billing/Invoice"},
		{"repository", "billing/Invoice"},
		{"handler", "billing/Invoice"},
		{"test", "billing/Invoice"},
		{"service", "billing/Invoice"},
		{"request", "billing/CreateInvoice"},
		{"provider", "Invoice"},
		{"provider", "billing/Invoice"},
		{"command", "billing/Sync"},
		{"middleware", "Auth"},
		{"middleware", "billing/Auth"},
		{"event", "billing/OrderPaid"},
		{"listener", "billing/OrderPaid"},
		{"job", "billing/SendMail"},
		{"notification", "billing/InvoicePaid"},
		{"policy", "billing/Post"},
		{"task", "billing/Cleanup"},
		{"factory", "billing/Invoice"},
		{"seeder", "billing/Invoice"},
	} {
		if err := Make(dir, gen.kind, gen.name, ""); err != nil {
			t.Fatalf("Make %s %s: %v", gen.kind, gen.name, err)
		}
	}
	// Verify policies/factories/seeders land in Application-scoped registries
	// (starter + make-generated) and do not touch the global default registries.
	const scopedRegistrationTest = `package app

import (
	"testing"

	"github.com/yekern/axon"
	"github.com/yekern/axon/auth"
	"github.com/yekern/axon/factory"
	"github.com/yekern/axon/seed"
	"github.com/yekern/axon/support"

	appproviders "example.com/demo/app/providers"

	_ "example.com/demo/database/factories/billing"
	_ "example.com/demo/database/seeders/billing"
	"example.com/demo/examples"
	_ "example.com/demo/internal/events/billing"
	appjobs "example.com/demo/internal/jobs"
	_ "example.com/demo/internal/jobs/billing"
	_ "example.com/demo/internal/listeners/billing"
	_ "example.com/demo/internal/policies/billing"
	_ "example.com/demo/internal/tasks/billing"
)

type UserProfile struct{}

type allowProfilePolicy struct{}

func (allowProfilePolicy) Authorize(*support.Identity, string, any) bool { return true }

func TestScopedRegistrations(t *testing.T) {
	a := axon.NewApplication("scope-check", "0.0.0")
	if err := (appproviders.AppServiceProvider{}).Register(a); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"posts", "user", "invoice"} {
		if !containsName(a.Factories().Names(), name) {
			t.Fatalf("scoped factories = %v, missing %q", a.Factories().Names(), name)
		}
		if containsName(factory.DefaultRegistry().Names(), name) {
			t.Fatalf("global factory registry unexpectedly contains %q", name)
		}
		if !containsName(a.Seeders().Names(), name) {
			t.Fatalf("scoped seeders = %v, missing %q", a.Seeders().Names(), name)
		}
		if containsName(seed.DefaultRegistry().Names(), name) {
			t.Fatalf("global seeder registry unexpectedly contains %q", name)
		}
	}
	for _, name := range []string{"userprofile", "post"} {
		if !containsName(a.PolicyRegistry().Names(), name) {
			t.Fatalf("scoped policies = %v, missing %q", a.PolicyRegistry().Names(), name)
		}
		if containsName(auth.DefaultPolicyRegistry().Names(), name) {
			t.Fatalf("global policy registry unexpectedly contains %q", name)
		}
	}
	if !containsName(appjobs.Topics(), "send_mail") {
		t.Fatalf("jobs registry = %v, missing send_mail", appjobs.Topics())
	}
	a.RegisterPolicy("userprofile", allowProfilePolicy{})
	if !examples.CanUpdate(a, &support.Identity{UserID: "u1"}, &UserProfile{}) {
		t.Fatal("examples.CanUpdate did not use the Application-scoped policy registry")
	}
}

func containsName(names []string, want string) bool {
	for _, name := range names {
		if name == want {
			return true
		}
	}
	return false
}
`
	if err := os.WriteFile(filepath.Join(dir, "app", "scoped_registration_test.go"), []byte(scopedRegistrationTest), 0o644); err != nil {
		t.Fatalf("write scoped registration test: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 240*time.Second)
	defer cancel()
	cleanBaseEnv := stripEnv(os.Environ(),
		"APP_ENV", "AXON_APP_ENV",
		"REDIS_ADDR", "AXON_REDIS_ADDR",
		"SERVER_HOST", "AXON_SERVER_HOST",
		"SERVER_PORT", "AXON_SERVER_PORT",
		"APP_KEY", "AXON_APP_KEY",
		"JWT_SECRET", "AXON_JWT_GUARDS_DEFAULT_SECRET",
	)
	run := func(name string, env []string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Dir = dir
		cmd.Env = append(append([]string(nil), cleanBaseEnv...), "GOWORK=off", "GOFLAGS=")
		cmd.Env = append(cmd.Env, env...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %s failed: %v\n%s", name, strings.Join(args, " "), err, out)
		}
		return string(out)
	}
	for _, args := range [][]string{
		{"mod", "tidy"},
		{"build", "./..."},
		{"test", "./..."},
	} {
		run("go", nil, args...)
	}
	if _, err := os.Stat(filepath.Join(dir, "go.sum")); err != nil {
		t.Fatalf("generated project has no go.sum after tidy: %v", err)
	}
	// Default cgo-free cross builds must exclude the optional SQLite driver.
	crossEnv := withEnv(os.Environ(),
		"GOWORK", "off",
		"GOFLAGS", "",
		"CGO_ENABLED", "0",
		"GOOS", "linux",
		"GOARCH", "amd64",
	)
	depsCmd := exec.CommandContext(ctx, "go", "list", "-deps", ".")
	depsCmd.Dir = dir
	depsCmd.Env = crossEnv
	depsOut, err := depsCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps cross target failed: %v\n%s", err, depsOut)
	}
	if strings.Contains(string(depsOut), "mattn/go-sqlite3") || strings.Contains(string(depsOut), "gorm.io/driver/sqlite") {
		t.Fatalf("CGO_ENABLED=0 still depends on sqlite:\n%s", depsOut)
	}
	crossBin := filepath.Join(t.TempDir(), "demo-linux-amd64")
	crossCmd := exec.CommandContext(ctx, "go", "build", "-o", crossBin, ".")
	crossCmd.Dir = dir
	crossCmd.Env = crossEnv
	if out, err := crossCmd.CombinedOutput(); err != nil {
		t.Fatalf("CGO_ENABLED=0 linux/amd64 build failed: %v\n%s", err, out)
	}
	crossHead, err := os.ReadFile(crossBin)
	if err != nil {
		t.Fatal(err)
	}
	if len(crossHead) < 4 || string(crossHead[:4]) != "\x7fELF" {
		t.Fatalf("cross-compiled linux binary does not have ELF header")
	}
	// The template's main.version hook must survive into bootstrap.Options and
	// the `version` command via linker injection.
	versionBin := filepath.Join(t.TempDir(), "verify-version")
	run("go", nil, "build", "-ldflags", "-X main.version=9.9.9", "-o", versionBin, ".")
	if got := strings.TrimSpace(run(versionBin, nil, "version")); got != "demo version 9.9.9" {
		t.Fatalf("injected version output = %q, want %q", got, "demo version 9.9.9")
	}

	// migrate/seed/serve smoke uses a local Redis-compatible server when no
	// external Redis is supplied, so the verification gate works offline.
	redisAddr := strings.TrimSpace(os.Getenv("AXON_TEST_REDIS_ADDR"))
	var mr *miniredis.Miniredis
	if redisAddr == "" {
		mr, err = miniredis.Run()
		if err != nil {
			t.Fatalf("start miniredis: %v", err)
		}
		t.Cleanup(mr.Close)
		redisAddr = mr.Addr()
	}
	appBin := filepath.Join(t.TempDir(), "verify-app")
	run("go", nil, "build", "-o", appBin, ".")
	baseEnv := []string{
		"APP_ENV=local",
		"REDIS_ADDR=" + redisAddr,
		"SERVER_HOST=127.0.0.1",
	}
	run(appBin, baseEnv, "migrate")
	run(appBin, baseEnv, "seed")

	port := freePort(t)
	logFile, err := os.CreateTemp(t.TempDir(), "serve-*.log")
	if err != nil {
		t.Fatal(err)
	}
	serve := exec.Command(appBin, "serve")
	serve.Dir = dir
	serve.Env = append(append(append([]string(nil), cleanBaseEnv...), baseEnv...), "SERVER_PORT="+strconv.Itoa(port))
	serve.Stdout = logFile
	serve.Stderr = logFile
	if err := serve.Start(); err != nil {
		t.Fatalf("start serve: %v", err)
	}
	var waitErr error
	exited := make(chan struct{})
	go func() {
		waitErr = serve.Wait()
		close(exited)
	}()
	cleanupProcess := func() {
		select {
		case <-exited:
			return
		default:
			_ = serve.Process.Kill()
			<-exited
		}
	}
	defer cleanupProcess()

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	waitHTTP(t, exited, baseURL+"/healthz", "", logFile.Name())
	waitHTTP(t, exited, baseURL+"/api/ping?name=verify", "verify", logFile.Name())
	waitHTTP(t, exited, baseURL+"/openapi.json", `"openapi"`, logFile.Name())
	// The generated /api/me route sits in a group-level Auth() subgroup.
	resp, err := http.Get(baseURL + "/api/me")
	if err != nil {
		t.Fatalf("GET /api/me: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET /api/me status = %d, want 401", resp.StatusCode)
	}

	if err := serve.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("SIGTERM serve: %v", err)
	}
	select {
	case <-exited:
		if waitErr != nil {
			_ = logFile.Close()
			logs, _ := os.ReadFile(logFile.Name())
			t.Fatalf("serve after SIGTERM exited with error: %v\n%s", waitErr, logs)
		}
	case <-time.After(10 * time.Second):
		_ = serve.Process.Kill()
		<-exited
		_ = logFile.Close()
		logs, _ := os.ReadFile(logFile.Name())
		t.Fatalf("serve did not exit within 10s after SIGTERM\n%s", logs)
	}
	_ = logFile.Close()
}

func stripEnv(env []string, keys ...string) []string {
	drop := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		drop[key] = struct{}{}
	}
	out := make([]string, 0, len(env))
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		if _, ok := drop[key]; ok {
			continue
		}
		out = append(out, entry)
	}
	return out
}

func withEnv(env []string, kv ...string) []string {
	out := append([]string(nil), env...)
	for i := 0; i+1 < len(kv); i += 2 {
		key, val := kv[i], kv[i+1]
		prefix := key + "="
		replaced := false
		for j, entry := range out {
			if strings.HasPrefix(entry, prefix) {
				out[j] = prefix + val
				replaced = true
				break
			}
		}
		if !replaced {
			out = append(out, prefix+val)
		}
	}
	return out
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func waitHTTP(t *testing.T, exited <-chan struct{}, url, wantBody, logPath string) {
	t.Helper()
	client := &http.Client{Timeout: 500 * time.Millisecond}
	deadline := time.Now().Add(15 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		select {
		case <-exited:
			logs, _ := os.ReadFile(logPath)
			t.Fatalf("serve exited before %s became ready\n%s", url, logs)
		default:
		}
		resp, err := client.Get(url)
		if err == nil {
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			_ = resp.Body.Close()
			got := string(raw)
			if resp.StatusCode == http.StatusOK && (wantBody == "" || strings.Contains(got, wantBody)) {
				return
			}
			lastErr = fmt.Errorf("status=%d body=%q", resp.StatusCode, got)
		} else {
			lastErr = err
		}
		time.Sleep(50 * time.Millisecond)
	}
	logs, _ := os.ReadFile(logPath)
	t.Fatalf("%s not ready within 15s: %v\n%s", url, lastErr, logs)
}
