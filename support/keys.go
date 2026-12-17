package support

// ContextKey is the type of keys used in the gin request KV store. The named
// type prevents accidental use of a raw string at framework call sites, but it
// does not by itself isolate runtime values (gin's KV store is map[string]any),
// so the constant values are namespaced with a reserved "axon:" prefix to avoid
// colliding with user-set keys.
type ContextKey string

// Well-known request-context keys. Ability singletons and per-request state are
// stored under these (core-architecture §4); each is annotated with the type it
// holds once the owning task lands.
const (
	IdentityKey   ContextKey = "axon:identity"   // *support.Identity — current principal (T5)
	SessionKey    ContextKey = "axon:session"    // *session.Manager (T25)
	CookieKey     ContextKey = "axon:cookie"     // *cookie.Manager (business cookies)
	ScopesKey     ContextKey = "axon:scopes"     // per-request scopes/permission cache (T4/T5)
	I18nKey       ContextKey = "axon:i18n"       // *i18n.Manager (T17)
	ValidateKey   ContextKey = "axon:validator"  // *validate.Validator (T24)
	NoCSRFKey     ContextKey = "axon:no_csrf"    // bool — route opted out of CSRF (T26)
	AuthorizerKey ContextKey = "axon:authorizer" // auth.Authorizer (T36)
)
