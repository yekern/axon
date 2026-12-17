package captcha

import (
	"context"
	"crypto/subtle"
	"fmt"
	"strings"
	"time"

	"github.com/mojocn/base64Captcha"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
)

// imageKeyPrefix namespaces image captcha answers in the shared cache.
const imageKeyPrefix = cache.KeyPrefixCaptchaImage

// imageCaptcha implements image mode with base64Captcha and a cache-backed
// store so the challenge lives in whatever backend [cache] selects.
type imageCaptcha struct {
	engine *base64Captcha.Captcha
	store  *cacheStore
}

// cacheStore adapts cache.CacheInterface to base64Captcha.Store. The answer is
// stored as a string and expires after the configured TTL; base64Captcha's
// Store interface has no context, so it uses context.Background().
type cacheStore struct {
	cache  cache.CacheInterface
	prefix string
	ttl    time.Duration
}

func (s *cacheStore) key(id string) string { return s.prefix + id }

func (s *cacheStore) Set(id string, value string) error {
	return s.cache.Set(context.Background(), s.key(id), value, s.ttl)
}

func (s *cacheStore) Get(id string, clear bool) string {
	ctx := context.Background()
	var res cache.ReadResult
	if clear {
		res = cache.FetchAndDelete(ctx, s.cache, s.key(id))
	} else {
		res = cache.Fetch(ctx, s.cache, s.key(id))
	}
	if res.Status != cache.ReadHit {
		// Miss, corrupt payloads and backend errors all fail closed as an
		// unavailable challenge.
		return ""
	}
	str, _ := res.Value.(string)
	return str
}

func (s *cacheStore) Verify(id, answer string, clear bool) bool {
	stored := s.Get(id, clear)
	return stored != "" && answersMatch(stored, answer)
}

func newImage(cfg config.CaptchaConfig, c cache.CacheInterface) (*imageCaptcha, error) {
	driver, err := imageDriver(cfg)
	if err != nil {
		return nil, err
	}
	store := &cacheStore{cache: c, prefix: imageKeyPrefix, ttl: challengeTTL(cfg)}
	return &imageCaptcha{
		engine: base64Captcha.NewCaptcha(driver, store),
		store:  store,
	}, nil
}

// imageDriver maps the configured image type to a base64Captcha driver.
func imageDriver(cfg config.CaptchaConfig) (base64Captcha.Driver, error) {
	height, width := cfg.Height, cfg.Width
	if height <= 0 {
		height = 40
	}
	if width <= 0 {
		width = 120
	}
	length := cfg.Length
	if length <= 0 {
		length = 4
	}
	switch strings.ToLower(strings.TrimSpace(cfg.Type)) {
	case "", "digit":
		return base64Captcha.NewDriverDigit(height, width, length, 0.7, 80), nil
	case "char":
		source := base64Captcha.TxtNumbers + base64Captcha.TxtAlphabet
		return base64Captcha.NewDriverString(height, width, 0, 0, length, source, nil, nil, nil), nil
	case "math":
		return base64Captcha.NewDriverMath(height, width, 0, 0, nil, nil, nil), nil
	case "audio":
		return base64Captcha.NewDriverAudio(length, "en"), nil
	default:
		return nil, fmt.Errorf("captcha: unsupported image type %q", cfg.Type)
	}
}

// SetCache replaces the cache backing generated image challenges.
func (c *imageCaptcha) SetCache(store cache.CacheInterface) {
	if c == nil || c.store == nil {
		return
	}
	c.store.cache = store
}

func (c *imageCaptcha) Generate(ctx context.Context) (string, Payload, error) {
	id, img, _, err := c.engine.Generate()
	if err != nil {
		return "", Payload{}, fmt.Errorf("captcha: generate image: %w", err)
	}
	return id, Payload{Mode: "image", Image: img}, nil
}

// Verify consumes the challenge atomically (GetAndDelete) and compares the
// answer case-insensitively after trimming, matching base64Captcha's semantics.
// Any attempt consumes the challenge, so a wrong guess cannot be retried.
func (c *imageCaptcha) Verify(ctx context.Context, id, answer string) bool {
	if id == "" {
		return false
	}
	res := cache.FetchAndDelete(ctx, c.store.cache, c.store.key(id))
	if res.Status != cache.ReadHit {
		return false
	}
	stored, ok := res.Value.(string)
	if !ok {
		return false
	}
	return answersMatch(stored, answer)
}

func answersMatch(stored, answer string) bool {
	a := strings.ToLower(strings.TrimSpace(stored))
	b := strings.ToLower(strings.TrimSpace(answer))
	if a == "" || b == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

var _ base64Captcha.Store = (*cacheStore)(nil)
var _ Captcha = (*imageCaptcha)(nil)
