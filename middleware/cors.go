package middleware

import (
	"strconv"
	"strings"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/router"
)

// CORS returns middleware that sets Access-Control-* headers for allowed
// origins and answers preflight OPTIONS with 204 (middleware.md §2). A
// disallowed origin gets no CORS headers (the browser blocks the response).
func CORS(cfg config.CorsConfig) router.MiddlewareFunc {
	allowed := make(map[string]struct{}, len(cfg.AllowedOrigins))
	for _, o := range cfg.AllowedOrigins {
		allowed[o] = struct{}{}
	}
	_, allowAll := allowed["*"]
	methods := strings.Join(cfg.AllowedMethods, ", ")
	headers := strings.Join(cfg.AllowedHeaders, ", ")
	exposed := strings.Join(cfg.ExposedHeaders, ", ")

	return func(c *router.Context) {
		if !allowAll {
			// Response varies by Origin (even when disallowed/absent), so shared
			// caches don't serve a no-CORS response to an allowed origin.
			c.Writer.Header().Add("Vary", "Origin")
		}
		origin := c.GetHeader("Origin")
		if origin == "" {
			c.Next()
			return
		}
		if allowAll {
			c.Header("Access-Control-Allow-Origin", "*")
		} else if _, ok := allowed[origin]; ok {
			c.Header("Access-Control-Allow-Origin", origin)
		} else {
			c.Next() // disallowed origin → no CORS headers
			return
		}
		if cfg.AllowCredentials {
			c.Header("Access-Control-Allow-Credentials", "true")
		}
		if exposed != "" {
			c.Header("Access-Control-Expose-Headers", exposed)
		}

		// preflight
		if c.Request.Method == "OPTIONS" && c.GetHeader("Access-Control-Request-Method") != "" {
			if methods != "" {
				c.Header("Access-Control-Allow-Methods", methods)
			}
			if headers != "" {
				c.Header("Access-Control-Allow-Headers", headers)
			}
			if cfg.MaxAge > 0 {
				c.Header("Access-Control-Max-Age", strconv.Itoa(cfg.MaxAge))
			}
			c.AbortWithStatus(204)
			return
		}
		c.Next()
	}
}
