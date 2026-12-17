package assemble

import (
	"errors"
	"fmt"

	"github.com/yekern/axon/cookie"
	"github.com/yekern/axon/crypt"
)

func (a *Assembler) setupCipherCookie() error {
	cfg := a.cfg
	opts := a.opts
	app := a.app

	// cipher (app.key): the one required key. Missing → fail startup, no
	// half-boot (crypt.md §2); Options.Cipher may inject one at construction.
	var cipher *crypt.Cipher
	if opts.Cipher != nil {
		cipher = opts.Cipher
	} else {
		if cfg.App.Key == "" {
			return errors.New("bootstrap: app.key is required (run key:generate, or set AXON_APP_KEY)")
		}
		var err error
		cipher, err = crypt.NewCipherFromConfig(cfg.App.Key, cfg.App.PreviousKey, cfg.App.PreviousKeys)
		if err != nil {
			return fmt.Errorf("bootstrap: crypt: %w", err)
		}
	}
	prevCipher := crypt.Default()
	crypt.SetDefault(cipher)
	app.SetCipher(cipher)
	app.OnClose(func() {
		// Only restore if this application's cipher still owns the default;
		// a later application's cipher must not be clobbered. A previously
		// active Application that already closed has released its cipher, so
		// never restore a stale closed Application cipher as the default.
		target := prevCipher
		if target != nil && !crypt.CipherRegistered(target) {
			target = nil
		}
		crypt.CompareAndSwapDefault(cipher, target)
	})
	cookieMgr := opts.Cookie
	if cookieMgr == nil {
		cookieMgr = cookie.New(cfg.Cookie, cipher)
	}
	app.SetCookie(cookieMgr)
	return nil
}
