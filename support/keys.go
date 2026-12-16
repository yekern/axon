package support

// ContextKey is the type of keys used in the gin request KV store. Using a
// distinct named type (instead of a plain string) keeps framework keys from
// colliding with user-set values.
type ContextKey string

// Well-known request-context keys. Ability singletons and per-request state are
// stored under these (core-architecture §4); each is annotated with the type it
// holds once the owning task lands.
const (
	IdentityKey ContextKey = "identity"  // *support.Identity — current principal (T5)
	SessionKey  ContextKey = "session"   // *session.Manager (T25)
	ScopesKey   ContextKey = "scopes"    // per-request scopes/permission cache (T4/T5)
	I18nKey     ContextKey = "i18n"      // *i18n.Manager (T17)
	ValidateKey ContextKey = "validator" // *validate.Validator (T24)
)
