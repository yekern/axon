package axon_test

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const (
	t108MaxProductionFileLines = 700
	t108MaxFunctionLines       = 240
)

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above working directory")
		}
		dir = parent
	}
}

func runGo(t *testing.T, root string, args ...string) string {
	t.Helper()
	cmd := exec.Command("go", args...)
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

func packagePaths(t *testing.T, root string) []string {
	t.Helper()
	out := runGo(t, root, "list", "./...")
	var paths []string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if path := strings.TrimSpace(line); path != "" {
			paths = append(paths, path)
		}
	}
	return paths
}

func TestInternalPackagesDoNotImportParentFacade(t *testing.T) {
	root := repoRoot(t)
	var internal []string
	for _, path := range packagePaths(t, root) {
		if strings.Contains(path, "/internal/") {
			internal = append(internal, path)
		}
	}
	if len(internal) == 0 {
		t.Fatal("no internal packages discovered; package boundary gate is ineffective")
	}
	args := append([]string{"list", "-f", "{{.ImportPath}}|{{join .Deps \" \"}}"}, internal...)
	out := runGo(t, root, args...)
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		parts := strings.SplitN(line, "|", 2)
		if len(parts) != 2 {
			continue
		}
		pkg, deps := parts[0], strings.Fields(parts[1])
		idx := strings.Index(pkg, "/internal/")
		if idx < 0 {
			continue
		}
		parent := pkg[:idx]
		for _, dep := range deps {
			if dep == parent {
				t.Fatalf("internal package %s must not import parent public facade %s", pkg, parent)
			}
		}
	}
}

func TestCoreAbilityPackagesDoNotImportBootstrap(t *testing.T) {
	root := repoRoot(t)
	core := []string{
		"./config", "./logger", "./database", "./cache", "./queue", "./filesystem",
		"./router", "./middleware", "./event", "./auth", "./crypt", "./session",
		"./sms", "./mail", "./i18n", "./captcha", "./cron", "./websocket",
		"./notification", "./validate", "./view", "./vite", "./httpclient",
		"./lock", "./lease", "./tracing", "./util", "./support", "./factory", "./seed", "./minimal",
	}
	args := append([]string{"list", "-f", "{{.ImportPath}}|{{join .Deps \" \"}}", "."}, core...)
	out := runGo(t, root, args...)
	const bootstrapPrefix = "github.com/yekern/axon/bootstrap"
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		parts := strings.SplitN(line, "|", 2)
		if len(parts) != 2 {
			continue
		}
		pkg := parts[0]
		for _, dep := range strings.Fields(parts[1]) {
			if dep == bootstrapPrefix || strings.HasPrefix(dep, bootstrapPrefix+"/") {
				t.Fatalf("core package %s must not depend on %s", pkg, dep)
			}
		}
	}
}

func TestAxonCoreDriverDependenciesExcludeCloudSDKs(t *testing.T) {
	root := repoRoot(t)
	out := runGo(t, root, "list", "-tags", "axon_core", "-deps", "./filesystem", "./sms", "./mail", "./queue")
	optional := regexp.MustCompile(`aliyun|tencent|huawei|minio|qiniu|rocketmq|nsqio|amqp091`)
	for _, dep := range strings.Split(strings.TrimSpace(out), "\n") {
		if optional.MatchString(dep) {
			t.Fatalf("axon_core dependency graph unexpectedly contains optional SDK: %s", dep)
		}
	}
}

func TestPackageBoundaryProductionSizeGates(t *testing.T) {
	root := repoRoot(t)
	skipDirs := map[string]bool{".git": true, "vendor": true, "node_modules": true}
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if path != root && skipDirs[entry.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		lines, err := fileLineCount(path)
		if err != nil {
			return err
		}
		if lines > t108MaxProductionFileLines {
			t.Errorf("%s has %d production lines, gate is %d; split it or ratchet the baseline explicitly", rel, lines, t108MaxProductionFileLines)
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(file, func(node ast.Node) bool {
			fn, ok := node.(*ast.FuncDecl)
			if !ok {
				return true
			}
			start := fset.Position(fn.Pos()).Line
			end := fset.Position(fn.End()).Line
			if size := end - start + 1; size > t108MaxFunctionLines {
				t.Errorf("%s:%d %s has %d lines, gate is %d; split it or ratchet the baseline explicitly", rel, start, fn.Name.Name, size, t108MaxFunctionLines)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func fileLineCount(path string) (int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	if len(data) == 0 {
		return 0, nil
	}
	count := bytes.Count(data, []byte{'\n'})
	if data[len(data)-1] != '\n' {
		count++
	}
	return count, nil
}
