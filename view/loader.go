package view

import (
	"errors"
	"fmt"
	"html/template"
	"os"
	"path/filepath"
	"sort"
	"strings"
	textparse "text/template/parse"
)

type tplFile struct {
	rel     string
	content string
}

type probedFile struct {
	tplFile
	defined []string
}

// New loads every *.html and *.tmpl file under dir. Files defining "base" are
// shared layouts/partials; files defining "content" without "base" are
// isolated pages combined with the shared layouts, so multiple pages can each
// define "content" without overwriting each other. funcs augment/override the
// built-in t/url/csrf/method_field/asset functions.
func New(dir string, funcs template.FuncMap) (*Renderer, error) {
	resolved, err := resolveTemplateDir(dir)
	if err != nil {
		return nil, err
	}
	files, err := loadTemplateFiles(dir, resolved)
	if err != nil {
		return nil, err
	}
	merged, overrides, err := buildFuncMap(funcs)
	if err != nil {
		return nil, err
	}
	pageFiles, sharedFiles, sharedDef, err := probeTemplateFiles(files, merged)
	if err != nil {
		return nil, err
	}
	shared, err := parseSharedTemplates(sharedFiles, merged)
	if err != nil {
		return nil, err
	}
	r := &Renderer{
		tpl:       shared,
		funcs:     merged,
		entries:   make(map[string]entry),
		overrides: overrides,
	}
	if err := registerSharedAliases(r, shared, sharedFiles, sharedDef); err != nil {
		return nil, err
	}
	if err := registerPageAliases(r, shared, pageFiles); err != nil {
		return nil, err
	}
	return r, nil
}

func resolveTemplateDir(dir string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		return "", errors.New("view: template dir is required")
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("view: template dir %q: %w", dir, err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", fmt.Errorf("view: template dir %q: %w", dir, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("view: template dir %q is not a directory", dir)
	}
	return resolved, nil
}

func loadTemplateFiles(dir, resolved string) ([]tplFile, error) {
	var files []tplFile
	err := filepath.WalkDir(resolved, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		switch strings.ToLower(filepath.Ext(d.Name())) {
		case ".html", ".tmpl":
		default:
			return nil
		}
		rel, err := filepath.Rel(resolved, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files = append(files, tplFile{rel: filepath.ToSlash(rel), content: string(data)})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("view: walk %q: %w", dir, err)
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("view: no templates found in %q", dir)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].rel < files[j].rel })
	return files, nil
}

func buildFuncMap(funcs template.FuncMap) (template.FuncMap, map[string]bool, error) {
	builtins := builtinFuncs()
	merged := make(template.FuncMap, len(builtins)+len(funcs))
	for k, v := range builtins {
		merged[k] = v
	}
	overrides := make(map[string]bool)
	for k, v := range funcs {
		if v == nil {
			return nil, nil, fmt.Errorf("view: template func %q is nil", k)
		}
		merged[k] = v
		if _, isBuiltin := builtins[k]; isBuiltin {
			overrides[k] = true
		}
	}
	return merged, overrides, nil
}

func probeTemplateFiles(files []tplFile, funcs template.FuncMap) (pageFiles, sharedFiles []probedFile, sharedDef map[string]string, err error) {
	for _, f := range files {
		probe := template.New(f.rel).Funcs(funcs)
		if _, err := probe.Parse(f.content); err != nil {
			return nil, nil, nil, fmt.Errorf("view: parse %s: %w", f.rel, err)
		}
		hasBase := probe.Lookup("base") != nil
		hasContent := probe.Lookup("content") != nil
		var defined []string
		for _, t := range probe.Templates() {
			if t.Name() == f.rel {
				continue
			}
			defined = append(defined, t.Name())
		}
		sort.Strings(defined)
		pf := probedFile{tplFile: f, defined: defined}
		if hasContent && !hasBase {
			pageFiles = append(pageFiles, pf)
		} else {
			sharedFiles = append(sharedFiles, pf)
		}
	}
	// Detect duplicate named templates across shared files (pages are parsed
	// into their own clones and may intentionally override layout blocks).
	sharedDef = make(map[string]string)
	for _, pf := range sharedFiles {
		for _, name := range pf.defined {
			if prev, ok := sharedDef[name]; ok {
				return nil, nil, nil, fmt.Errorf("view: template %q defined in both %s and %s", name, prev, pf.rel)
			}
			sharedDef[name] = pf.rel
		}
	}
	return pageFiles, sharedFiles, sharedDef, nil
}

func parseSharedTemplates(sharedFiles []probedFile, funcs template.FuncMap) (*template.Template, error) {
	shared := template.New("__view_root__").Funcs(funcs)
	for _, pf := range sharedFiles {
		if _, err := shared.New(pf.rel).Parse(pf.content); err != nil {
			return nil, fmt.Errorf("view: parse %s: %w", pf.rel, err)
		}
	}
	return shared, nil
}

func addAlias(r *Renderer, alias string, e entry) error {
	if alias == "" {
		return nil
	}
	if _, exists := r.entries[alias]; exists {
		return fmt.Errorf("view: template alias %q collides", alias)
	}
	r.entries[alias] = e
	return nil
}

func registerSharedAliases(r *Renderer, shared *template.Template, sharedFiles []probedFile, sharedDef map[string]string) error {
	for _, pf := range sharedFiles {
		t := shared.Lookup(pf.rel)
		if t == nil || t.Tree == nil || textparse.IsEmptyTree(t.Tree.Root) {
			continue
		}
		e := entry{tpl: shared, name: pf.rel}
		if err := addAlias(r, pf.rel, e); err != nil {
			return err
		}
		if trimmed := strings.TrimSuffix(pf.rel, filepath.Ext(pf.rel)); trimmed != pf.rel {
			if err := addAlias(r, trimmed, e); err != nil {
				return err
			}
		}
	}
	defNames := make([]string, 0, len(sharedDef))
	for name := range sharedDef {
		defNames = append(defNames, name)
	}
	sort.Strings(defNames)
	for _, name := range defNames {
		t := shared.Lookup(name)
		if t == nil || t.Tree == nil || textparse.IsEmptyTree(t.Tree.Root) {
			continue
		}
		if err := addAlias(r, name, entry{tpl: shared, name: name}); err != nil {
			return err
		}
	}
	return nil
}

func registerPageAliases(r *Renderer, shared *template.Template, pageFiles []probedFile) error {
	for _, pf := range pageFiles {
		set, err := shared.Clone()
		if err != nil {
			return fmt.Errorf("view: clone templates for %s: %w", pf.rel, err)
		}
		if _, err := set.New(pf.rel).Parse(pf.content); err != nil {
			return fmt.Errorf("view: parse %s: %w", pf.rel, err)
		}
		target := "content"
		if set.Lookup("base") != nil {
			target = "base"
		}
		e := entry{tpl: set, name: target}
		if err := addAlias(r, pf.rel, e); err != nil {
			return err
		}
		if trimmed := strings.TrimSuffix(pf.rel, filepath.Ext(pf.rel)); trimmed != pf.rel {
			if err := addAlias(r, trimmed, e); err != nil {
				return err
			}
		}
	}
	return nil
}
