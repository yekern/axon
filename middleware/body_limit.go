package middleware

import (
	nethttp "net/http"

	"github.com/yekern/axon/http"
	"github.com/yekern/axon/router"
)

// BodyLimit rejects requests whose body exceeds maxBytes (server.max_body_bytes)
// with 413, before the handler reads the body (middleware.md §1). The body is
// also wrapped with http.MaxBytesReader so an oversized chunked body can never
// be read past the limit.
func BodyLimit(maxBytes int64, onTooLarge ...func(*router.Context) bool) router.MiddlewareFunc {
	return func(c *router.Context) {
		if maxBytes > 0 {
			if c.Request.ContentLength > maxBytes {
				if len(onTooLarge) > 0 && onTooLarge[0] != nil && !onTooLarge[0](c) {
					c.Abort()
					return
				}
				c.Fail(http.ErrPayloadTooLarge)
				c.Abort()
				return
			}
			c.Request.Body = nethttp.MaxBytesReader(c.Writer, c.Request.Body, maxBytes)
		}
		c.Next()
	}
}
