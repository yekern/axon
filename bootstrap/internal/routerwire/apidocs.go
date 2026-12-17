package routerwire

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"go.uber.org/zap"

	"github.com/yekern/axon"
	"github.com/yekern/axon/apidoc"
	axonhttp "github.com/yekern/axon/http"
	"github.com/yekern/axon/router"
)

// BuildAPIDoc generates the OpenAPI document from the Application's routes and
// config.
func BuildAPIDoc(app *axon.Application) (*apidoc.Document, error) {
	if app == nil {
		return nil, errors.New("bootstrap: nil application")
	}
	cfg := app.Config()
	if cfg == nil {
		return nil, errors.New("bootstrap: application config unavailable")
	}
	title := strings.TrimSpace(cfg.APIDocs.Title)
	if title == "" {
		title = app.Name() + " API"
	}
	return apidoc.Generate(app.Router().Routes(), apidoc.Options{
		Title:       title,
		Version:     app.Version(),
		Description: cfg.APIDocs.Description,
		BaseURL:     cfg.App.URL,
	})
}

// RegisterAPIDocs mounts the OpenAPI JSON and Scalar UI routes when enabled.
// Routes are raw so they bypass session/CSRF/rate limiting and are skipped by
// the generator itself.
func RegisterAPIDocs(app *axon.Application) error {
	cfg := app.Config()
	if cfg == nil || !cfg.APIDocs.Enabled {
		return nil
	}
	r := app.Router()
	if r == nil {
		return errors.New("bootstrap: api docs require a router")
	}
	ui := strings.ToLower(strings.TrimSpace(cfg.APIDocs.UI))
	if ui == "" {
		ui = "scalar"
	}
	specPath := cfg.APIDocs.SpecPath
	docsPath := cfg.APIDocs.Path
	title := strings.TrimSpace(cfg.APIDocs.Title)
	if title == "" {
		title = app.Name() + " API"
	}
	if cfg.App.Env == "production" && app.Logger() != nil {
		app.Logger().Warn("api docs are enabled in production; protect the docs and spec routes",
			zap.String("docs_path", docsPath), zap.String("spec_path", specPath))
	}

	var once sync.Once
	var specData []byte
	var specErr error
	getSpec := func() ([]byte, error) {
		once.Do(func() {
			doc, err := BuildAPIDoc(app)
			if err != nil {
				specErr = err
				return
			}
			specData, specErr = apidoc.MarshalJSON(doc)
		})
		return specData, specErr
	}

	r.GET(specPath, func(c *router.Context) {
		data, err := getSpec()
		if err != nil {
			e := *axonhttp.ErrInternal
			e.Err = err
			c.Fail(&e)
			return
		}
		c.Data(http.StatusOK, "application/json; charset=utf-8", data)
	}).Raw()

	if ui == "scalar" {
		html, err := apidoc.ScalarHTML(specPath, cfg.APIDocs.ScalarJSURL, title)
		if err != nil {
			return fmt.Errorf("bootstrap: api docs: %w", err)
		}
		r.GET(docsPath, func(c *router.Context) {
			c.Data(http.StatusOK, "text/html; charset=utf-8", html)
		}).Raw()
	}
	return nil
}

func registerAPIDocs(app *axon.Application) error { return RegisterAPIDocs(app) }
