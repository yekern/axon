package assemble

import (
	"errors"
	"fmt"

	"github.com/yekern/axon"
	bootoptions "github.com/yekern/axon/bootstrap/options"
	"github.com/yekern/axon/config"
	"github.com/yekern/axon/cookie"
	"github.com/yekern/axon/crypt"
)

// resolveCipher returns the configured cipher: Options.Cipher wins, otherwise
// cfg.App.Key plus previous keys is parsed. A missing app.key returns (nil, nil)
// so callers can decide whether it is required (full profile) or optional
// (minimal profile). A configured but malformed key returns an error.
func resolveCipher(cfg *config.Config, opts bootoptions.Options) (*crypt.Cipher, error) {
	if opts.Cipher != nil {
		return opts.Cipher, nil
	}
	if cfg == nil || cfg.App.Key == "" {
		return nil, nil
	}
	cipher, err := crypt.NewCipherFromConfig(cfg.App.Key, cfg.App.PreviousKey, cfg.App.PreviousKeys)
	if err != nil {
		return nil, fmt.Errorf("bootstrap: crypt: %w", err)
	}
	return cipher, nil
}

// installCipher installs the cipher into the Application/crypt scope and the
// compatibility default, with an owner-checked close hook so an Application's
// cipher is never restored over a newer one or after it was already released.
func installCipher(app *axon.Application, cipher *crypt.Cipher) error {
	if cipher == nil {
		return nil
	}
	prevCipher := crypt.Default()
	crypt.SetDefault(cipher)
	if err := app.SetCipher(cipher); err != nil {
		crypt.CompareAndSwapDefault(cipher, prevCipher)
		return err
	}
	app.OnClose(func() {
		target := prevCipher
		if target != nil && !crypt.CipherRegistered(target) {
			target = nil
		}
		crypt.CompareAndSwapDefault(cipher, target)
	})
	return nil
}

func (a *Assembler) setupCipherCookie() error {
	cfg := a.cfg
	opts := a.opts
	app := a.app

	// cipher (app.key): the one required key. Missing → fail startup, no
	// half-boot (crypt.md §2); Options.Cipher may inject one at construction.
	cipher, err := resolveCipher(cfg, opts)
	if err != nil {
		return err
	}
	if cipher == nil {
		return errors.New("bootstrap: app.key is required (run key:generate, or set APP_KEY; legacy configs use AXON_APP_KEY)")
	}
	if err := installCipher(app, cipher); err != nil {
		return err
	}
	cookieMgr := opts.Cookie
	if cookieMgr == nil {
		cookieMgr = cookie.New(cfg.Cookie, cipher)
	}
	app.SetCookie(cookieMgr)
	return nil
}
