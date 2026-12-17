// Package validate provides struct-tag validation on top of
// go-playground/validator. Validation error messages come from the framework
// i18n message files (validation.<tag>), so validation and business errors share
// one message source — validate.md.
package validate

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"

	"github.com/go-playground/validator/v10"

	"github.com/yekern/axon/i18n"
)

// FieldError is one failed rule on one field.
type FieldError struct {
	Field string // field name (json/form tag name when present)
	Tag   string // failed rule (required/email/…)
	Param string // rule parameter (e.g. "8" for min=8)
}

// Validator wraps go-playground/validator with i18n-backed error messages.
type Validator struct {
	v    *validator.Validate
	i18n *i18n.Manager

	// mu guards validation and rule registration together: validator's own
	// RegisterValidation is not safe to call while Struct reads its rule map.
	mu     sync.RWMutex
	msgIDs map[string]string // custom rule tag → i18n message key
	rules  map[string]validator.Func
}

// newPlayground creates the underlying validator with the shared field-name
// resolver. It is rebuilt on re-registration so validator's per-type metadata
// cache does not keep stale rule function pointers.
func newPlayground() *validator.Validate {
	v := validator.New()
	v.RegisterTagNameFunc(func(fld reflect.StructField) string {
		for _, key := range []string{"json", "form"} {
			tag := fld.Tag.Get(key)
			if tag == "" {
				continue
			}
			name, _, _ := strings.Cut(tag, ",")
			if name != "" && name != "-" {
				return name
			}
		}
		return fld.Name
	})
	return v
}

// New builds a Validator whose messages are resolved from m.
func New(m *i18n.Manager) *Validator {
	return &Validator{v: newPlayground(), i18n: m, msgIDs: map[string]string{}, rules: map[string]validator.Func{}}
}

// Struct validates s and returns all field errors (nil when valid).
func (v *Validator) Struct(s any) (out []FieldError) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	defer func() {
		// A panic from a malformed tag or a custom rule must not leave the
		// read lock held (which would deadlock later Register calls).
		if r := recover(); r != nil {
			out = []FieldError{{Tag: "invalid", Param: fmt.Sprint(r)}}
		}
	}()
	err := v.v.Struct(s)
	if err == nil {
		return nil
	}
	if verrs, ok := errors.AsType[validator.ValidationErrors](err); ok {
		out = make([]FieldError, 0, len(verrs))
		for _, fe := range verrs {
			out = append(out, FieldError{
				Field: fieldPath(fe),
				Tag:   fe.Tag(),
				Param: fe.Param(),
			})
		}
		return out
	}
	// InvalidValidationError (e.g. non-struct input): surface it as a field
	// error instead of panicking.
	return []FieldError{{Tag: "invalid", Param: err.Error()}}
}

// fieldPath returns the relative dotted field path (e.g. "billing.email") by
// stripping the root struct name from the validator namespace.
func fieldPath(fe validator.FieldError) string {
	ns := fe.Namespace()
	if i := strings.IndexByte(ns, '.'); i >= 0 && i+1 < len(ns) {
		return ns[i+1:]
	}
	return fe.Field()
}

// Translate turns field errors into field → localized message using the
// validation.<tag> i18n key, or the msgID bound to a custom rule. Field and
// Param are passed as template data so messages can interpolate them.
func (v *Validator) Translate(errs []FieldError, lang string) map[string]string {
	out := make(map[string]string, len(errs))
	for _, e := range errs {
		msgID := v.msgID(e.Tag)
		msg := msgID
		if v.i18n != nil {
			msg = v.i18n.TLang(lang, msgID, "Field", e.Field, "Param", e.Param)
		}
		out[e.Field] = msg
	}
	return out
}

func (v *Validator) msgID(tag string) string {
	v.mu.RLock()
	msgID, ok := v.msgIDs[tag]
	v.mu.RUnlock()
	if ok && msgID != "" {
		return msgID
	}
	return "validation." + tag
}

// Register adds a custom validation rule and binds failures to msgID (an i18n
// key such as "validation.mobile"). An empty msgID resets the rule to the
// default "validation.<tag>" key.
func (v *Validator) Register(tag string, fn validator.Func, msgID string) (err error) {
	if strings.TrimSpace(tag) == "" {
		return errors.New("validate: rule tag must not be empty")
	}
	if fn == nil {
		return errors.New("validate: rule func must not be nil")
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	// RegisterValidation panics on restricted/invalid tag names; turn that
	// into an error so a bad provider registration fails startup cleanly.
	if err = safeRegisterRule(v.v, tag, fn); err != nil {
		return err
	}
	if v.rules == nil {
		v.rules = map[string]validator.Func{}
	}
	v.rules[tag] = fn
	// Rebuild the validator so cached struct metadata cannot retain an older
	// function pointer after re-registering an existing tag.
	nv := newPlayground()
	for t, f := range v.rules {
		if err := safeRegisterRule(nv, t, f); err != nil {
			return err
		}
	}
	v.v = nv
	if msgID != "" {
		v.msgIDs[tag] = msgID
	} else {
		delete(v.msgIDs, tag)
	}
	return nil
}

func safeRegisterRule(v *validator.Validate, tag string, fn validator.Func) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("validate: register rule %q: %v", tag, r)
		}
	}()
	return v.RegisterValidation(tag, fn)
}
