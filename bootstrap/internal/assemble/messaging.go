package assemble

import (
	"fmt"
	htmltemplate "html/template"
	"os"

	"github.com/yekern/axon/captcha"
	"github.com/yekern/axon/i18n"
	"github.com/yekern/axon/mail"
	"github.com/yekern/axon/middleware"
	"github.com/yekern/axon/router"
	"github.com/yekern/axon/session"
	"github.com/yekern/axon/sms"
	"github.com/yekern/axon/validate"
	"github.com/yekern/axon/view"
	"github.com/yekern/axon/vite"
)

func (a *Assembler) setupMessaging() error {
	cfg := a.cfg
	opts := a.opts
	app := a.app
	c := app.Cache()

	// i18n (locale files; missing/malformed → startup failure).
	m := opts.I18n
	if m == nil && cfg.I18n.IsEnabled() {
		var err error
		m, err = i18n.New(cfg.I18n)
		if err != nil {
			return err
		}
	}
	app.SetI18n(m)

	// validator (struct-tag validation with i18n-backed messages).
	validator := opts.Validator
	if validator == nil {
		validator = validate.New(m)
	}
	app.SetValidator(validator)

	// captcha (image mode; answers live in the configured cache backend).
	captchaSvc := opts.Captcha
	if captchaSvc == nil {
		var err error
		captchaSvc, err = captcha.New(cfg.Captcha, c)
		if err != nil {
			return fmt.Errorf("bootstrap: captcha: %w", err)
		}
	}
	app.SetCaptcha(captchaSvc)

	// sms (log driver for local development; cloud vendors are injected via
	// Options.SmsDrivers in T21).
	smsSender := opts.SMS
	if smsSender == nil {
		var err error
		smsSender, err = sms.New(&cfg.Sms, opts.SmsDrivers...)
		if err != nil {
			return fmt.Errorf("bootstrap: sms: %w", err)
		}
	}
	app.SetSMS(smsSender)

	// mail (log driver for local development; smtp and cloud vendors are
	// injected via Options.MailDrivers).
	mailer := opts.Mailer
	if mailer == nil {
		var err error
		mailer, err = mail.New(&cfg.Mail, opts.MailDrivers...)
		if err != nil {
			return fmt.Errorf("bootstrap: mail: %w", err)
		}
	}
	app.SetMailer(mailer)

	// Rate limiting (T27): ip-keyed runs in the global slot before
	// Session/CSRF (and before provider middleware), so rejected CSRF/auth
	// floods are still throttled and throttled requests do not create sessions.
	// user/ip+user run the identity dimension post-auth, while CheckFallback
	// covers pre-auth rejections (CSRF/413/permissions) in the anonymous IP
	// bucket; authenticated requests are never double-counted.
	var userLimiter *middleware.RateLimiter
	if cfg.RateLimit.Enabled {
		switch cfg.RateLimit.KeyBy {
		case "user", "ip+user":
			var err error
			userLimiter, err = middleware.NewRateLimiter(cfg.RateLimit, app.Redis())
			if err != nil {
				return fmt.Errorf("bootstrap: rate limit: %w", err)
			}
			a.defaults.UserLimiter = userLimiter
			if r := app.Router(); r != nil {
				r.SetPayloadTooLargeHook(userLimiter.CheckFallback)
			}
		default:
			rl, err := middleware.NewRateLimiter(cfg.RateLimit, app.Redis())
			if err != nil {
				return fmt.Errorf("bootstrap: rate limit: %w", err)
			}
			if r := app.Router(); r != nil {
				r.Use(rl.Middleware())
				r.SetPayloadTooLargeHook(rl.Check)
			}
		}
	}

	// session (server-side, values stored in the configured cache backend).
	sessionMgr := opts.Session
	if sessionMgr == nil {
		sessionMgr = session.New(c, cfg.Session)
	}
	app.SetSession(sessionMgr)
	if r := app.Router(); r != nil {
		// Fixed middleware order (middleware.md §1): Session (#7) before CSRF (#8);
		// MethodOverride (#9) rewrites _method before gin matches the route.
		r.UseBeforeRouting(middleware.MethodOverride())
		r.Use(middleware.SessionProvider(func() *session.Manager { return app.Session() }))
		var csrfFailure []func(*router.Context) bool
		if userLimiter != nil {
			csrfFailure = append(csrfFailure, userLimiter.CheckFallback)
		}
		r.Use(middleware.CSRF(cfg.Csrf, csrfFailure...))
	}

	// view renderer (server-side html/template; optional when the directory
	// does not exist, e.g. API-only apps). Bootstrap injects the request-bound
	// template context through Context.Render.
	if opts.View != nil {
		app.SetView(opts.View)
	} else if cfg.View.Dir != "" {
		if _, err := os.Stat(cfg.View.Dir); err == nil {
			var viewFuncs htmltemplate.FuncMap
			if cfg.Vite.Enabled {
				viewFuncs = view.ViteFuncs(vite.New(cfg.Vite))
			}
			renderer, err := view.New(cfg.View.Dir, viewFuncs)
			if err != nil {
				return fmt.Errorf("bootstrap: view: %w", err)
			}
			app.SetView(renderer)
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("bootstrap: view dir: %w", err)
		}
	}
	return nil
}
