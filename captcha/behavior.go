package captcha

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/golang/freetype/truetype"
	"github.com/wenlng/go-captcha-assets/resources/fonts/fzshengsksjw"
	"github.com/wenlng/go-captcha-assets/resources/imagesv2"
	"github.com/wenlng/go-captcha-assets/resources/tiles"
	"github.com/wenlng/go-captcha/v2/click"
	"github.com/wenlng/go-captcha/v2/rotate"
	"github.com/wenlng/go-captcha/v2/slide"

	"github.com/yekern/axon/cache"
	"github.com/yekern/axon/config"
)

// behaviorKeyPrefix namespaces behavior captcha challenges in the shared cache.
const behaviorKeyPrefix = cache.KeyPrefixCaptchaBehavior

// behaviorAnswer is the server-side challenge record stored in the cache.
// Only the fields relevant to the configured behavior type are set.
type behaviorAnswer struct {
	X     int           `json:"x,omitempty"`     // slide/drag: target hole x
	Y     int           `json:"y,omitempty"`     // slide/drag: target hole y
	Dots  []behaviorDot `json:"dots,omitempty"`  // click: targets ordered by index
	Angle int           `json:"angle,omitempty"` // rotate: target rotation offset
}

type behaviorDot struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"w"`
	Height int `json:"h"`
}

// behaviorCaptcha implements behavior mode. One of slide/click/rotate is set
// according to behavior_type; slide covers both basic slide and drag-drop.
type behaviorCaptcha struct {
	kind      string
	cache     cache.CacheInterface
	ttl       time.Duration
	tolerance int
	slide     slide.Captcha
	click     click.Captcha
	rotate    rotate.Captcha
}

// Behavior assets are embedded in go-captcha-assets and decoded once, then
// shared read-only across captcha instances.
var (
	behaviorAssetsOnce sync.Once
	behaviorAssetsErr  error
	bgImages           []image.Image
	slideTiles         []*slide.GraphImage
	clickFonts         []*truetype.Font
)

func loadBehaviorAssets() error {
	behaviorAssetsOnce.Do(func() {
		imgs, err := imagesv2.GetImages()
		if err != nil {
			behaviorAssetsErr = fmt.Errorf("backgrounds: %w", err)
			return
		}
		bgImages = imgs

		gs, err := tiles.GetTiles()
		if err != nil {
			behaviorAssetsErr = fmt.Errorf("tiles: %w", err)
			return
		}
		for _, g := range gs {
			slideTiles = append(slideTiles, &slide.GraphImage{
				OverlayImage: g.OverlayImage,
				ShadowImage:  g.ShadowImage,
				MaskImage:    g.MaskImage,
			})
		}

		font, err := fzshengsksjw.GetFont()
		if err != nil {
			behaviorAssetsErr = fmt.Errorf("font: %w", err)
			return
		}
		clickFonts = []*truetype.Font{font}
	})
	return behaviorAssetsErr
}

func newBehavior(cfg config.CaptchaConfig, c cache.CacheInterface) (*behaviorCaptcha, error) {
	kind := strings.ToLower(strings.TrimSpace(cfg.BehaviorType))
	if kind == "" {
		kind = "slide"
	}
	if err := loadBehaviorAssets(); err != nil {
		return nil, fmt.Errorf("captcha: load behavior assets: %w", err)
	}
	b := &behaviorCaptcha{
		kind:      kind,
		cache:     c,
		ttl:       challengeTTL(cfg),
		tolerance: cfg.Tolerance,
	}
	if b.tolerance <= 0 {
		b.tolerance = 5
	}
	switch kind {
	case "slide", "drag":
		builder := slide.NewBuilder(slide.WithEnableGraphVerticalRandom(true))
		builder.SetResources(
			slide.WithBackgrounds(bgImages),
			slide.WithGraphImages(slideTiles),
		)
		if kind == "drag" {
			b.slide = builder.MakeDragDrop()
		} else {
			b.slide = builder.Make()
		}
	case "click":
		builder := click.NewBuilder()
		builder.SetResources(
			click.WithBackgrounds(bgImages),
			click.WithFonts(clickFonts),
		)
		b.click = builder.Make()
	case "rotate":
		builder := rotate.NewBuilder()
		builder.SetResources(rotate.WithImages(bgImages))
		b.rotate = builder.Make()
	default:
		return nil, fmt.Errorf("captcha: unsupported behavior_type %q", cfg.BehaviorType)
	}
	return b, nil
}

// SetCache replaces the cache backing generated behavior challenges.
func (c *behaviorCaptcha) SetCache(store cache.CacheInterface) {
	if c == nil {
		return
	}
	c.cache = store
}

func (c *behaviorCaptcha) Generate(ctx context.Context) (string, Payload, error) {
	id, err := newCaptchaID()
	if err != nil {
		return "", Payload{}, fmt.Errorf("captcha: generate id: %w", err)
	}

	var payload Payload
	var ans behaviorAnswer
	switch c.kind {
	case "slide", "drag":
		data, err := c.slide.Generate()
		if err != nil {
			return "", Payload{}, fmt.Errorf("captcha: generate %s: %w", c.kind, err)
		}
		block := data.GetData()
		if block == nil {
			return "", Payload{}, fmt.Errorf("captcha: generate %s: empty data", c.kind)
		}
		bg, err := data.GetMasterImage().ToBase64()
		if err != nil {
			return "", Payload{}, fmt.Errorf("captcha: %s master image: %w", c.kind, err)
		}
		tile, err := data.GetTileImage().ToBase64()
		if err != nil {
			return "", Payload{}, fmt.Errorf("captcha: %s tile image: %w", c.kind, err)
		}
		payload = Payload{Mode: "behavior", Background: bg, Puzzle: tile}
		ans = behaviorAnswer{X: block.X, Y: block.Y}
	case "click":
		data, err := c.click.Generate()
		if err != nil {
			return "", Payload{}, fmt.Errorf("captcha: generate click: %w", err)
		}
		dots := data.GetData()
		if len(dots) == 0 {
			return "", Payload{}, fmt.Errorf("captcha: generate click: empty dots")
		}
		bg, err := data.GetMasterImage().ToBase64()
		if err != nil {
			return "", Payload{}, fmt.Errorf("captcha: click master image: %w", err)
		}
		thumb, err := data.GetThumbImage().ToBase64()
		if err != nil {
			return "", Payload{}, fmt.Errorf("captcha: click thumb image: %w", err)
		}
		payload = Payload{Mode: "behavior", Background: bg, Thumb: thumb}
		ans = behaviorAnswer{Dots: make([]behaviorDot, len(dots))}
		for i := 0; i < len(dots); i++ {
			d := dots[i]
			if d == nil {
				return "", Payload{}, fmt.Errorf("captcha: generate click: missing dot %d", i)
			}
			ans.Dots[i] = behaviorDot{X: d.X, Y: d.Y, Width: d.Width, Height: d.Height}
		}
	case "rotate":
		data, err := c.rotate.Generate()
		if err != nil {
			return "", Payload{}, fmt.Errorf("captcha: generate rotate: %w", err)
		}
		block := data.GetData()
		if block == nil {
			return "", Payload{}, fmt.Errorf("captcha: generate rotate: empty data")
		}
		bg, err := data.GetMasterImage().ToBase64()
		if err != nil {
			return "", Payload{}, fmt.Errorf("captcha: rotate master image: %w", err)
		}
		thumb, err := data.GetThumbImage().ToBase64()
		if err != nil {
			return "", Payload{}, fmt.Errorf("captcha: rotate thumb image: %w", err)
		}
		payload = Payload{Mode: "behavior", Background: bg, Thumb: thumb}
		ans = behaviorAnswer{Angle: block.Angle}
	default:
		return "", Payload{}, fmt.Errorf("captcha: unsupported behavior_type %q", c.kind)
	}

	raw, err := json.Marshal(ans)
	if err != nil {
		return "", Payload{}, fmt.Errorf("captcha: encode answer: %w", err)
	}
	if err := c.cache.Set(ctx, behaviorKeyPrefix+id, string(raw), c.ttl); err != nil {
		return "", Payload{}, fmt.Errorf("captcha: store answer: %w", err)
	}
	return id, payload, nil
}

// Verify consumes the challenge atomically (GetAndDelete) and validates the
// client's answer within tolerance. Any attempt consumes the challenge.
func (c *behaviorCaptcha) Verify(ctx context.Context, id, answer string) bool {
	if id == "" {
		return false
	}
	res := cache.FetchAndDelete(ctx, c.cache, behaviorKeyPrefix+id)
	if res.Status != cache.ReadHit {
		return false
	}
	raw, ok := res.Value.(string)
	if !ok {
		return false
	}
	var ans behaviorAnswer
	if err := json.Unmarshal([]byte(raw), &ans); err != nil {
		return false
	}

	switch c.kind {
	case "slide", "drag":
		x, y, hasY, ok := parsePoint(answer)
		if !ok {
			return false
		}
		if !hasY {
			// A bare x is enough for the horizontal slide; drag needs both.
			if c.kind != "slide" {
				return false
			}
			y = ans.Y
		}
		return slide.Validate(x, y, ans.X, ans.Y, c.tolerance)
	case "click":
		return verifyClick(ans.Dots, answer, c.tolerance)
	case "rotate":
		angle, err := strconv.Atoi(strings.TrimSpace(answer))
		if err != nil {
			return false
		}
		return rotate.Validate(angle, ans.Angle, c.tolerance)
	}
	return false
}

// parsePoint parses "x,y" or a bare "x" (hasY false).
func parsePoint(answer string) (x, y int, hasY, ok bool) {
	parts := strings.Split(strings.TrimSpace(answer), ",")
	if len(parts) < 1 || len(parts) > 2 {
		return 0, 0, false, false
	}
	x, err := strconv.Atoi(strings.TrimSpace(parts[0]))
	if err != nil {
		return 0, 0, false, false
	}
	if len(parts) == 1 {
		return x, 0, false, true
	}
	y, err = strconv.Atoi(strings.TrimSpace(parts[1]))
	if err != nil {
		return 0, 0, false, false
	}
	return x, y, true, true
}

// verifyClick validates "x0,y0,x1,y1,..." against the ordered click targets.
func verifyClick(dots []behaviorDot, answer string, tolerance int) bool {
	parts := strings.Split(strings.TrimSpace(answer), ",")
	if len(dots) == 0 || len(parts) != len(dots)*2 {
		return false
	}
	for i, dot := range dots {
		x, err := strconv.Atoi(strings.TrimSpace(parts[i*2]))
		if err != nil {
			return false
		}
		y, err := strconv.Atoi(strings.TrimSpace(parts[i*2+1]))
		if err != nil {
			return false
		}
		if !click.Validate(x, y, dot.X, dot.Y, dot.Width, dot.Height, tolerance) {
			return false
		}
	}
	return true
}

func newCaptchaID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
