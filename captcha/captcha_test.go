package captcha

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	goredis "github.com/redis/go-redis/v9"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
)

func newMemoryCache(t *testing.T) cache.CacheInterface {
	t.Helper()
	c, err := cache.New(config.CacheConfig{Driver: "memory", DefaultTTL: time.Minute}, nil)
	if err != nil {
		t.Fatalf("cache.New: %v", err)
	}
	return c
}

func newRedisCache(t *testing.T) cache.CacheInterface {
	t.Helper()
	mr := miniredis.RunT(t)
	client := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	c, err := cache.New(config.CacheConfig{Driver: "redis", DefaultTTL: time.Minute}, client)
	if err != nil {
		t.Fatalf("cache.New: %v", err)
	}
	return c
}

func imageConfig(typ string) config.CaptchaConfig {
	return config.CaptchaConfig{
		Mode:   "image",
		Type:   typ,
		Length: 4,
		Width:  120,
		Height: 40,
		TTL:    120,
	}
}

func answerOf(t *testing.T, c cache.CacheInterface, id string) string {
	t.Helper()
	v, ok := c.Get(context.Background(), imageKeyPrefix+id)
	if !ok {
		t.Fatalf("answer for %q not stored in cache", id)
	}
	s, ok := v.(string)
	if !ok {
		t.Fatalf("stored answer is %T, want string", v)
	}
	return s
}

func TestImage(t *testing.T) {
	c := newMemoryCache(t)
	for _, typ := range []string{"digit", "char", "math", "audio"} {
		t.Run(typ, func(t *testing.T) {
			cp, err := New(imageConfig(typ), c)
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			id, p, err := cp.Generate(context.Background())
			if err != nil {
				t.Fatalf("Generate: %v", err)
			}
			if id == "" {
				t.Fatal("empty id")
			}
			if p.Mode != "image" {
				t.Fatalf("mode = %q, want image", p.Mode)
			}
			if !strings.HasPrefix(p.Image, "data:") || !strings.Contains(p.Image, ";base64,") {
				t.Fatalf("image payload is not a base64 data URI: %.80q", p.Image)
			}
			answerOf(t, c, id)
		})
	}
}

func TestVerify(t *testing.T) {
	ctx := context.Background()
	c := newMemoryCache(t)
	cp, err := New(imageConfig("digit"), c)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	id, _, err := cp.Generate(ctx)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if !cp.Verify(ctx, id, answerOf(t, c, id)) {
		t.Fatal("correct answer rejected")
	}

	// char answers are case-insensitive and trimmed (base64Captcha semantics).
	cc := newMemoryCache(t)
	ccp, err := New(imageConfig("char"), cc)
	if err != nil {
		t.Fatalf("New char: %v", err)
	}
	id2, _, err := ccp.Generate(ctx)
	if err != nil {
		t.Fatalf("Generate char: %v", err)
	}
	answer := answerOf(t, cc, id2)
	if !ccp.Verify(ctx, id2, " "+strings.ToUpper(answer)+" ") {
		t.Fatalf("normalized answer rejected (%q)", answer)
	}

	if cp.Verify(ctx, "no-such-id", "1234") {
		t.Fatal("unknown id accepted")
	}
}

func TestOneTime(t *testing.T) {
	ctx := context.Background()
	c := newMemoryCache(t)
	cp, err := New(imageConfig("digit"), c)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// A correct answer works once; replaying the same challenge fails.
	id, _, err := cp.Generate(ctx)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	answer := answerOf(t, c, id)
	if !cp.Verify(ctx, id, answer) {
		t.Fatal("first verify failed")
	}
	if cp.Verify(ctx, id, answer) {
		t.Fatal("replayed challenge accepted")
	}

	// A wrong attempt consumes the challenge too.
	id2, _, err := cp.Generate(ctx)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	answer2 := answerOf(t, c, id2)
	if cp.Verify(ctx, id2, "wrong-answer") {
		t.Fatal("wrong answer accepted")
	}
	if cp.Verify(ctx, id2, answer2) {
		t.Fatal("challenge was not consumed by the wrong attempt")
	}

	// An empty answer is still an attempt: it consumes the challenge too.
	id3, _, err := cp.Generate(ctx)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	answer3 := answerOf(t, c, id3)
	if cp.Verify(ctx, id3, "") {
		t.Fatal("empty answer accepted")
	}
	if cp.Verify(ctx, id3, answer3) {
		t.Fatal("challenge was not consumed by the empty answer")
	}
}

func TestAtomic(t *testing.T) {
	backends := map[string]func(t *testing.T) cache.CacheInterface{
		"memory": newMemoryCache,
		"redis":  newRedisCache,
	}
	for name, mk := range backends {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			c := mk(t)
			cp, err := New(imageConfig("digit"), c)
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			id, _, err := cp.Generate(ctx)
			if err != nil {
				t.Fatalf("Generate: %v", err)
			}
			answer := answerOf(t, c, id)

			const n = 16
			var wins atomic.Int32
			var wg sync.WaitGroup
			start := make(chan struct{})
			for i := 0; i < n; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					if cp.Verify(ctx, id, answer) {
						wins.Add(1)
					}
				}()
			}
			close(start)
			wg.Wait()
			if wins.Load() != 1 {
				t.Fatalf("concurrent verify winners = %d, want 1", wins.Load())
			}
		})
	}
}

func TestNewErrors(t *testing.T) {
	if _, err := New(config.CaptchaConfig{Mode: "image"}, nil); err == nil {
		t.Fatal("nil cache should error")
	}
	if _, err := New(config.CaptchaConfig{Mode: "nope"}, newMemoryCache(t)); err == nil {
		t.Fatal("unsupported mode should error")
	}
	if _, err := New(config.CaptchaConfig{Mode: "image", Type: "nope"}, newMemoryCache(t)); err == nil {
		t.Fatal("unsupported image type should error")
	}
	if _, err := New(config.CaptchaConfig{Mode: "behavior"}, newMemoryCache(t)); err != nil {
		t.Fatalf("behavior mode (default slide) should work: %v", err)
	}
	if _, err := New(config.CaptchaConfig{Mode: "behavior", BehaviorType: "nope"}, newMemoryCache(t)); err == nil {
		t.Fatal("unsupported behavior_type should error")
	}
}
