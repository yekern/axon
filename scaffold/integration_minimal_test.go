package scaffold

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestGeneratedMinimalProjectBuilds(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping generated minimal project build in -short mode")
	}
	dir := filepath.Join(t.TempDir(), "mini")
	if err := GenerateMinimal(dir, "example.com/mini", ""); err != nil {
		t.Fatalf("GenerateMinimal: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "replace github.com/yekern/axon =>") {
		t.Skip("test binary was built from a published release; generated project resolves via module proxy")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	run := func(name string, env []string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=")
		cmd.Env = append(cmd.Env, env...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %s failed: %v\n%s", name, strings.Join(args, " "), err, out)
		}
		return string(out)
	}
	for _, args := range [][]string{{"mod", "tidy"}, {"build", "./..."}, {"test", "./..."}} {
		run("go", nil, args...)
	}
	bin := filepath.Join(t.TempDir(), "mini-app")
	run("go", nil, "build", "-o", bin, ".")
	port := freePort(t)
	logFile, err := os.CreateTemp(t.TempDir(), "mini-*.log")
	if err != nil {
		t.Fatal(err)
	}
	defer logFile.Close()
	svc := exec.Command(bin)
	svc.Dir = dir
	svc.Env = append(stripEnv(os.Environ(),
		"APP_ENV", "AXON_APP_ENV",
		"SERVER_HOST", "AXON_SERVER_HOST",
		"SERVER_PORT", "AXON_SERVER_PORT",
		"LOG_LEVEL", "AXON_LOG_LEVEL",
		"LOG_FORMAT", "AXON_LOG_FORMAT",
		"LOG_OUTPUT", "AXON_LOG_OUTPUT",
	), "SERVER_HOST=127.0.0.1", "SERVER_PORT="+strconv.Itoa(port))
	svc.Stdout = logFile
	svc.Stderr = logFile
	if err := svc.Start(); err != nil {
		t.Fatalf("start minimal app: %v", err)
	}
	exited := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = svc.Wait()
		close(exited)
	}()
	cleanup := func() {
		select {
		case <-exited:
			return
		default:
			_ = svc.Process.Kill()
			<-exited
		}
	}
	defer cleanup()
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	waitHTTP(t, exited, base+"/healthz", "", logFile.Name())
	waitHTTP(t, exited, base+"/api/ping", "pong", logFile.Name())
	if err := svc.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("SIGTERM: %v", err)
	}
	select {
	case <-exited:
		if waitErr != nil {
			logs, _ := os.ReadFile(logFile.Name())
			t.Fatalf("minimal app exited with error: %v\n%s", waitErr, logs)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("minimal app did not stop after SIGTERM")
	}
}
