package axoncli

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spf13/cobra"

	"github.com/yekern/axon/scaffold"
)

type buildTarget struct {
	goos   string
	goarch string
}

func newBuildCmd() *cobra.Command {
	var (
		osName  string
		arch    string
		targets string
		outDir  string
		tags    string
		ldflags string
		version string
		cgo     bool
	)
	cmd := &cobra.Command{
		Use:   "build",
		Short: "build the current project binary (cross-compile with --os/--arch or --targets)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireBuildProject("."); err != nil {
				return err
			}
			appName, err := buildAppName(".")
			if err != nil {
				return err
			}
			targetList, err := resolveBuildTargets(osName, arch, targets, cmd.Flags().Changed("os"), cmd.Flags().Changed("arch"))
			if err != nil {
				return err
			}
			if version != "" && strings.ContainsAny(version, " \t\r\n\"'") {
				return fmt.Errorf("axon build: --version must not contain whitespace or quotes")
			}
			if version != "" {
				if err := validateMainVersionVar("."); err != nil {
					return err
				}
			}
			if strings.TrimSpace(outDir) == "" {
				outDir = "dist"
			}
			if err := os.MkdirAll(outDir, 0o755); err != nil {
				return fmt.Errorf("axon build: create output directory %q: %w", outDir, err)
			}
			cgoValue := strings.TrimSpace(os.Getenv("CGO_ENABLED"))
			if cgo {
				cgoValue = "1"
			} else if cgoValue == "" {
				// SQLite is optional (compiled only when cgo is enabled);
				// default builds stay pure Go for easy cross-compilation.
				cgoValue = "0"
			}
			linkerFlags := strings.TrimSpace(ldflags)
			if version != "" {
				inject := "-X main.version=" + version
				if linkerFlags == "" {
					linkerFlags = inject
				} else {
					linkerFlags += " " + inject
				}
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			for _, target := range targetList {
				output := buildOutputPath(outDir, appName, target, len(targetList) > 1)
				buildArgs := []string{"build"}
				if strings.TrimSpace(tags) != "" {
					buildArgs = append(buildArgs, "-tags", strings.TrimSpace(tags))
				}
				if linkerFlags != "" {
					buildArgs = append(buildArgs, "-ldflags", linkerFlags)
				}
				buildArgs = append(buildArgs, "-o", output, ".")
				goCmd := exec.CommandContext(ctx, "go", buildArgs...)
				goCmd.Dir = "."
				goCmd.Env = buildEnvironment(target, cgoValue)
				out, err := goCmd.CombinedOutput()
				if err != nil {
					return fmt.Errorf("axon build: go build %s/%s: %w\n%s", target.goos, target.goarch, err, strings.TrimSpace(string(out)))
				}
				fmt.Fprintf(cmd.OutOrStdout(), "built %s\n", filepath.ToSlash(output))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&osName, "os", "", "target GOOS (default current platform or GOOS env)")
	cmd.Flags().StringVar(&arch, "arch", "", "target GOARCH (default current platform or GOARCH env)")
	cmd.Flags().StringVar(&targets, "targets", "", "comma-separated os/arch targets (e.g. linux/amd64,darwin/arm64)")
	cmd.Flags().StringVar(&outDir, "output", "dist", "output directory")
	cmd.Flags().StringVar(&tags, "tags", "", "extra Go build tags (e.g. axon_core)")
	cmd.Flags().StringVar(&ldflags, "ldflags", "", "extra Go linker flags")
	cmd.Flags().StringVar(&version, "version", "", "inject main.version via -ldflags -X")
	cmd.Flags().BoolVar(&cgo, "cgo", false, "enable cgo (CGO_ENABLED=1); required for SQLite and cross C toolchains")
	return cmd
}

// validateMainVersionVar makes --version fail fast instead of silently doing
// nothing: -ldflags -X only takes effect when package main declares a string
// variable named version and actually uses it. Projects generated before
// v0.2.9 passed a literal in bootstrap.Options/minimal.Options and ignore -X.
func validateMainVersionVar(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("axon build: --version: read project directory: %w", err)
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, parseErr := parser.ParseFile(fset, filepath.Join(dir, name), nil, 0)
		if parseErr != nil {
			return fmt.Errorf("axon build: --version: parse %s: %w", name, parseErr)
		}
		if file.Name.Name == "main" {
			files = append(files, file)
		}
	}
	if len(files) == 0 {
		return fmt.Errorf("axon build: --version requires a main package with `var version` in %s", dir)
	}
	declared := false
	for _, file := range files {
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.VAR {
				continue
			}
			for _, spec := range gen.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for i, ident := range vs.Names {
					if ident.Name != "version" {
						continue
					}
					declared = true
					if vs.Type != nil {
						if id, ok := vs.Type.(*ast.Ident); !ok || id.Name != "string" {
							return fmt.Errorf("axon build: --version requires `var version` to be a string in package main")
						}
					}
					if len(vs.Values) > 0 {
						val := vs.Values[0]
						if i < len(vs.Values) {
							val = vs.Values[i]
						}
						if lit, ok := val.(*ast.BasicLit); !ok || lit.Kind != token.STRING {
							return fmt.Errorf("axon build: --version requires `var version` to be initialized with a string literal (or declared as `var version string`) so -X can override it")
						}
					}
				}
			}
		}
	}
	if !declared {
		return fmt.Errorf("axon build: --version requires an injectable `var version` in package main, but none was found; add `var version = \"0.1.0\"` and pass it as Options.Version (`Version: version`) to bootstrap/minimal (projects generated before v0.2.9 used a literal version and ignore -X main.version)")
	}
	ignored := map[token.Pos]bool{}
	for _, file := range files {
		ast.Inspect(file, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.ValueSpec:
				for _, ident := range node.Names {
					if ident.Name == "version" {
						ignored[ident.Pos()] = true
					}
				}
			case *ast.Field:
				for _, ident := range node.Names {
					if ident.Name == "version" {
						ignored[ident.Pos()] = true
					}
				}
			case *ast.ImportSpec:
				if node.Name != nil && node.Name.Name == "version" {
					ignored[node.Name.Pos()] = true
				}
			case *ast.SelectorExpr:
				if node.Sel != nil && node.Sel.Name == "version" {
					ignored[node.Sel.Pos()] = true
				}
			}
			return true
		})
	}
	used := false
	for _, file := range files {
		ast.Inspect(file, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok && id.Name == "version" && !ignored[id.Pos()] {
				used = true
			}
			return true
		})
	}
	if !used {
		return fmt.Errorf("axon build: --version: `var version` is declared but never used in package main; pass it as Options.Version (`Version: version`) to bootstrap/minimal")
	}
	return nil
}

func requireBuildProject(dir string) error {
	for _, name := range []string{"go.mod", "main.go"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			if os.IsNotExist(err) {
				return fmt.Errorf("axon build: %s not found in current directory (run from your project root)", name)
			}
			return fmt.Errorf("axon build: stat %s: %w", name, err)
		}
	}
	return nil
}

func buildAppName(dir string) (string, error) {
	if meta, err := scaffold.ReadMetadata(dir); err == nil {
		if name := sanitizeBuildName(meta.AppName); name != "" {
			return name, nil
		}
	}
	b, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		return "", fmt.Errorf("axon build: read go.mod: %w", err)
	}
	module := ""
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "module ") {
			module = strings.TrimSpace(strings.TrimPrefix(line, "module "))
			break
		}
	}
	if module == "" {
		return "", fmt.Errorf("axon build: go.mod missing module directive")
	}
	name := sanitizeBuildName(scaffold.DirName(module))
	if name == "" {
		return "", fmt.Errorf("axon build: cannot determine app name from go.mod module %q", module)
	}
	return name, nil
}

func sanitizeBuildName(name string) string {
	name = strings.TrimSpace(name)
	name = strings.ReplaceAll(name, "\\", "/")
	name = filepath.Base(name)
	if name == "" || name == "." || name == ".." || name == string(filepath.Separator) {
		return ""
	}
	return name
}

func resolveBuildTargets(osFlag, archFlag, targetsFlag string, osChanged, archChanged bool) ([]buildTarget, error) {
	if strings.TrimSpace(targetsFlag) != "" {
		if osChanged || archChanged {
			return nil, fmt.Errorf("axon build: --targets cannot be combined with --os/--arch")
		}
		var out []buildTarget
		seen := map[string]bool{}
		for _, raw := range strings.Split(targetsFlag, ",") {
			part := strings.TrimSpace(raw)
			if part == "" {
				continue
			}
			parts := strings.Split(part, "/")
			if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
				return nil, fmt.Errorf("axon build: invalid target %q (want os/arch)", part)
			}
			target := buildTarget{goos: strings.TrimSpace(parts[0]), goarch: strings.TrimSpace(parts[1])}
			key := target.goos + "/" + target.goarch
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, target)
		}
		if len(out) == 0 {
			return nil, fmt.Errorf("axon build: no build targets specified")
		}
		return out, nil
	}
	goos := strings.TrimSpace(osFlag)
	if goos == "" {
		goos = strings.TrimSpace(os.Getenv("GOOS"))
	}
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := strings.TrimSpace(archFlag)
	if goarch == "" {
		goarch = strings.TrimSpace(os.Getenv("GOARCH"))
	}
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	return []buildTarget{{goos: goos, goarch: goarch}}, nil
}

func buildOutputPath(outDir, appName string, target buildTarget, forceSuffix bool) string {
	name := appName
	if forceSuffix || target.goos != runtime.GOOS || target.goarch != runtime.GOARCH {
		name = fmt.Sprintf("%s-%s-%s", appName, target.goos, target.goarch)
	}
	if target.goos == "windows" {
		name += ".exe"
	}
	return filepath.Join(outDir, name)
}

func buildEnvironment(target buildTarget, cgoValue string) []string {
	env := setEnvValue(os.Environ(), "GOOS", target.goos)
	env = setEnvValue(env, "GOARCH", target.goarch)
	if cgoValue != "" {
		env = setEnvValue(env, "CGO_ENABLED", cgoValue)
	}
	return env
}

func setEnvValue(env []string, key, value string) []string {
	prefix := key + "="
	for i, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			env[i] = prefix + value
			return env
		}
	}
	return append(env, prefix+value)
}
