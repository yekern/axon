package apidoc

import (
	"bytes"
	"fmt"
	"html/template"
	"strings"
)

var scalarPageTemplate = template.Must(template.New("scalar").Parse(`<!doctype html>
<html lang="en">
  <head>
    <meta charset="utf-8">
    <meta name="viewport" content="width=device-width, initial-scale=1">
    <title>{{.Title}}</title>
  </head>
  <body>
    <div id="app"></div>
    <script id="api-reference" data-url="{{.SpecURL}}"></script>
    <script src="{{.JSURL}}"></script>
  </body>
</html>
`))

// ScalarHTML renders a minimal page that mounts the Scalar API reference for
// specPath using scalarJSURL (self-hosted path or pinned CDN URL).
func ScalarHTML(specPath, scalarJSURL, title string) ([]byte, error) {
	specPath = strings.TrimSpace(specPath)
	if specPath == "" {
		specPath = "/openapi.json"
	}
	scalarJSURL = strings.TrimSpace(scalarJSURL)
	if scalarJSURL == "" {
		return nil, fmt.Errorf("apidoc: scalar JS URL is empty")
	}
	title = strings.TrimSpace(title)
	if title == "" {
		title = "API Documentation"
	}
	var buf bytes.Buffer
	if err := scalarPageTemplate.Execute(&buf, struct {
		Title   string
		SpecURL string
		JSURL   string
	}{Title: title, SpecURL: specPath, JSURL: scalarJSURL}); err != nil {
		return nil, fmt.Errorf("apidoc: render scalar page: %w", err)
	}
	return buf.Bytes(), nil
}
