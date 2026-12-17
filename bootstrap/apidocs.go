package bootstrap

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/spf13/cobra"
	"go.uber.org/zap"

	"github.com/yekern/axon"
	"github.com/yekern/axon/apidoc"
	"github.com/yekern/axon/config"
	axonhttp "github.com/yekern/axon/http"
	"github.com/yekern/axon/router"
)

func newDocsGenerateCmd(boot func() (*axon.Application, error)) *cobra.Command {
	var outPath, format string
	cmd := &cobra.Command{
		Use:   "docs:generate",
		Short: "generate OpenAPI 3.0 JSON from route documentation metadata",
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.ToLower(strings.TrimSpace(format)) != "json" {
				return fmt.Errorf("docs:generate: unsupported format %q (only json is supported)", format)
			}
			app, err := boot()
			if err != nil {
				return err
			}
			defer shutdownBooted()
			doc, err := buildAPIDoc(app)
			if err != nil {
				return err
			}
			data, err := apidoc.MarshalJSON(doc)
			if err != nil {
				return err
			}
			if strings.TrimSpace(outPath) == "" {
				_, err = cmd.OutOrStdout().Write(data)
				return err
			}
			dir := filepath.Dir(outPath)
			if dir != "." && dir != "" {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					return fmt.Errorf("docs:generate: create output dir: %w", err)
				}
			}
			if err := os.WriteFile(outPath, data, 0o644); err != nil {
				return fmt.Errorf("docs:generate: write %s: %w", outPath, err)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&outPath, "out", "", "write OpenAPI document to file (default stdout)")
	cmd.Flags().StringVar(&format, "format", "json", "output format (json)")
	return cmd
}

func buildAPIDoc(app *axon.Application) (*apidoc.Document, error) {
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

// registerAPIDocs mounts the OpenAPI JSON and Scalar UI routes when enabled.
// Routes are raw so they bypass session/CSRF/rate limiting and are skipped by
// the generator itself.
func registerAPIDocs(app *axon.Application) error {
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
			doc, err := buildAPIDoc(app)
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

// validateAPIDocsConfig performs config-only checks for api_docs settings.
func validateAPIDocsConfig(cfg *config.Config) error {
	if cfg == nil {
		return nil
	}
	if cfg.App.Env == "production" && cfg.APIDocs.Enabled {
		return errors.New("api_docs.enabled must be false in production (local/dev only)")
	}
	if !cfg.APIDocs.Enabled {
		return nil
	}
	specPath := cfg.APIDocs.SpecPath
	docsPath := cfg.APIDocs.Path
	ui := strings.ToLower(strings.TrimSpace(cfg.APIDocs.UI))
	if ui == "" {
		ui = "scalar"
	}
	if !validRoutePath(specPath) {
		return fmt.Errorf("api_docs.spec_path %q must start with '/' and contain no whitespace", cfg.APIDocs.SpecPath)
	}
	switch ui {
	case "scalar":
		if !validRoutePath(docsPath) {
			return fmt.Errorf("api_docs.path %q must start with '/' and contain no whitespace", cfg.APIDocs.Path)
		}
		if docsPath == specPath {
			return errors.New("api_docs.path and api_docs.spec_path must differ")
		}
		jsURL := strings.TrimSpace(cfg.APIDocs.ScalarJSURL)
		if jsURL == "" {
			return errors.New("api_docs.scalar_js_url is required when api_docs.ui=scalar")
		}
		if strings.HasPrefix(jsURL, "//") || strings.Contains(jsURL, "\\") {
			return fmt.Errorf("api_docs.scalar_js_url %q must be a site-local path or http(s) URL", jsURL)
		}
		if !strings.HasPrefix(jsURL, "/") && !strings.HasPrefix(jsURL, "https://") && !strings.HasPrefix(jsURL, "http://") {
			return fmt.Errorf("api_docs.scalar_js_url %q must be a path or http(s) URL", jsURL)
		}
		if strings.ContainsAny(jsURL, " \t\r\n") {
			return errors.New("api_docs.scalar_js_url must not contain whitespace")
		}
	case "none":
	default:
		return fmt.Errorf("api_docs.ui %q is invalid (want scalar|none)", cfg.APIDocs.UI)
	}
	return nil
}

func validRoutePath(p string) bool {
	return strings.HasPrefix(p, "/") && !strings.ContainsAny(p, " \t\r\n")
}
