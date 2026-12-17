// Package apidoc is the public facade for OpenAPI 3.0 generation from Axon
// route metadata and DTO struct tags. Reflection schema building lives in
// internal/schema and document generation lives in internal/openapi.
package apidoc

import (
	"github.com/yekern/axon/apidoc/internal/openapi"
	"github.com/yekern/axon/router"
)

// OpenAPIVersion is the OpenAPI specification version emitted by Generate.
const OpenAPIVersion = openapi.OpenAPIVersion

// Options configures the generated OpenAPI document.
type Options = openapi.Options

// Document is an OpenAPI 3.0 document.
type Document = openapi.Document

// Info is the OpenAPI info object.
type Info = openapi.Info

// Server is an OpenAPI server entry.
type Server = openapi.Server

// Tag is an OpenAPI tag definition.
type Tag = openapi.Tag

// Operation is an OpenAPI operation object.
type Operation = openapi.Operation

// Parameter is an OpenAPI path/query parameter.
type Parameter = openapi.Parameter

// RequestBody is an OpenAPI requestBody object.
type RequestBody = openapi.RequestBody

// MediaType is an OpenAPI media type object.
type MediaType = openapi.MediaType

// Response is an OpenAPI response object.
type Response = openapi.Response

// Components is the OpenAPI components object.
type Components = openapi.Components

// Generate builds an OpenAPI 3.0 document from route metadata. Raw routes,
// WebSocket upgrade routes, and routes marked Hidden are omitted.
func Generate(routes []router.RouteInfo, opts Options) (*Document, error) {
	return openapi.Generate(routes, opts)
}

// MarshalJSON renders indented OpenAPI JSON suitable for files or HTTP.
func MarshalJSON(doc *Document) ([]byte, error) {
	return openapi.MarshalJSON(doc)
}
