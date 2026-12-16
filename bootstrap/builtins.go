package bootstrap

import (
	"github.com/yekern/axon/auth"
	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/container"
	"github.com/yekern/axon/database"
	"github.com/yekern/axon/filesystem"
	"github.com/yekern/axon/redis"
)

// builtins returns the framework's built-in providers in dependency order
// (core §2 table). config and logger are loaded directly by Bootstrap rather
// than registered as container providers. crypt (T16) and later abilities
// append their providers here.
func builtins() []container.Provider {
	return []container.Provider{
		database.Provider(), // 4 database
		redis.Provider(),    // 5 redis
		cache.Provider(),    // 6 cache
		auth.Provider(),     // 8 jwt + 9 authorizer
		filesystem.Provider(), // 12 filesystem
	}
}
