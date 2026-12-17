package runtime

import (
	"fmt"
	"sync"

	"github.com/gin-gonic/gin"

	"github.com/yekern/axon"
)

var (
	servingMu   sync.RWMutex
	servingApps = make(map[*axon.Application]string)
)

func modeForEnv(env string) string {
	if env == "production" {
		return gin.ReleaseMode
	}
	return gin.DebugMode
}

// BeginServing reserves the process-global Gin mode for app while its HTTP
// server is running. Two concurrently serving Applications with incompatible
// env classes are rejected without mutating the current Gin mode.
func BeginServing(app *axon.Application) (func(), error) {
	mode := modeForEnv(app.Env())
	servingMu.Lock()
	for other, otherMode := range servingApps {
		if other == app || other.Closed() {
			delete(servingApps, other)
			continue
		}
		if otherMode != mode {
			servingMu.Unlock()
			return nil, fmt.Errorf("bootstrap: gin mode is process-global; cannot serve %q (mode=%s) while active application %q (mode=%s) is serving",
				app.Name(), mode, other.Name(), otherMode)
		}
	}
	servingApps[app] = mode
	servingMu.Unlock()
	gin.SetMode(mode)
	return func() {
		servingMu.Lock()
		delete(servingApps, app)
		servingMu.Unlock()
	}, nil
}
