package assemble

import (
	"fmt"
	"time"

	"github.com/yekern/axon/auth"
	"github.com/yekern/axon/filesystem"
)

func (a *Assembler) setupAuthFilesystem() error {
	cfg := a.cfg
	opts := a.opts
	app := a.app
	c := app.Cache()

	j := opts.JWT
	if j == nil && cfg.JWT.IsEnabled() {
		var err error
		j, err = auth.NewGuardRegistry(cfg.JWT, c)
		if err != nil {
			return fmt.Errorf("bootstrap: jwt: %w", err)
		}
	}
	if j != nil {
		app.SetJWT(j)
	}

	var authorizer auth.Authorizer = auth.NewRBACAuthorizer(c, nil, 0, 5*time.Minute)
	if opts.Authorizer != nil {
		authorizer = opts.Authorizer
	}
	app.SetAuthorizer(authorizer)

	var fs *filesystem.Filesystem
	if opts.Filesystem != nil {
		fs = opts.Filesystem
	} else {
		if err := filesystem.CheckProduction(cfg.Storage, cfg.App.Env); err != nil {
			return err
		}
		var err error
		fs, err = filesystem.New(cfg.Storage, cfg.App.URL, opts.FilesystemDrivers...)
		if err != nil {
			return fmt.Errorf("bootstrap: filesystem: %w", err)
		}
	}
	app.SetFilesystem(fs)
	return nil
}
