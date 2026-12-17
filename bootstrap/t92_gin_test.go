package bootstrap

import (
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/yekern/axon"
)

func TestBeginServingGinModeConflictIsExplicit(t *testing.T) {
	prev := gin.Mode()
	t.Cleanup(func() { gin.SetMode(prev) })
	gin.SetMode(gin.TestMode)
	servingMu.Lock()
	clear(servingApps)
	servingMu.Unlock()
	t.Cleanup(func() {
		servingMu.Lock()
		clear(servingApps)
		servingMu.Unlock()
	})

	appA := axon.NewApplication("gin-a", "")
	appA.SetEnv("local")
	releaseA, err := beginServing(appA)
	if err != nil {
		t.Fatalf("beginServing A: %v", err)
	}
	defer releaseA()
	if gin.Mode() != gin.DebugMode {
		t.Fatalf("serving local app mode = %q, want debug", gin.Mode())
	}
	appB := axon.NewApplication("gin-b", "")
	appB.SetEnv("production")
	if releaseB, err := beginServing(appB); err == nil {
		releaseB()
		t.Fatal("serving production app alongside local app should fail")
	} else if !strings.Contains(err.Error(), "gin mode is process-global") {
		t.Fatalf("conflict error = %v", err)
	}
	if gin.Mode() != gin.DebugMode {
		t.Fatalf("rejected serving app mutated gin mode to %q", gin.Mode())
	}
	releaseA()
	releaseB, err := beginServing(appB)
	if err != nil {
		t.Fatalf("beginServing B after A stopped: %v", err)
	}
	releaseB()
	if gin.Mode() != gin.ReleaseMode {
		t.Fatalf("serving production app mode = %q, want release", gin.Mode())
	}
}
