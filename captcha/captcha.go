// Package captcha provides one-time human verification challenges behind a
// single interface: image mode via base64Captcha and (T19b) behavior mode via
// go-captcha, both backed by the framework cache (captcha.md).
package captcha

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
)

// Payload is the challenge data returned to the client.
type Payload struct {
	Mode       string // image | behavior
	Image      string // image: base64 (data URI) captcha image
	Background string // behavior: main image base64
	Puzzle     string // behavior: puzzle piece base64
	Thumb      string // behavior: thumbnail base64
}

// Captcha issues a one-time challenge (Generate) and consumes it atomically on
// Verify (CacheInterface.GetAndDelete), so a correct answer cannot be replayed
// and concurrent attempts race on a single winner.
type Captcha interface {
	Generate(ctx context.Context) (id string, p Payload, err error)
	Verify(ctx context.Context, id string, answer string) bool
}

// New builds the configured mode: image (base64Captcha) or behavior
// (go-captcha slide/drag/click/rotate).
func New(cfg config.CaptchaConfig, c cache.CacheInterface) (Captcha, error) {
	if c == nil {
		return nil, errors.New("captcha: cache is required")
	}
	switch strings.ToLower(strings.TrimSpace(cfg.Mode)) {
	case "", "image":
		return newImage(cfg, c)
	case "behavior":
		return newBehavior(cfg, c)
	default:
		return nil, fmt.Errorf("captcha: unsupported mode %q", cfg.Mode)
	}
}

// challengeTTL returns captcha.ttl in duration, defaulting to 120s.
func challengeTTL(cfg config.CaptchaConfig) time.Duration {
	ttl := time.Duration(cfg.TTL) * time.Second
	if ttl <= 0 {
		ttl = 120 * time.Second
	}
	return ttl
}
