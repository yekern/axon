package bootstrap_test

import (
	"bufio"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	maxRootProdFileLines = 150
	maxInternalFileLines = 300
	maxFunctionLines     = 240
	maxTestFileLines     = 700
)

func TestInternalPackagesDoNotImportPublicBootstrap(t *testing.T) {
	entries, err := os.ReadDir("internal")
	if err != nil {
		t.Fatalf("read bootstrap/internal: %v", err)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		out, err := exec.Command("go", "list", "-deps", "./internal/"+name).CombinedOutput()
		if err != nil {
			t.Fatalf("go list deps internal/%s: %v\n%s", name, err, out)
		}
		for _, line := range strings.Split(string(out), "\n") {
			line = strings.TrimSpace(line)
			if line == "github.com/yekern/axon/bootstrap" {
				t.Fatalf("internal/%s reverse-imports public bootstrap:\n%s", name, out)
			}
			if name != "bootflow" && line == "github.com/yekern/axon/bootstrap/internal/bootflow" {
				t.Fatalf("internal/%s unexpectedly imports internal/bootflow:\n%s", name, out)
			}
		}
	}
}

func TestBootstrapFacadeDirectImportAllowlist(t *testing.T) {
	out, err := exec.Command("go", "list", "-f", `{{join .Imports "\n"}}`, ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go list imports: %v\n%s", err, out)
	}
	allowed := map[string]bool{
		"github.com/spf13/cobra":                             true,
		"github.com/yekern/axon":                             true,
		"github.com/yekern/axon/bootstrap/internal/bootflow": true,
		"github.com/yekern/axon/bootstrap/internal/cli":      true,
		"github.com/yekern/axon/bootstrap/internal/runtime":  true,
		"github.com/yekern/axon/bootstrap/options":           true,
		"github.com/yekern/axon/config":                      true,
	}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if !allowed[line] {
			t.Fatalf("bootstrap facade gained unexpected direct import %q; keep implementation in bootstrap/internal/*", line)
		}
	}
}

func TestBootstrapFileAndFunctionSizeGates(t *testing.T) {
	fset := token.NewFileSet()
	err := filepath.Walk(".", func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		lines := countLines(t, path)
		if strings.HasSuffix(path, "_test.go") {
			if lines > maxTestFileLines {
				t.Errorf("%s has %d lines, test file gate is %d", path, lines, maxTestFileLines)
			}
			return nil
		}
		rel := filepath.ToSlash(path)
		if rel == "bootstrap.go" || rel == "run.go" || rel == "lifecycle.go" || rel == "options.go" {
			if lines > maxRootProdFileLines {
				t.Errorf("%s has %d lines, root production file gate is %d", rel, lines, maxRootProdFileLines)
			}
		} else if strings.HasPrefix(rel, "internal/") || strings.HasPrefix(rel, "options/") {
			if lines > maxInternalFileLines {
				t.Errorf("%s has %d lines, internal production file gate is %d", rel, lines, maxInternalFileLines)
			}
		}
		parsed, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		for _, decl := range parsed.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			start := fset.Position(fn.Pos()).Line
			end := fset.Position(fn.End()).Line
			if end-start+1 > maxFunctionLines {
				t.Errorf("%s:%d function %s has %d lines, gate is %d", rel, start, fn.Name.Name, end-start+1, maxFunctionLines)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk bootstrap tree: %v", err)
	}
}

func countLines(t *testing.T, path string) int {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	lines := 0
	for scanner.Scan() {
		lines++
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan %s: %v", path, err)
	}
	return lines
}
