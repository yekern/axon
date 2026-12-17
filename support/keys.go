package support

// ContextKey is an alias for string so support.XKey and string(support.XKey)
// refer to the identical gin Context key. Gin's KV store is map[any]any; a
// defined type would silently miss string-keyed lookups.
type ContextKey = string

// Well-known request-context keys. Every framework key uses the reserved
// "axon:" prefix to avoid colliding with user-set keys; direct support.XKey
// use and string(support.XKey) are equivalent.
const (
	IdentityKey        ContextKey = "axon:identity"   // *support.Identity — current principal
	SessionKey         ContextKey = "axon:session"    // *session.Manager
	CookieKey          ContextKey = "axon:cookie"     // *cookie.Manager (business cookies)
	NoCSRFKey          ContextKey = "axon:no_csrf"    // bool — route opted out of CSRF
	AuthorizerKey      ContextKey = "axon:authorizer" // auth.Authorizer
	ViewKey            ContextKey = "axon:view"       // *view.Renderer
	ConfigKey          ContextKey = "axon:config"     // *config.Config
	DBKey              ContextKey = "axon:db"         // *gorm.DB
	CacheKey           ContextKey = "axon:cache"      // cache.CacheInterface
	RedisKey           ContextKey = "axon:redis"      // *redis.Client
	LoggerKey          ContextKey = "axon:logger"     // *zap.Logger
	ContextInstanceKey ContextKey = "axon:context"    // *router.Context (internal wrapper)
)
