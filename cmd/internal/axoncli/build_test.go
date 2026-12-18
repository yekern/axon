package axoncli

import (
	"debug/buildinfo"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func writeTinyProject(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	gomod := "module example.com/tiny\n\ngo 1.27.3\n"
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(gomod), 0o644); err != nil {
		t.Fatal(err)
	}
	mainSrc := `package main

import (
	"fmt"
	"runtime"
)

var version = "0.1.0"

func main() {
	fmt.Println(version, runtime.GOOS, runtime.GOARCH)
}
`
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(mainSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func executeCLI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	root, err := NewRootCommand()
	if err != nil {
		t.Fatalf("NewRootCommand: %v", err)
	}
	var out strings.Builder
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(args)
	err = root.Execute()
	return out.String(), err
}

func buildSettings(t *testing.T, path string) map[string]string {
	t.Helper()
	bi, err := buildinfo.ReadFile(path)
	if err != nil {
		t.Fatalf("read build info %s: %v", path, err)
	}
	settings := make(map[string]string, len(bi.Settings))
	for _, s := range bi.Settings {
		settings[s.Key] = s.Value
	}
	return settings
}

func TestBuildCommandCurrentPlatform(t *testing.T) {
	dir := writeTinyProject(t)
	t.Chdir(dir)
	t.Setenv("CGO_ENABLED", "")
	t.Setenv("GOOS", "")
	t.Setenv("GOARCH", "")

	out, err := executeCLI(t, "build", "--version", "1.2.3")
	if err != nil {
		t.Fatalf("axon build: %v\n%s", err, out)
	}
	exe := filepath.Join(dir, "dist", "tiny")
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	if !strings.Contains(out, "built dist/tiny") {
		t.Fatalf("build output missing path: %q", out)
	}
	runOut, err := exec.Command(exe).CombinedOutput()
	if err != nil {
		t.Fatalf("run built binary: %v\n%s", err, runOut)
	}
	want := "1.2.3 " + runtime.GOOS + " " + runtime.GOARCH
	if strings.TrimSpace(string(runOut)) != want {
		t.Fatalf("built binary output = %q, want %q", strings.TrimSpace(string(runOut)), want)
	}
	settings := buildSettings(t, exe)
	if settings["GOOS"] != runtime.GOOS || settings["GOARCH"] != runtime.GOARCH {
		t.Fatalf("build settings = %+v, want host target", settings)
	}
	if settings["CGO_ENABLED"] != "0" {
		t.Fatalf("CGO_ENABLED = %q, want 0 by default", settings["CGO_ENABLED"])
	}
}

func TestBuildCommandCrossTargets(t *testing.T) {
	dir := writeTinyProject(t)
	t.Chdir(dir)
	t.Setenv("CGO_ENABLED", "")

	out, err := executeCLI(t, "build", "--targets", "linux/amd64,windows/amd64", "--output", "out", "--version", "2.0.0")
	if err != nil {
		t.Fatalf("axon build --targets: %v\n%s", err, out)
	}
	linuxBin := filepath.Join(dir, "out", "tiny-linux-amd64")
	windowsBin := filepath.Join(dir, "out", "tiny-windows-amd64.exe")
	for _, path := range []string{linuxBin, windowsBin} {
		if fi, err := os.Stat(path); err != nil || fi.IsDir() {
			t.Fatalf("cross build missing %s: %v", path, err)
		}
	}
	linuxHead, err := os.ReadFile(linuxBin)
	if err != nil {
		t.Fatal(err)
	}
	if len(linuxHead) < 4 || string(linuxHead[:4]) != "\x7fELF" {
		t.Fatalf("linux binary does not have ELF header")
	}
	windowsHead, err := os.ReadFile(windowsBin)
	if err != nil {
		t.Fatal(err)
	}
	if len(windowsHead) < 2 || string(windowsHead[:2]) != "MZ" {
		t.Fatalf("windows binary does not have PE/MZ header")
	}
	settings := buildSettings(t, linuxBin)
	if settings["GOOS"] != "linux" || settings["GOARCH"] != "amd64" || settings["CGO_ENABLED"] != "0" {
		t.Fatalf("linux build settings = %+v", settings)
	}
	if !strings.Contains(out, "built out/tiny-linux-amd64") || !strings.Contains(out, "built out/tiny-windows-amd64.exe") {
		t.Fatalf("build output missing paths:\n%s", out)
	}
}

func TestBuildCommandCGOFlag(t *testing.T) {
	dir := writeTinyProject(t)
	t.Chdir(dir)
	t.Setenv("CGO_ENABLED", "")

	out, err := executeCLI(t, "build", "--cgo", "--output", "cgo-dist")
	if err != nil {
		t.Fatalf("axon build --cgo: %v\n%s", err, out)
	}
	exe := filepath.Join(dir, "cgo-dist", "tiny")
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	settings := buildSettings(t, exe)
	if settings["CGO_ENABLED"] != "1" {
		t.Fatalf("CGO_ENABLED = %q, want 1 with --cgo", settings["CGO_ENABLED"])
	}
}

func TestBuildCommandVersionRequiresInjectableVar(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/legacy\n\ngo 1.27.3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldMain := `package main

import "fmt"

type options struct{ Version string }

func main() {
	opts := options{Version: "0.1.0"}
	fmt.Println(opts.Version)
}
`
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(oldMain), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	t.Setenv("CGO_ENABLED", "")

	_, err := executeCLI(t, "build", "--version", "1.2.3")
	if err == nil || !strings.Contains(err.Error(), "var version") {
		t.Fatalf("old template --version err = %v, want actionable var version error", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "dist")); !os.IsNotExist(statErr) {
		t.Fatalf("failed --version preflight should not create dist dir (stat err=%v)", statErr)
	}

	// Without --version the legacy project still builds normally.
	if out, err := executeCLI(t, "build"); err != nil {
		t.Fatalf("legacy build without --version: %v\n%s", err, out)
	}
}

func TestBuildCommandVersionRequiresUsage(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/unused\n\ngo 1.27.3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mainSrc := `package main

var version = "0.1.0"

func main() {
	println("hello")
}
`
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(mainSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	t.Setenv("CGO_ENABLED", "")

	_, err := executeCLI(t, "build", "--version", "1.2.3")
	if err == nil || !strings.Contains(err.Error(), "never used") {
		t.Fatalf("unused version var err = %v, want never used error", err)
	}
}

func TestBuildCommandValidation(t *testing.T) {
	empty := t.TempDir()
	t.Chdir(empty)
	if _, err := executeCLI(t, "build"); err == nil || !strings.Contains(err.Error(), "go.mod not found") {
		t.Fatalf("build outside project err = %v, want go.mod not found", err)
	}

	dir := writeTinyProject(t)
	t.Chdir(dir)
	if _, err := executeCLI(t, "build", "--targets", "linux/amd64", "--os", "linux"); err == nil || !strings.Contains(err.Error(), "cannot be combined") {
		t.Fatalf("--targets with --os err = %v, want cannot be combined", err)
	}
	if _, err := executeCLI(t, "build", "--targets", "linux"); err == nil || !strings.Contains(err.Error(), "invalid target") {
		t.Fatalf("invalid target err = %v, want invalid target", err)
	}
}
