package captcha

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
)

func behaviorConfig(kind string, tolerance int) config.CaptchaConfig {
	return config.CaptchaConfig{
		Mode:         "behavior",
		BehaviorType: kind,
		Tolerance:    tolerance,
		TTL:          120,
	}
}

func behaviorAnswerOf(t *testing.T, c cache.CacheInterface, id string) behaviorAnswer {
	t.Helper()
	v, ok := c.Get(context.Background(), behaviorKeyPrefix+id)
	if !ok {
		t.Fatalf("answer for %q not stored in cache", id)
	}
	raw, ok := v.(string)
	if !ok {
		t.Fatalf("stored answer is %T, want string", v)
	}
	var ans behaviorAnswer
	if err := json.Unmarshal([]byte(raw), &ans); err != nil {
		t.Fatalf("answer JSON: %v", err)
	}
	return ans
}

func mustGenerate(t *testing.T, cp Captcha) (string, Payload) {
	t.Helper()
	id, p, err := cp.Generate(context.Background())
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if id == "" {
		t.Fatal("empty id")
	}
	if p.Mode != "behavior" {
		t.Fatalf("mode = %q, want behavior", p.Mode)
	}
	return id, p
}

func TestBehaviorSlide(t *testing.T) {
	ctx := context.Background()
	c := newMemoryCache(t)
	cp, err := New(behaviorConfig("slide", 5), c)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	id, p := mustGenerate(t, cp)
	if !strings.HasPrefix(p.Background, "data:image/") || !strings.Contains(p.Background, ";base64,") {
		t.Fatalf("background is not a base64 data URI: %.60q", p.Background)
	}
	if !strings.HasPrefix(p.Puzzle, "data:image/") || !strings.Contains(p.Puzzle, ";base64,") {
		t.Fatalf("puzzle is not a base64 data URI: %.60q", p.Puzzle)
	}
	ans := behaviorAnswerOf(t, c, id)
	if !cp.Verify(ctx, id, fmt.Sprintf("%d,%d", ans.X+3, ans.Y-2)) {
		t.Fatalf("within-tolerance answer rejected (target %d,%d)", ans.X, ans.Y)
	}

	id2, _ := mustGenerate(t, cp)
	ans2 := behaviorAnswerOf(t, c, id2)
	if cp.Verify(ctx, id2, fmt.Sprintf("%d,%d", ans2.X+1000, ans2.Y+1000)) {
		t.Fatal("out-of-tolerance answer accepted")
	}
}

func TestBehaviorDrag(t *testing.T) {
	ctx := context.Background()
	c := newMemoryCache(t)
	cp, err := New(behaviorConfig("drag", 5), c)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	id, p := mustGenerate(t, cp)
	if p.Background == "" || p.Puzzle == "" {
		t.Fatalf("drag payload missing images: %+v", p)
	}
	ans := behaviorAnswerOf(t, c, id)
	if !cp.Verify(ctx, id, fmt.Sprintf("%d,%d", ans.X-4, ans.Y+4)) {
		t.Fatalf("within-tolerance drag answer rejected (target %d,%d)", ans.X, ans.Y)
	}

	// Drag moves in 2D: a bare x (no y) must be rejected.
	id2, _ := mustGenerate(t, cp)
	ans2 := behaviorAnswerOf(t, c, id2)
	if cp.Verify(ctx, id2, strconv.Itoa(ans2.X)) {
		t.Fatal("bare-x answer accepted for drag")
	}
}

func TestBehaviorClick(t *testing.T) {
	ctx := context.Background()
	c := newMemoryCache(t)
	cp, err := New(behaviorConfig("click", 5), c)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	id, p := mustGenerate(t, cp)
	if p.Background == "" || p.Thumb == "" {
		t.Fatalf("click payload missing images: %+v", p)
	}
	ans := behaviorAnswerOf(t, c, id)
	if len(ans.Dots) == 0 {
		t.Fatal("click answer has no dots")
	}
	parts := make([]string, 0, len(ans.Dots)*2)
	for _, d := range ans.Dots {
		parts = append(parts, strconv.Itoa(d.X+d.Width/2), strconv.Itoa(d.Y+d.Height/2))
	}
	if !cp.Verify(ctx, id, strings.Join(parts, ",")) {
		t.Fatalf("within-area clicks rejected (%v)", parts)
	}

	// Wrong coordinate count is rejected.
	id2, _ := mustGenerate(t, cp)
	ans2 := behaviorAnswerOf(t, c, id2)
	parts2 := make([]string, 0, len(ans2.Dots)*2)
	for _, d := range ans2.Dots {
		parts2 = append(parts2, strconv.Itoa(d.X+d.Width/2), strconv.Itoa(d.Y+d.Height/2))
	}
	if len(parts2) > 2 {
		if cp.Verify(ctx, id2, strings.Join(parts2[:len(parts2)-2], ",")) {
			t.Fatal("missing click coordinates accepted")
		}
	}
}

func TestBehaviorRotate(t *testing.T) {
	ctx := context.Background()
	c := newMemoryCache(t)
	cp, err := New(behaviorConfig("rotate", 5), c)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	id, p := mustGenerate(t, cp)
	if p.Background == "" || p.Thumb == "" {
		t.Fatalf("rotate payload missing images: %+v", p)
	}
	ans := behaviorAnswerOf(t, c, id)
	// rotate.Validate checks angle+target in [360-tolerance, 360+tolerance].
	if !cp.Verify(ctx, id, strconv.Itoa(360-ans.Angle)) {
		t.Fatalf("correct rotation rejected (target angle %d)", ans.Angle)
	}

	id2, _ := mustGenerate(t, cp)
	ans2 := behaviorAnswerOf(t, c, id2)
	if cp.Verify(ctx, id2, strconv.Itoa(360-ans2.Angle+120)) {
		t.Fatal("wrong rotation accepted")
	}
}

func TestBehaviorVerify(t *testing.T) {
	ctx := context.Background()
	c := newMemoryCache(t)
	cp, err := New(behaviorConfig("slide", 5), c)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// One-time: success consumes the challenge, replay fails.
	id, _ := mustGenerate(t, cp)
	ans := behaviorAnswerOf(t, c, id)
	answer := fmt.Sprintf("%d,%d", ans.X, ans.Y)
	if !cp.Verify(ctx, id, answer) {
		t.Fatal("correct answer rejected")
	}
	if cp.Verify(ctx, id, answer) {
		t.Fatal("replayed challenge accepted")
	}

	// A wrong attempt consumes the challenge too.
	id2, _ := mustGenerate(t, cp)
	ans2 := behaviorAnswerOf(t, c, id2)
	if cp.Verify(ctx, id2, fmt.Sprintf("%d,%d", ans2.X+1000, ans2.Y+1000)) {
		t.Fatal("wrong answer accepted")
	}
	if cp.Verify(ctx, id2, fmt.Sprintf("%d,%d", ans2.X, ans2.Y)) {
		t.Fatal("challenge was not consumed by the wrong attempt")
	}

	// Horizontal slide accepts a bare x; a wrong y still fails.
	id3, _ := mustGenerate(t, cp)
	ans3 := behaviorAnswerOf(t, c, id3)
	if !cp.Verify(ctx, id3, strconv.Itoa(ans3.X+2)) {
		t.Fatal("bare-x slide answer rejected")
	}
	id4, _ := mustGenerate(t, cp)
	ans4 := behaviorAnswerOf(t, c, id4)
	if cp.Verify(ctx, id4, fmt.Sprintf("%d,%d", ans4.X, ans4.Y+100)) {
		t.Fatal("slide answer with wrong y accepted")
	}

	// Tolerance is enforced: x+3 is outside tolerance 2.
	strict, err := New(behaviorConfig("slide", 2), c)
	if err != nil {
		t.Fatalf("New strict: %v", err)
	}
	id5, _ := mustGenerate(t, strict)
	ans5 := behaviorAnswerOf(t, c, id5)
	if strict.Verify(ctx, id5, fmt.Sprintf("%d,%d", ans5.X+3, ans5.Y)) {
		t.Fatal("answer outside tolerance accepted")
	}

	// Unknown id / malformed answers.
	if cp.Verify(ctx, "no-such-id", "1,2") {
		t.Fatal("unknown id accepted")
	}
	id6, _ := mustGenerate(t, cp)
	if cp.Verify(ctx, id6, "not-a-coordinate") {
		t.Fatal("malformed answer accepted")
	}

	// An empty answer is still an attempt: it consumes the challenge.
	id7, _ := mustGenerate(t, cp)
	ans7 := behaviorAnswerOf(t, c, id7)
	if cp.Verify(ctx, id7, "") {
		t.Fatal("empty answer accepted")
	}
	if cp.Verify(ctx, id7, fmt.Sprintf("%d,%d", ans7.X, ans7.Y)) {
		t.Fatal("challenge was not consumed by the empty answer")
	}
}
