package captcha

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	goredis "github.com/redis/go-redis/v9"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
)

func TestImageTTLExpiry(t *testing.T) {
	mr := miniredis.RunT(t)
	client := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	c, err := cache.New(config.CacheConfig{Driver: "redis", DefaultTTL: time.Minute}, client)
	if err != nil {
		t.Fatal(err)
	}
	cfg := imageConfig("digit")
	cfg.TTL = 1
	cp, err := New(cfg, c)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	id, _, err := cp.Generate(ctx)
	if err != nil {
		t.Fatal(err)
	}
	answer := answerOf(t, c, id)
	mr.FastForward(2 * time.Second)
	if cp.Verify(ctx, id, answer) {
		t.Fatal("expired captcha verified successfully")
	}
}
