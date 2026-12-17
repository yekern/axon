// Command minimal is a minimal HTTP API example using only the core Axon
// runtime (config + logger + gin). It deliberately avoids Redis, JWT, i18n,
// SQL drivers and cloud SDKs.
package main

import (
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/yekern/axon/minimal"
)

func main() {
	err := minimal.Run(minimal.Options{
		Name: "axon-minimal-example",
		Register: func(e *gin.Engine) error {
			e.GET("/api/ping", func(c *gin.Context) {
				c.JSON(http.StatusOK, gin.H{"message": "pong"})
			})
			return nil
		},
	})
	if err != nil {
		panic(fmt.Sprintf("minimal example: %v", err))
	}
}
