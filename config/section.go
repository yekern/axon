package config

import (
	"encoding"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/mitchellh/mapstructure"

	configsections "github.com/yekern/axon/config/internal/sections"
)

// SectionSource identifies where a section's current effective value came from.
type SectionSource string

const (
	// SectionSourceConfig is the merged value from Go defaults, config.toml,
	// <section>.toml and environment overrides.
	SectionSourceConfig SectionSource = "config"
	// SectionSourceRuntime is a persistent runtime override (Section.Set).
	SectionSourceRuntime SectionSource = "runtime"
	// SectionSourceTemp is a temporary TTL override (Section.SetTemp).
	SectionSourceTemp SectionSource = "temp"
)

// SectionChange is delivered to typed section watchers after the effective
// section value/source/expiry changes.
type SectionChange[T any] struct {
	Section      string
	Old          T
	New          T
	OldSource    SectionSource
	NewSource    SectionSource
	NewExpiresAt time.Time
	Version      uint64
	At           time.Time
}

// Section is a typed, named configuration section declared in Go (for example
// config/payment.go in an application) and merged with config.toml/[payment]
// plus an optional payment.toml file and environment overrides. Since T84 its
// loader shares the same configSnapshot/precedence pipeline as built-in Config.
type Section[T any] struct {
	name        string
	defaults    T
	validator   func(T) error
	description string
	needsClone  bool
}

// SectionSpec is implemented by *Section[T]. Applications typically collect
// section specs in their config package and pass them via
// bootstrap.Options.ConfigSections.
type SectionSpec interface {
	SectionName() string
	sectionDefaultsMap() (map[string]any, error)
	decodeSection(raw map[string]any) (any, error)
}

// NewSection declares a typed configuration section. name must be lowercase
// alphanumeric/underscore and must not collide with framework built-ins
// (validated during Load). Defaults must be a struct value.
func NewSection[T any](name string, defaults T) *Section[T] {
	return &Section[T]{
		name:       strings.ToLower(strings.TrimSpace(name)),
		defaults:   defaults,
		needsClone: configsections.TypeNeedsClone(reflect.TypeOf((*T)(nil)).Elem()),
	}
}

// WithValidator attaches a validation function run on defaults, loaded
// config, and runtime Set/SetTemp values. Chain it on NewSection:
//
//	config.NewSection("payment", Payment{...}).WithValidator(func(p Payment) error { ... })
func (s *Section[T]) WithValidator(fn func(T) error) *Section[T] {
	if s != nil {
		s.validator = fn
	}
	return s
}

// WithDescription attaches a human-readable description for diagnostics/docs.
func (s *Section[T]) WithDescription(desc string) *Section[T] {
	if s != nil {
		s.description = desc
	}
	return s
}

// Name returns the canonical (lowercase) section name.
func (s *Section[T]) Name() string {
	if s == nil {
		return ""
	}
	return s.name
}

// SectionName implements SectionSpec.
func (s *Section[T]) SectionName() string { return s.Name() }

// Defaults returns a copy of the Go-level default value for the section.
func (s *Section[T]) Defaults() T {
	if s == nil {
		var zero T
		return zero
	}
	if s.needsClone {
		return configsections.CloneValue(s.defaults).(T)
	}
	return s.defaults
}

// Description returns the optional human-readable description.
func (s *Section[T]) Description() string {
	if s == nil {
		return ""
	}
	return s.description
}

// Get returns the current effective section value:
// runtime temp override > runtime persistent override > merged config value
// (Go defaults < config.toml [section] < <section>.toml < AXON_* env).
func (s *Section[T]) Get(cfg *Config) (T, error) {
	var zero T
	if s == nil {
		return zero, fmt.Errorf("config: nil section")
	}
	if cfg == nil {
		return zero, fmt.Errorf("config: nil config")
	}
	raw, _, ok, err := cfg.lookupSection(s.name)
	if err != nil {
		return zero, err
	}
	if !ok {
		return zero, fmt.Errorf("config: section %q is not registered on this config", s.name)
	}
	v, ok := raw.(T)
	if !ok {
		return zero, fmt.Errorf("config: section %q has unexpected type %T (want %T)", s.name, raw, zero)
	}
	if s.needsClone {
		return configsections.CloneValue(v).(T), nil
	}
	return v, nil
}

// ensureLoaded verifies this handle targets a section loaded on cfg with the
// same concrete type, preventing a mismatched Section[T] handle from being
// used to Set/Temp/Reset/Watch another section with the same name.
func (s *Section[T]) ensureLoaded(cfg *Config) error {
	var zero T
	if s == nil || cfg == nil {
		return fmt.Errorf("config: nil section or config")
	}
	raw, _, ok, err := cfg.lookupSection(s.name)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("config: section %q is not registered on this config", s.name)
	}
	if _, ok := raw.(T); !ok {
		return fmt.Errorf("config: section %q has unexpected type %T (want %T)", s.name, raw, zero)
	}
	return nil
}

// Set installs a persistent runtime override for the section. The value must
// pass the section validator. Reset clears runtime overrides and returns to
// the merged config/default value.
func (s *Section[T]) Set(cfg *Config, value T) error {
	if err := s.ensureLoaded(cfg); err != nil {
		return err
	}
	if s.needsClone {
		value = configsections.CloneValue(value).(T)
	}
	if err := validateSectionValue(s, value); err != nil {
		return err
	}
	return cfg.setSectionOverride(s.name, value, false, 0)
}

// SetTemp installs a temporary runtime override that expires after ttl and
// falls back to the persistent runtime override or merged config value.
func (s *Section[T]) SetTemp(cfg *Config, value T, ttl time.Duration) error {
	if err := s.ensureLoaded(cfg); err != nil {
		return err
	}
	if ttl <= 0 {
		return fmt.Errorf("config: section %q ttl must be positive", s.name)
	}
	if s.needsClone {
		value = configsections.CloneValue(value).(T)
	}
	if err := validateSectionValue(s, value); err != nil {
		return err
	}
	return cfg.setSectionOverride(s.name, value, true, ttl)
}

// Reset removes both persistent and temporary runtime overrides for the section.
func (s *Section[T]) Reset(cfg *Config) error {
	if err := s.ensureLoaded(cfg); err != nil {
		return err
	}
	return cfg.resetSection(s.name)
}

// Watch subscribes to changes of the effective typed section value. Callbacks
// run asynchronously in commit order; panics are isolated by the underlying
// dispatcher. Cancel is idempotent.
func (s *Section[T]) Watch(cfg *Config, fn func(SectionChange[T])) (func(), error) {
	if s == nil || cfg == nil || fn == nil {
		return nil, fmt.Errorf("config: nil section, config or watcher")
	}
	if err := s.ensureLoaded(cfg); err != nil {
		return nil, err
	}
	return cfg.watchSection(s.name, func(ch configsections.Change) {
		oldVal, _ := ch.Old.(T)
		newVal, _ := ch.New.(T)
		if s.needsClone {
			oldVal = configsections.CloneValue(oldVal).(T)
			newVal = configsections.CloneValue(newVal).(T)
		}
		fn(SectionChange[T]{
			Section:      s.name,
			Old:          oldVal,
			New:          newVal,
			OldSource:    SectionSource(ch.OldSource),
			NewSource:    SectionSource(ch.NewSource),
			NewExpiresAt: ch.NewExpiresAt,
			Version:      ch.Version,
			At:           ch.At,
		})
	})
}

// sectionEnvPaths returns the AXON_<SECTION>_<PATH> env paths discoverable
// from the section's Go type: scalar, slice/array and nested struct fields.
// Dynamic map fields (including empty maps) are intentionally excluded because
// env names cannot preserve arbitrary map-key casing or nested path boundaries;
// those keys must be configured via TOML or Section.Set/SetTemp.
func (s *Section[T]) sectionEnvPaths() []string {
	var out []string
	collectTypeEnvPaths(reflect.TypeOf(s.defaults), "", &out)
	return out
}

var textUnmarshalerType = reflect.TypeOf((*encoding.TextUnmarshaler)(nil)).Elem()

func collectTypeEnvPaths(t reflect.Type, prefix string, out *[]string) {
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil {
		return
	}
	if t == reflect.TypeOf(time.Time{}) || t.Implements(textUnmarshalerType) || reflect.PointerTo(t).Implements(textUnmarshalerType) {
		if prefix != "" {
			*out = append(*out, prefix)
		}
		return
	}
	switch t.Kind() {
	case reflect.Struct:
		for i := 0; i < t.NumField(); i++ {
			sf := t.Field(i)
			if sf.PkgPath != "" && !sf.Anonymous {
				continue
			}
			name, opts := parseMapstructureTag(sf.Tag.Get("mapstructure"))
			if name == "-" || hasOption(opts, "remain") {
				continue
			}
			squash := hasOption(opts, "squash") || sf.Anonymous
			if squash {
				collectTypeEnvPaths(sf.Type, prefix, out)
				continue
			}
			if name == "" {
				name = sf.Name
			}
			path := strings.ToLower(name)
			if prefix != "" {
				path = prefix + "." + path
			}
			collectTypeEnvPaths(sf.Type, path, out)
		}
	case reflect.Map:
		// Dynamic maps are not env-discoverable; see method comment.
		return
	case reflect.Slice, reflect.Array:
		if prefix != "" {
			*out = append(*out, prefix)
		}
	default:
		if prefix != "" {
			*out = append(*out, prefix)
		}
	}
}

func (s *Section[T]) sectionDefaultsMap() (map[string]any, error) {
	if s == nil {
		return nil, fmt.Errorf("config: nil section")
	}
	m, err := structToMap(reflect.ValueOf(s.defaults), 0)
	if err != nil {
		return nil, fmt.Errorf("config: section %q defaults: %w", s.name, err)
	}
	return m, nil
}

func (s *Section[T]) decodeSection(raw map[string]any) (any, error) {
	if s == nil {
		return nil, fmt.Errorf("config: nil section")
	}
	var out T
	dec, err := mapstructure.NewDecoder(&mapstructure.DecoderConfig{
		Result:  &out,
		TagName: "mapstructure",
		DecodeHook: mapstructure.ComposeDecodeHookFunc(
			mapstructure.StringToTimeDurationHookFunc(),
			mapstructure.StringToSliceHookFunc(","),
			mapstructure.TextUnmarshallerHookFunc(),
		),
		WeaklyTypedInput: true,
		ErrorUnused:      true,
		Squash:           true,
	})
	if err != nil {
		return nil, fmt.Errorf("config: section %q decoder: %w", s.name, err)
	}
	if err := dec.Decode(raw); err != nil {
		return nil, fmt.Errorf("config: section %q: %w", s.name, err)
	}
	if err := validateSectionValue(s, out); err != nil {
		return nil, err
	}
	return out, nil
}

func validateSectionValue[T any](s *Section[T], value T) (err error) {
	if s.validator == nil {
		return nil
	}
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("config: section %q validator panic: %v", s.name, r)
		}
	}()
	if verr := s.validator(value); verr != nil {
		return fmt.Errorf("config: section %q validation failed: %w", s.name, verr)
	}
	return nil
}

// structToMap converts a struct's exported fields into a map using mapstructure
// tags (falling back to field names). Nested structs become nested maps;
// time.Time and scalar/map/slice values are preserved as-is.
func structToMap(v reflect.Value, depth int) (map[string]any, error) {
	if depth > 16 {
		return nil, fmt.Errorf("nested defaults too deep")
	}
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return map[string]any{}, nil
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return nil, fmt.Errorf("defaults must be a struct, got %s", v.Kind())
	}
	if v.Type() == reflect.TypeOf(time.Time{}) {
		return nil, fmt.Errorf("defaults must be a struct, got time.Time")
	}
	out := make(map[string]any)
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		sf := t.Field(i)
		if sf.PkgPath != "" && !sf.Anonymous {
			continue
		}
		tag := sf.Tag.Get("mapstructure")
		name, opts := parseMapstructureTag(tag)
		if name == "-" {
			continue
		}
		if hasOption(opts, "remain") {
			continue
		}
		squash := hasOption(opts, "squash") || sf.Anonymous
		if squash {
			// Match mapstructure's Squash behavior: anonymous embedded structs
			// and fields tagged ",squash" are flattened into the parent section.
			if name == "-" {
				continue
			}
			embedded, err := structToMap(v.Field(i), depth+1)
			if err != nil {
				return nil, err
			}
			for k, val := range embedded {
				out[k] = val
			}
			continue
		}
		if name == "" {
			name = sf.Name
		}
		key := strings.ToLower(name)
		fv := v.Field(i)
		val, err := defaultValue(fv, depth+1)
		if err != nil {
			return nil, fmt.Errorf("field %s: %w", sf.Name, err)
		}
		out[key] = val
	}
	return out, nil
}

func defaultValue(v reflect.Value, depth int) (any, error) {
	if !v.IsValid() {
		return nil, nil
	}
	if depth > 16 {
		return nil, fmt.Errorf("nested defaults too deep")
	}
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return nil, nil
		}
		v = v.Elem()
	}
	switch v.Kind() {
	case reflect.Struct:
		if v.Type() == reflect.TypeOf(time.Time{}) {
			return v.Interface(), nil
		}
		return structToMap(v, depth+1)
	case reflect.Slice, reflect.Array:
		out := make([]any, v.Len())
		for i := 0; i < v.Len(); i++ {
			val, err := defaultValue(v.Index(i), depth+1)
			if err != nil {
				return nil, err
			}
			out[i] = val
		}
		return out, nil
	case reflect.Map:
		if v.Type().Key().Kind() != reflect.String {
			return v.Interface(), nil
		}
		out := make(map[string]any, v.Len())
		iter := v.MapRange()
		for iter.Next() {
			val, err := defaultValue(iter.Value(), depth+1)
			if err != nil {
				return nil, err
			}
			out[iter.Key().String()] = val
		}
		return out, nil
	default:
		return v.Interface(), nil
	}
}

func parseMapstructureTag(tag string) (string, []string) {
	if tag == "" {
		return "", nil
	}
	parts := strings.Split(tag, ",")
	return parts[0], parts[1:]
}

func hasOption(opts []string, want string) bool {
	for _, o := range opts {
		if o == want {
			return true
		}
	}
	return false
}
