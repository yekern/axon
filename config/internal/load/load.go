// Package load owns raw TOML snapshot loading, normalization, environment
// expansion, .env scoping and Viper decode hooks. It must not import the public
// config facade.
package load

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/joho/godotenv"
	"github.com/mitchellh/mapstructure"
)

var envPlaceholderRe = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(:-[^}]*)?\}`)

func expandEnvString(s string) string {
	return envPlaceholderRe.ReplaceAllStringFunc(s, func(match string) string {
		body := match[2 : len(match)-1]
		name, fallback, hasFallback := strings.Cut(body, ":-")
		if value := os.Getenv(name); value != "" {
			return value
		}
		if hasFallback {
			return fallback
		}
		return ""
	})
}

// DecodeHooks composes the string→duration and string→slice hooks Viper uses
// by default; passing a custom DecodeHook replaces built-ins, so they must be
// re-added.
func DecodeHooks() mapstructure.DecodeHookFunc {
	return mapstructure.ComposeDecodeHookFunc(
		mapstructure.StringToTimeDurationHookFunc(),
		mapstructure.StringToSliceHookFunc(","),
	)
}

// Snapshot is the single parsed-source snapshot shared by built-in Config
// decoding and typed Section loading.
type Snapshot struct {
	Path         string
	Exists       bool
	Raw          map[string]any
	Expanded     map[string]any
	MainSections map[string]any
	Dir          string
	sectionFiles map[string]sectionFileSnapshot
}

type sectionFileSnapshot struct {
	raw   map[string]any
	found bool
}

// ReadSnapshot reads, validates and expands the main TOML source once.
func ReadSnapshot(path string) (*Snapshot, error) {
	explicit := path != ""
	if path == "" {
		path = "config.toml"
	}
	raw, exists, err := ReadTOMLIfExists(path)
	if err != nil {
		return nil, fmt.Errorf("config: read %s: %w", path, err)
	}
	if explicit && !exists {
		return nil, fmt.Errorf("config: read %s: %w", path, os.ErrNotExist)
	}
	if exists {
		if err := validateDynamicMapKeys(raw); err != nil {
			return nil, fmt.Errorf("config: read %s: %w", path, err)
		}
	}
	if raw == nil {
		raw = map[string]any{}
	}
	expanded, _ := ExpandRawStrings(raw).(map[string]any)
	if expanded == nil {
		expanded = map[string]any{}
	}
	mainSections := make(map[string]any, len(raw))
	for k, v := range raw {
		mainSections[strings.ToLower(k)] = v
	}
	return &Snapshot{
		Path:         path,
		Exists:       exists,
		Raw:          raw,
		Expanded:     expanded,
		MainSections: mainSections,
		Dir:          filepath.Dir(path),
		sectionFiles: make(map[string]sectionFileSnapshot),
	}, nil
}

// SectionFile returns the cached optional <section>.toml source.
func (s *Snapshot) SectionFile(name string) (map[string]any, bool, error) {
	if s == nil {
		return nil, false, nil
	}
	if cached, ok := s.sectionFiles[name]; ok {
		return cached.raw, cached.found, nil
	}
	raw, found, err := ReadSectionFile(s.Dir, name)
	if err != nil {
		return nil, false, err
	}
	s.sectionFiles[name] = sectionFileSnapshot{raw: raw, found: found}
	return raw, found, nil
}

// ReadSectionFile loads <dir>/<name>.toml, then <dir>/config/<name>.toml.
func ReadSectionFile(dir, name string) (map[string]any, bool, error) {
	candidates := []string{
		filepath.Join(dir, name+".toml"),
		filepath.Join(dir, "config", name+".toml"),
	}
	for _, path := range candidates {
		m, ok, err := ReadTOMLIfExists(path)
		if err != nil {
			return nil, false, err
		}
		if ok {
			return m, true, nil
		}
	}
	return nil, false, nil
}

// ReadTOMLIfExists decodes a TOML file into normalized maps; missing files
// return an empty map and found=false.
func ReadTOMLIfExists(path string) (map[string]any, bool, error) {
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
	normalized, _ := NormalizeRawValue(raw).(map[string]any)
	if normalized == nil {
		normalized = map[string]any{}
	}
	return normalized, true, nil
}

// NormalizeRawValue recursively normalizes TOML map/slice values into
// map[string]any.
func NormalizeRawValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = NormalizeRawValue(val)
		}
		return out
	case []map[string]any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = NormalizeRawValue(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = NormalizeRawValue(val)
		}
		return out
	default:
		return v
	}
}

// DeepMergeMap merges src maps/tables into dst recursively; scalar values
// overwrite, nested maps are merged.
func DeepMergeMap(dst, src map[string]any) {
	for k, v := range src {
		if sm, ok := v.(map[string]any); ok {
			if dm, ok := dst[k].(map[string]any); ok {
				DeepMergeMap(dm, sm)
				continue
			}
			cm := map[string]any{}
			DeepMergeMap(cm, sm)
			dst[k] = cm
			continue
		}
		dst[k] = v
	}
}

// ExpandRawStrings expands ${VAR} and ${VAR:-default} placeholders in strings
// recursively. A non-empty environment value always wins; ${VAR} expands to an
// empty string when unset/empty, while ${VAR:-default} uses default. Placeholder
// defaults may contain any character except '}'.
func ExpandRawStrings(v any) any {
	switch x := v.(type) {
	case string:
		return expandEnvString(x)
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = ExpandRawStrings(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = ExpandRawStrings(val)
		}
		return out
	default:
		return v
	}
}

// ApplyDotEnv temporarily applies .env keys that are not already present in
// the process environment; the returned restore removes only keys added by
// this call.
func ApplyDotEnv() func() {
	values, err := godotenv.Read(".env")
	if err != nil || len(values) == 0 {
		return func() {}
	}
	var added []string
	for key, value := range values {
		if _, exists := os.LookupEnv(key); exists {
			continue
		}
		if err := os.Setenv(key, value); err == nil {
			added = append(added, key)
		}
	}
	return func() {
		for _, key := range added {
			_ = os.Unsetenv(key)
		}
	}
}

func validateDynamicMapKeys(raw map[string]any) error {
	if err := validateNamedMap(raw, []string{"database", "connections"}, "database.connections"); err != nil {
		return err
	}
	if err := validateNamedMap(raw, []string{"storage", "disks"}, "storage.disks"); err != nil {
		return err
	}
	if err := validateNamedMap(raw, []string{"jwt", "guards"}, "jwt.guards"); err != nil {
		return err
	}
	db, ok := lookupFold(raw, "database")
	if !ok {
		return nil
	}
	dbMap, ok := db.(map[string]any)
	if !ok {
		return nil
	}
	conns, ok := lookupFold(dbMap, "connections")
	if !ok {
		return nil
	}
	connMap, ok := conns.(map[string]any)
	if !ok {
		return nil
	}
	for name, rawConn := range connMap {
		cm, ok := rawConn.(map[string]any)
		if !ok {
			continue
		}
		params, ok := lookupFold(cm, "params")
		if !ok {
			continue
		}
		pm, ok := params.(map[string]any)
		if !ok {
			continue
		}
		for key := range pm {
			if !validDynamicMapKey(key) {
				return fmt.Errorf("config: database.connections.%s.params key %q must be lowercase (dynamic map keys are case-sensitive; uppercase/mixed case is rejected instead of silently lowercased)", name, key)
			}
		}
	}
	return nil
}

func validateNamedMap(raw map[string]any, path []string, display string) error {
	cur := raw
	for i, part := range path {
		v, ok := lookupFold(cur, part)
		if !ok {
			return nil
		}
		if i == len(path)-1 {
			m, ok := v.(map[string]any)
			if !ok {
				return nil
			}
			for key := range m {
				if !validDynamicMapKey(key) {
					return fmt.Errorf("config: %s key %q must be lowercase (dynamic map keys are case-sensitive; uppercase/mixed case is rejected instead of silently lowercased)", display, key)
				}
			}
			return nil
		}
		next, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		cur = next
	}
	return nil
}

func lookupFold(m map[string]any, key string) (any, bool) {
	for k, v := range m {
		if strings.EqualFold(k, key) {
			return v, true
		}
	}
	return nil, false
}

func validDynamicMapKey(k string) bool {
	if k == "" || strings.TrimSpace(k) != k {
		return false
	}
	return strings.ToLower(k) == k
}
