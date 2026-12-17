package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// LoadOption configures config.Load.
type LoadOption func(*loadOptions)

type loadOptions struct {
	sections []SectionSpec
}

// WithSections registers typed business configuration sections to merge from
// Go defaults, config.toml [section], optional <section>.toml, AXON_* env
// overrides, and runtime Section.Set/SetTemp overrides.
func WithSections(sections ...SectionSpec) LoadOption {
	return func(o *loadOptions) {
		o.sections = append(o.sections, sections...)
	}
}

// lookupSection returns the current effective untyped section value.
func (c *Config) lookupSection(name string) (any, SectionSource, bool, error) {
	if c == nil || c.sections == nil {
		return nil, "", false, nil
	}
	v, ok := c.sections.lookup(name)
	if !ok {
		return nil, "", false, nil
	}
	return v.value, v.source, true, nil
}

func (c *Config) setSectionOverride(name string, value any, temporary bool, ttl time.Duration) error {
	if c == nil || c.sections == nil {
		return errors.New("config: section store is not initialized")
	}
	return c.sections.set(name, value, temporary, ttl)
}

func (c *Config) resetSection(name string) error {
	if c == nil || c.sections == nil {
		return errors.New("config: section store is not initialized")
	}
	return c.sections.reset(name)
}

func (c *Config) watchSection(name string, fn func(sectionChange)) (func(), error) {
	if c == nil || c.sections == nil {
		return nil, errors.New("config: section store is not initialized")
	}
	return c.sections.watch(name, fn)
}

// Close stops section TTL timers and watchers; registered by bootstrap as a
// lifecycle close hook. Built-in Config fields remain readable.
func (c *Config) Close() {
	if c == nil || c.sections == nil {
		return
	}
	c.sections.close()
}

// loadSections re-reads a file and delegates to loadSectionsFromSnapshot; kept
// as a convenience wrapper for internal callers/tests. Config.Load uses the
// already-built shared snapshot so built-in and Section configuration share
// one source read, expansion and validation pass.
func loadSections(path string, specs []SectionSpec) (map[string]any, error) {
	snapshot, err := loadConfigSnapshot(path)
	if err != nil {
		return nil, err
	}
	return loadSectionsFromSnapshot(snapshot, specs)
}

func loadSectionsFromSnapshot(snapshot *configSnapshot, specs []SectionSpec) (map[string]any, error) {
	if snapshot == nil {
		return nil, errors.New("config: nil configuration snapshot")
	}
	path := snapshot.path
	builtins := builtinSectionNames()
	registered := make(map[string]bool, len(specs))
	// Top-level TOML section names are matched case-insensitively; nested
	// values (especially map fields) retain their original key casing.
	mainSections := snapshot.mainSections
	for _, spec := range specs {
		if spec == nil {
			return nil, errors.New("config: nil SectionSpec")
		}
		name := spec.SectionName()
		if !validSectionName(name) {
			return nil, fmt.Errorf("config: invalid section name %q (want lowercase [a-z][a-z0-9_]*)", name)
		}
		if builtins[name] {
			return nil, fmt.Errorf("config: section %q conflicts with a built-in config section", name)
		}
		if registered[name] {
			return nil, fmt.Errorf("config: section %q registered more than once", name)
		}
		registered[name] = true
	}
	// Fail fast on config.toml sections that have neither a built-in binding
	// nor a registered Section (catches typos / missing config/payment.go).
	for key := range mainSections {
		if !builtins[key] && !registered[key] {
			return nil, fmt.Errorf("config: unknown section [%s] in %s (register a config.Section in config/*.go)", key, path)
		}
	}
	if len(specs) == 0 {
		return nil, nil
	}

	defaultsBySection := make(map[string]map[string]any, len(specs))
	envPathsBySection := make(map[string][]string, len(specs))
	allowedEnvBySection := make(map[string]map[string]bool, len(specs))
	for _, spec := range specs {
		name := spec.SectionName()
		defaults, err := spec.sectionDefaultsMap()
		if err != nil {
			return nil, err
		}
		defaultsBySection[name] = defaults
		paths := sectionAllowedEnvPaths(spec, defaults)
		envPathsBySection[name] = paths
		allowed := make(map[string]bool, len(paths))
		for _, p := range paths {
			allowed[sectionEnvName(name, p)] = true
		}
		allowedEnvBySection[name] = allowed
	}
	if err := validateSectionEnvOverrides(specs, allowedEnvBySection); err != nil {
		return nil, err
	}

	loaded := make(map[string]any, len(specs))
	for _, spec := range specs {
		name := spec.SectionName()
		defaults := defaultsBySection[name]
		merged := map[string]any{}
		deepMergeMap(merged, defaults)

		if v, ok := mainSections[name]; ok {
			m, ok := v.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("config: [%s] in %s must be a table", name, path)
			}
			deepMergeMap(merged, m)
		}

		// Optional per-section TOML file: <configDir>/<section>.toml, then
		// <configDir>/config/<section>.toml as a fallback. Both may contain
		// top-level keys or a single [<section>] table.
		extra, found, err := snapshot.sectionFile(name)
		if err != nil {
			return nil, err
		}
		if found {
			wrapperKey := ""
			for k := range extra {
				if strings.EqualFold(k, name) {
					wrapperKey = k
					break
				}
			}
			if wrapperKey != "" {
				if len(extra) != 1 {
					return nil, fmt.Errorf("config: %s.toml must contain top-level keys or only a [%s] table", name, name)
				}
				m, ok := extra[wrapperKey].(map[string]any)
				if !ok {
					return nil, fmt.Errorf("config: [%s] in %s.toml must be a table", name, name)
				}
				extra = m
			}
			deepMergeMap(merged, extra)
		}

		// Expand ${VAR} in values coming from Go defaults / files, then overlay
		// AXON_<SECTION>_<FIELD> environment variables literally.
		merged = expandRawStrings(merged).(map[string]any)
		applySectionEnv(name, envPathsBySection[name], merged)

		value, err := spec.decodeSection(merged)
		if err != nil {
			return nil, err
		}
		loaded[name] = value
	}
	return loaded, nil
}

func readSectionFile(dir, name string) (map[string]any, bool, error) {
	candidates := []string{
		filepath.Join(dir, name+".toml"),
		filepath.Join(dir, "config", name+".toml"),
	}
	for _, path := range candidates {
		m, ok, err := readTOMLIfExists(path)
		if err != nil {
			return nil, false, err
		}
		if ok {
			return m, true, nil
		}
	}
	return nil, false, nil
}

func readTOMLIfExists(path string) (map[string]any, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]any{}, false, nil
		}
		return nil, false, fmt.Errorf("config: read %s: %w", path, err)
	}
	defer f.Close()
	var raw map[string]any
	if _, err := toml.NewDecoder(f).Decode(&raw); err != nil {
		return nil, false, fmt.Errorf("config: read %s: %w", path, err)
	}
	normalized, _ := normalizeRawValue(raw).(map[string]any)
	if normalized == nil {
		normalized = map[string]any{}
	}
	return normalized, true, nil
}

func normalizeRawValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = normalizeRawValue(val)
		}
		return out
	case []map[string]any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = normalizeRawValue(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = normalizeRawValue(val)
		}
		return out
	default:
		return v
	}
}

func deepMergeMap(dst, src map[string]any) {
	for k, v := range src {
		if sm, ok := v.(map[string]any); ok {
			if dm, ok := dst[k].(map[string]any); ok {
				deepMergeMap(dm, sm)
				continue
			}
			cm := map[string]any{}
			deepMergeMap(cm, sm)
			dst[k] = cm
			continue
		}
		dst[k] = v
	}
}

func expandRawStrings(v any) any {
	switch x := v.(type) {
	case string:
		return expandEnvString(x)
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = expandRawStrings(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = expandRawStrings(val)
		}
		return out
	default:
		return v
	}
}

type sectionEnvPathsSpec interface {
	sectionEnvPaths() []string
}

func sectionAllowedEnvPaths(spec SectionSpec, defaults map[string]any) []string {
	if p, ok := spec.(sectionEnvPathsSpec); ok {
		return p.sectionEnvPaths()
	}
	var paths []string
	collectEnvPaths(defaults, "", &paths)
	return paths
}

func sectionEnvName(section, path string) string {
	return "AXON_" + strings.ToUpper(strings.ReplaceAll(section+"."+path, ".", "_"))
}

func validateSectionEnvOverrides(specs []SectionSpec, allowed map[string]map[string]bool) error {
	type prefixOwner struct {
		prefix string
		name   string
	}
	owners := make([]prefixOwner, 0, len(specs))
	for _, spec := range specs {
		name := spec.SectionName()
		owners = append(owners, prefixOwner{
			prefix: "AXON_" + strings.ToUpper(name) + "_",
			name:   name,
		})
	}
	for _, entry := range os.Environ() {
		key := entry
		if i := strings.IndexByte(entry, '='); i >= 0 {
			key = entry[:i]
		}
		if !strings.HasPrefix(key, "AXON_") {
			continue
		}
		owner := ""
		ownerLen := 0
		for _, p := range owners {
			if strings.HasPrefix(key, p.prefix) && len(p.prefix) > ownerLen {
				owner = p.name
				ownerLen = len(p.prefix)
			}
		}
		if owner == "" {
			continue
		}
		if !allowed[owner][key] {
			return fmt.Errorf("config: env override %s is not supported for section %q: only scalar/nested struct/slice fields declared by Go defaults are env-overridable; map/dynamic keys must use TOML files or Section.Set/SetTemp", key, owner)
		}
	}
	return nil
}

func applySectionEnv(section string, paths []string, merged map[string]any) {
	for _, path := range paths {
		envName := sectionEnvName(section, path)
		val, ok := os.LookupEnv(envName)
		if !ok || val == "" {
			continue
		}
		setMapPath(merged, strings.Split(path, "."), val)
	}
}

func collectEnvPaths(v any, prefix string, out *[]string) {
	switch x := v.(type) {
	case map[string]any:
		if len(x) == 0 {
			return
		}
		for k, val := range x {
			path := k
			if prefix != "" {
				path = prefix + "." + k
			}
			collectEnvPaths(val, path, out)
		}
	default:
		if prefix != "" {
			*out = append(*out, prefix)
		}
	}
}

func setMapPath(m map[string]any, path []string, value any) {
	if len(path) == 0 {
		return
	}
	if len(path) == 1 {
		m[path[0]] = value
		return
	}
	child, ok := m[path[0]].(map[string]any)
	if !ok {
		child = map[string]any{}
		m[path[0]] = child
	}
	setMapPath(child, path[1:], value)
}

func validSectionName(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9' && i > 0) || (r == '_' && i > 0) {
			continue
		}
		return false
	}
	return true
}

func builtinSectionNames() map[string]bool {
	t := reflect.TypeOf(Config{})
	out := make(map[string]bool, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		sf := t.Field(i)
		if sf.PkgPath != "" {
			continue
		}
		tag := sf.Tag.Get("mapstructure")
		name, _ := parseMapstructureTag(tag)
		if name == "" {
			name = strings.ToLower(sf.Name)
		}
		if name != "" && name != "-" {
			out[name] = true
		}
	}
	return out
}
