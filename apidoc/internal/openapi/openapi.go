// Package openapi builds OpenAPI 3.0 documents from Axon route metadata and
// schema.Builder reflection results.
package openapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/yekern/axon/apidoc/internal/schema"
	"github.com/yekern/axon/router"
)

// OpenAPIVersion is the OpenAPI specification version emitted by Generate.
const OpenAPIVersion = "3.0.3"

// Options configures the generated OpenAPI document.
type Options struct {
	Title       string
	Version     string
	Description string
	BaseURL     string
}

// Document is an OpenAPI 3.0 document.
type Document struct {
	OpenAPI    string                           `json:"openapi"`
	Info       Info                             `json:"info"`
	Servers    []Server                         `json:"servers,omitempty"`
	Tags       []Tag                            `json:"tags,omitempty"`
	Paths      map[string]map[string]*Operation `json:"paths"`
	Components *Components                      `json:"components,omitempty"`
}

// Info is the OpenAPI info object.
type Info struct {
	Title       string `json:"title"`
	Version     string `json:"version"`
	Description string `json:"description,omitempty"`
}

// Server is an OpenAPI server entry.
type Server struct {
	URL         string `json:"url"`
	Description string `json:"description,omitempty"`
}

// Tag is an OpenAPI tag definition.
type Tag struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// Operation is an OpenAPI operation object.
type Operation struct {
	OperationID          string                `json:"operationId,omitempty"`
	Summary              string                `json:"summary,omitempty"`
	Description          string                `json:"description,omitempty"`
	Tags                 []string              `json:"tags,omitempty"`
	Deprecated           bool                  `json:"deprecated,omitempty"`
	Parameters           []Parameter           `json:"parameters,omitempty"`
	RequestBody          *RequestBody          `json:"requestBody,omitempty"`
	Responses            map[string]Response   `json:"responses"`
	Security             []map[string][]string `json:"security,omitempty"`
	XRequiredPermissions []string              `json:"x-required-permissions,omitempty"`
	XJWTGuard            string                `json:"x-jwt-guard,omitempty"`
	XCSRFRequired        bool                  `json:"x-csrf-required,omitempty"`
}

// Parameter is an OpenAPI path/query parameter.
type Parameter struct {
	Name        string `json:"name"`
	In          string `json:"in"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required,omitempty"`
	Schema      any    `json:"schema"`
}

// RequestBody is an OpenAPI requestBody object.
type RequestBody struct {
	Required bool                 `json:"required,omitempty"`
	Content  map[string]MediaType `json:"content"`
}

// MediaType is an OpenAPI media type object.
type MediaType struct {
	Schema any `json:"schema,omitempty"`
}

// Response is an OpenAPI response object.
type Response struct {
	Description string               `json:"description"`
	Content     map[string]MediaType `json:"content,omitempty"`
}

// Components is the OpenAPI components object.
type Components struct {
	Schemas         map[string]any `json:"schemas,omitempty"`
	SecuritySchemes map[string]any `json:"securitySchemes,omitempty"`
}

type generator struct {
	doc             *Document
	schema          *schema.Builder
	securitySchemes map[string]any

	reservedIDs map[string]bool
	usedIDs     map[string]bool
	usedTags    map[string]bool
}

// Generate builds an OpenAPI 3.0 document from route metadata. Raw routes,
// WebSocket upgrade routes, and routes marked Hidden are omitted.
func Generate(routes []router.RouteInfo, opts Options) (*Document, error) {
	opts.Title = strings.TrimSpace(opts.Title)
	if opts.Title == "" {
		opts.Title = "Axon API"
	}
	opts.Version = strings.TrimSpace(opts.Version)
	if opts.Version == "" {
		opts.Version = "dev"
	}
	g := &generator{
		schema:          schema.NewBuilder(),
		securitySchemes: map[string]any{},
		reservedIDs:     map[string]bool{},
		usedIDs:         map[string]bool{},
		usedTags:        map[string]bool{},
	}
	g.registerStandardSchemas()
	doc := &Document{
		OpenAPI: OpenAPIVersion,
		Info:    Info{Title: opts.Title, Version: opts.Version, Description: strings.TrimSpace(opts.Description)},
		Paths:   map[string]map[string]*Operation{},
	}
	if base := strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/"); base != "" {
		doc.Servers = []Server{{URL: base}}
	}
	g.doc = doc
	// Reserve explicit operationIds before generating fallback IDs so an
	// unnamed route can never steal an explicit route's OperationID.
	for _, rt := range routes {
		if rt.Raw || rt.Upgrade || rt.Docs.Hidden {
			continue
		}
		if name := strings.TrimSpace(rt.Name); name != "" {
			g.reservedIDs[name] = true
		}
	}

	for _, rt := range routes {
		if rt.Raw || rt.Upgrade || rt.Docs.Hidden {
			continue
		}
		method := strings.ToLower(strings.TrimSpace(rt.Method))
		if method == "" {
			return nil, fmt.Errorf("apidoc: route %s %s has empty method", rt.Method, rt.Path)
		}
		path, pathParams := openAPIPath(rt.Path)
		op, err := g.operation(rt, method, pathParams)
		if err != nil {
			return nil, fmt.Errorf("apidoc: %s %s: %w", rt.Method, rt.Path, err)
		}
		if doc.Paths[path] == nil {
			doc.Paths[path] = map[string]*Operation{}
		}
		if _, exists := doc.Paths[path][method]; exists {
			return nil, fmt.Errorf("apidoc: duplicate operation %s %s", rt.Method, path)
		}
		doc.Paths[path][method] = op
	}
	tags := make([]string, 0, len(g.usedTags))
	for tag := range g.usedTags {
		tags = append(tags, tag)
	}
	sort.Strings(tags)
	for _, tag := range tags {
		doc.Tags = append(doc.Tags, Tag{Name: tag})
	}
	comp := &Components{Schemas: g.schema.Schemas}
	if len(g.securitySchemes) > 0 {
		comp.SecuritySchemes = g.securitySchemes
	}
	doc.Components = comp
	return doc, nil
}

// MarshalJSON renders indented OpenAPI JSON suitable for files or HTTP.
func MarshalJSON(doc *Document) ([]byte, error) {
	if doc == nil {
		return nil, fmt.Errorf("apidoc: nil document")
	}
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("apidoc: marshal document: %w", err)
	}
	return append(b, '\n'), nil
}

func (g *generator) registerStandardSchemas() {
	g.schema.Schemas["ErrorResponse"] = map[string]any{
		"type": "object",
		"properties": map[string]any{
			"code":       map[string]any{"type": "integer"},
			"message":    map[string]any{"type": "string"},
			"data":       map[string]any{},
			"request_id": map[string]any{"type": "string"},
		},
		"required": []string{"code", "message"},
	}
	g.schema.Schemas["Pagination"] = map[string]any{
		"type": "object",
		"properties": map[string]any{
			"total":     map[string]any{"type": "integer", "format": "int64"},
			"page":      map[string]any{"type": "integer"},
			"page_size": map[string]any{"type": "integer"},
		},
		"required": []string{"total", "page", "page_size"},
	}
	g.schema.Schemas["CursorPagination"] = map[string]any{
		"type": "object",
		"properties": map[string]any{
			"limit":       map[string]any{"type": "integer"},
			"next_cursor": map[string]any{"type": "string"},
			"has_more":    map[string]any{"type": "boolean"},
			"total":       map[string]any{"type": "integer", "format": "int64"},
		},
		"required": []string{"limit", "has_more"},
	}
	// Reserve standard component names so user DTOs named Pagination,
	// CursorPagination or ErrorResponse are renamed instead of overwriting
	// the framework envelope schemas.
	for _, name := range []string{"ErrorResponse", "Pagination", "CursorPagination"} {
		g.schema.Names[name] = nil
	}
}

func (g *generator) operation(rt router.RouteInfo, method string, pathParams []Parameter) (*Operation, error) {
	tags := append([]string(nil), rt.Docs.Tags...)
	if len(tags) == 0 {
		tags = []string{"default"}
	}
	for _, tag := range tags {
		if tag != "" {
			g.usedTags[tag] = true
		}
	}
	opID, err := g.operationID(rt, method)
	if err != nil {
		return nil, err
	}
	op := &Operation{
		OperationID: opID,
		Summary:     rt.Docs.Summary,
		Description: rt.Docs.Description,
		Tags:        tags,
		Deprecated:  rt.Docs.Deprecated,
		Responses:   map[string]Response{},
	}
	op.Parameters = append(op.Parameters, pathParams...)
	if rt.Docs.Query != nil {
		params, err := g.queryParameters(rt.Docs.Query)
		if err != nil {
			return nil, fmt.Errorf("query: %w", err)
		}
		op.Parameters = append(op.Parameters, params...)
	}
	if rt.Docs.Request != nil {
		body, err := g.requestBody(rt.Docs.Request)
		if err != nil {
			return nil, fmt.Errorf("request: %w", err)
		}
		op.RequestBody = body
	}
	if err := g.fillResponses(rt, op); err != nil {
		return nil, err
	}
	g.applyOperationSecurity(rt, method, op)
	return op, nil
}

func (g *generator) queryParameters(model any) ([]Parameter, error) {
	query, err := g.schema.QueryParameters(model)
	if err != nil {
		return nil, err
	}
	params := make([]Parameter, 0, len(query))
	for _, p := range query {
		params = append(params, Parameter{
			Name:        p.Name,
			In:          "query",
			Description: p.Description,
			Required:    p.Required,
			Schema:      p.Schema,
		})
	}
	return params, nil
}

func (g *generator) requestBody(model any) (*RequestBody, error) {
	s, err := g.schema.ModelSchema(model)
	if err != nil {
		return nil, err
	}
	return &RequestBody{
		Required: true,
		Content:  map[string]MediaType{"application/json": {Schema: s}},
	}, nil
}

func (g *generator) fillResponses(rt router.RouteInfo, op *Operation) error {
	if len(rt.Docs.Responses) == 0 {
		op.Responses["200"] = Response{
			Description: "OK",
			Content:     map[string]MediaType{"application/json": {Schema: g.successEnvelope(map[string]any{}, true)}},
		}
	} else {
		for _, rd := range rt.Docs.Responses {
			if rd.Status < 100 || rd.Status > 599 {
				return fmt.Errorf("invalid response status %d", rd.Status)
			}
			key := strconv.Itoa(rd.Status)
			desc := strings.TrimSpace(rd.Description)
			if desc == "" {
				desc = http.StatusText(rd.Status)
			}
			if desc == "" {
				desc = "Response"
			}
			if rd.Status == http.StatusNoContent || rd.Status == http.StatusNotModified {
				op.Responses[key] = Response{Description: desc}
				continue
			}
			if rd.Status >= 400 && rd.Body == nil {
				op.Responses[key] = Response{
					Description: desc,
					Content: map[string]MediaType{"application/json": {
						Schema: map[string]any{"$ref": "#/components/schemas/ErrorResponse"},
					}},
				}
				continue
			}
			var data any
			includeData := false
			if rd.Body != nil {
				s, err := g.schema.ModelSchema(rd.Body)
				if err != nil {
					return fmt.Errorf("response %d: %w", rd.Status, err)
				}
				data = s
				includeData = true
			}
			op.Responses[key] = Response{
				Description: desc,
				Content:     map[string]MediaType{"application/json": {Schema: g.successEnvelope(data, includeData)}},
			}
		}
	}
	ensureError := func(status int, desc string) {
		if _, ok := op.Responses[strconv.Itoa(status)]; ok {
			return
		}
		op.Responses[strconv.Itoa(status)] = Response{
			Description: desc,
			Content: map[string]MediaType{"application/json": {
				Schema: map[string]any{"$ref": "#/components/schemas/ErrorResponse"},
			}},
		}
	}
	switch rt.Auth {
	case router.AuthRequired:
		ensureError(http.StatusUnauthorized, "unauthorized")
	case router.AuthOptional:
		// No mandatory 401: anonymous access is also allowed.
	}
	if len(rt.Permissions) > 0 {
		ensureError(http.StatusForbidden, "forbidden")
	}
	return nil
}

func (g *generator) applyOperationSecurity(rt router.RouteInfo, method string, op *Operation) {
	if rt.Auth != router.AuthNone {
		scheme := g.securityScheme(rt.Guard)
		if rt.Auth == router.AuthOptional {
			op.Security = []map[string][]string{{scheme: {}}, {}}
		} else {
			op.Security = []map[string][]string{{scheme: {}}}
		}
	}
	if len(rt.Permissions) > 0 {
		op.XRequiredPermissions = append([]string(nil), rt.Permissions...)
	}
	if rt.Guard != "" {
		op.XJWTGuard = rt.Guard
	}
	if !rt.NoCSRF && unsafeMethod(method) {
		op.XCSRFRequired = true
	}
}

func (g *generator) operationID(rt router.RouteInfo, method string) (string, error) {
	if base := strings.TrimSpace(rt.Name); base != "" {
		if g.usedIDs[base] {
			return "", fmt.Errorf("duplicate operationId %q", base)
		}
		g.usedIDs[base] = true
		return base, nil
	}
	base := method + "_" + sanitizeIdentifier(strings.Trim(rt.Path, "/"))
	candidate := base
	for i := 2; g.reservedIDs[candidate] || g.usedIDs[candidate]; i++ {
		candidate = fmt.Sprintf("%s_%d", base, i)
	}
	g.usedIDs[candidate] = true
	return candidate, nil
}

func (g *generator) securityScheme(guard string) string {
	name := "bearerAuth"
	desc := "JWT Bearer token (default guard)"
	if guard != "" {
		name = "bearerAuth_" + sanitizeIdentifier(guard)
		desc = fmt.Sprintf("JWT Bearer token (guard %s)", guard)
	}
	if _, ok := g.securitySchemes[name]; !ok {
		g.securitySchemes[name] = map[string]any{
			"type":         "http",
			"scheme":       "bearer",
			"bearerFormat": "JWT",
			"description":  desc,
		}
	}
	return name
}

func (g *generator) successEnvelope(data any, includeData bool) map[string]any {
	props := map[string]any{
		"code":       map[string]any{"type": "integer"},
		"message":    map[string]any{"type": "string"},
		"pagination": map[string]any{"$ref": "#/components/schemas/Pagination"},
		"cursor":     map[string]any{"$ref": "#/components/schemas/CursorPagination"},
		"request_id": map[string]any{"type": "string"},
	}
	if includeData {
		props["data"] = data
	}
	return map[string]any{
		"type":       "object",
		"properties": props,
		"required":   []string{"code", "message"},
	}
}

func openAPIPath(path string) (string, []Parameter) {
	if path == "" {
		path = "/"
	}
	parts := strings.Split(path, "/")
	var params []Parameter
	seen := map[string]bool{}
	for i, part := range parts {
		if len(part) > 1 && (part[0] == ':' || part[0] == '*') {
			name := part[1:]
			if name == "" {
				continue
			}
			parts[i] = "{" + name + "}"
			if !seen[name] {
				seen[name] = true
				params = append(params, Parameter{
					Name:     name,
					In:       "path",
					Required: true,
					Schema:   map[string]any{"type": "string"},
				})
			}
		}
	}
	return strings.Join(parts, "/"), params
}

func unsafeMethod(method string) bool {
	switch method {
	case "post", "put", "patch", "delete":
		return true
	default:
		return false
	}
}

func sanitizeIdentifier(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return "root"
	}
	if out[0] >= '0' && out[0] <= '9' {
		return "_" + out
	}
	return out
}
