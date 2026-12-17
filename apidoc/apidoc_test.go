package apidoc_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yekern/axon/apidoc"
	"github.com/yekern/axon/router"
	"github.com/yekern/axon/websocket"
)

type createUserReq struct {
	Name      string    `json:"name" validate:"required,min=2,max=50" doc:"Display name" example:"Alice"`
	Email     string    `json:"email" validate:"required,email"`
	Age       *int      `json:"age,omitempty" validate:"gte=0,lte=150"`
	Roles     []string  `json:"roles" validate:"max=5"`
	CreatedAt time.Time `json:"created_at"`
}

type address struct {
	City string `json:"city"`
	Zip  string `json:"zip_code"`
}

type userResp struct {
	ID      uint64   `json:"id"`
	Name    string   `json:"name"`
	Address address  `json:"address"`
	Tags    []string `json:"tags,omitempty"`
	Ignored string   `json:"-"`
}

type pageQuery struct {
	Page   int    `query:"page" validate:"min=1"`
	Search string `query:"q" validate:"max=50" doc:"Search keyword"`
	Active bool   `query:"active"`
}

type node struct {
	Value string `json:"value"`
	Next  *node  `json:"next,omitempty"`
}

func noop(_ *router.Context) {}

func buildDoc(t *testing.T, routes []router.RouteInfo) *apidoc.Document {
	t.Helper()
	doc, err := apidoc.Generate(routes, apidoc.Options{
		Title:       "Demo API",
		Version:     "1.2.3",
		Description: "Demo description",
		BaseURL:     "https://api.example.com/",
	})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	return doc
}

func TestGenerateRoutesAndSchemas(t *testing.T) {
	r := router.NewRouter("")
	r.GET("/users/:id", noop).Name("users.show").Summary("Show user").
		Description("Fetch one user").Tags("users").
		Auth().Perm("users:read").
		Query(pageQuery{}).
		Response(http.StatusOK, "user", userResp{}).
		Response(http.StatusNotFound, "", nil)
	r.POST("/users", noop).Name("users.create").Summary("Create user").
		Request(createUserReq{}).
		AuthOptional().Guard("admin").
		Response(http.StatusCreated, "created", userResp{})
	r.POST("/plain", noop)
	r.GET("/secret", noop).Raw()
	r.GET("/hidden", noop).Hidden()
	r.Upgrade("/ws", func(*router.Context, *websocket.Connection) {}).Hidden()
	r.GET("/tree", noop).Name("tree.get").Response(http.StatusOK, "tree", node{})

	routes := r.Routes()
	if routes[0].Docs.Summary != "Show user" || len(routes[0].Docs.Responses) != 2 {
		t.Fatalf("route metadata not exposed: %+v", routes[0].Docs)
	}
	if !routes[3].Raw || !routes[4].Docs.Hidden || !routes[5].Upgrade {
		t.Fatalf("route flags not exposed: raw=%v hidden=%v upgrade=%v", routes[3].Raw, routes[4].Docs.Hidden, routes[5].Upgrade)
	}

	doc := buildDoc(t, routes)
	if doc.OpenAPI != apidoc.OpenAPIVersion || doc.Info.Title != "Demo API" || doc.Info.Version != "1.2.3" {
		t.Fatalf("document header = %+v", doc)
	}
	if len(doc.Servers) != 1 || doc.Servers[0].URL != "https://api.example.com" {
		t.Fatalf("servers = %+v", doc.Servers)
	}
	if _, ok := doc.Paths["/secret"]; ok {
		t.Fatal("raw route leaked into docs")
	}
	if _, ok := doc.Paths["/hidden"]; ok {
		t.Fatal("hidden route leaked into docs")
	}
	if _, ok := doc.Paths["/ws"]; ok {
		t.Fatal("upgrade route leaked into docs")
	}

	users := doc.Paths["/users/{id}"]
	getOp := users["get"]
	if getOp == nil || getOp.OperationID != "users.show" || len(getOp.Tags) != 1 || getOp.Tags[0] != "users" {
		t.Fatalf("get op = %+v", getOp)
	}
	if len(getOp.Security) != 1 || getOp.Security[0]["bearerAuth"] == nil {
		t.Fatalf("security = %+v", getOp.Security)
	}
	if len(getOp.XRequiredPermissions) != 1 || getOp.XRequiredPermissions[0] != "users:read" {
		t.Fatalf("permissions = %+v", getOp.XRequiredPermissions)
	}
	if len(getOp.Parameters) != 4 { // path id + page/q/active
		t.Fatalf("parameters = %+v", getOp.Parameters)
	}
	pathParam := getOp.Parameters[0]
	if pathParam.Name != "id" || pathParam.In != "path" || !pathParam.Required || pathParam.Schema.(map[string]any)["type"] != "string" {
		t.Fatalf("path param = %+v", pathParam)
	}
	queryByName := map[string]apidoc.Parameter{}
	for _, p := range getOp.Parameters[1:] {
		queryByName[p.Name] = p
	}
	if p := queryByName["page"]; p.In != "query" || p.Schema.(map[string]any)["minimum"] != float64(1) {
		t.Fatalf("page query = %+v", p)
	}
	if p := queryByName["q"]; p.Description != "Search keyword" || p.Schema.(map[string]any)["maxLength"] != 50 {
		t.Fatalf("q query = %+v", p)
	}
	if _, ok := queryByName["active"]; !ok {
		t.Fatal("active query missing")
	}
	if r200 := getOp.Responses["200"]; r200.Description != "user" {
		t.Fatalf("response 200 = %+v", r200)
	}
	if r404 := getOp.Responses["404"]; r404.Content["application/json"].Schema.(map[string]any)["$ref"] != "#/components/schemas/ErrorResponse" {
		t.Fatalf("response 404 = %+v", r404)
	}
	if _, ok := getOp.Responses["401"]; !ok {
		t.Fatal("auto 401 missing")
	}
	if _, ok := getOp.Responses["403"]; !ok {
		t.Fatal("auto 403 missing")
	}

	postOp := doc.Paths["/users"]["post"]
	if postOp.RequestBody == nil || !postOp.RequestBody.Required {
		t.Fatalf("request body = %+v", postOp.RequestBody)
	}
	reqSchema := postOp.RequestBody.Content["application/json"].Schema.(map[string]any)
	if reqSchema["$ref"] != "#/components/schemas/createUserReq" {
		t.Fatalf("request schema = %+v", reqSchema)
	}
	if len(postOp.Security) != 2 || postOp.Security[0]["bearerAuth_admin"] == nil || len(postOp.Security[1]) != 0 {
		t.Fatalf("optional guard security = %+v", postOp.Security)
	}
	if postOp.XJWTGuard != "admin" {
		t.Fatalf("x-jwt-guard = %q", postOp.XJWTGuard)
	}

	plainOp := doc.Paths["/plain"]["post"]
	if plainOp.OperationID != "post_plain" || !plainOp.XCSRFRequired {
		t.Fatalf("plain op = %+v", plainOp)
	}
	if plainOp.Responses["200"].Description != "OK" {
		t.Fatalf("default response = %+v", plainOp.Responses)
	}

	// Validation constraints and nested/pointer/ref schemas.
	reqComp := doc.Components.Schemas["createUserReq"].(map[string]any)
	props := reqComp["properties"].(map[string]any)
	name := props["name"].(map[string]any)
	if name["minLength"] != 2 || name["maxLength"] != 50 || name["description"] != "Display name" || name["example"] != "Alice" {
		t.Fatalf("name schema = %+v", name)
	}
	if props["email"].(map[string]any)["format"] != "email" {
		t.Fatalf("email schema = %+v", props["email"])
	}
	age := props["age"].(map[string]any)
	if age["nullable"] != true || age["minimum"] != float64(0) || age["maximum"] != float64(150) {
		t.Fatalf("age schema = %+v", age)
	}
	if props["roles"].(map[string]any)["maxItems"] != 5 {
		t.Fatalf("roles schema = %+v", props["roles"])
	}
	if props["created_at"].(map[string]any)["format"] != "date-time" {
		t.Fatalf("created_at schema = %+v", props["created_at"])
	}
	respComp := doc.Components.Schemas["userResp"].(map[string]any)
	respProps := respComp["properties"].(map[string]any)
	if _, ok := respProps["ignored"]; ok {
		t.Fatal("json:\"-\" field included")
	}
	if respProps["address"].(map[string]any)["$ref"] != "#/components/schemas/address" {
		t.Fatalf("address schema = %+v", respProps["address"])
	}
	if respProps["id"].(map[string]any)["format"] != "int64" {
		t.Fatalf("id schema = %+v", respProps["id"])
	}

	// Recursive model is represented by a component ref and nullable allOf.
	treeComp := doc.Components.Schemas["node"].(map[string]any)
	next := treeComp["properties"].(map[string]any)["next"].(map[string]any)
	if next["nullable"] != true {
		t.Fatalf("recursive pointer schema = %+v", next)
	}
	allOf, ok := next["allOf"].([]any)
	if !ok || len(allOf) != 1 || allOf[0].(map[string]any)["$ref"] != "#/components/schemas/node" {
		t.Fatalf("recursive ref = %+v", next)
	}

	// Tags are collected deterministically.
	if len(doc.Tags) != 2 || doc.Tags[0].Name != "default" || doc.Tags[1].Name != "users" {
		t.Fatalf("tags = %+v", doc.Tags)
	}
}

func TestSchemaValidationEdgeCases(t *testing.T) {
	type edgeReq struct {
		Mode string `json:"mode" validate:"oneof=fast safe"`
		Code string `json:"code" validate:"len=6,alphanum"`
		Min  int    `json:"min" validate:"gt=0,lt=10"`
		Tags []int  `json:"tags" validate:"min=1,max=3"`
	}
	r := router.NewRouter("")
	r.POST("/edge", noop).Name("edge").Request(edgeReq{}).
		Response(200, "ok", struct {
			OK bool `json:"ok"`
		}{})

	doc := buildDoc(t, r.Routes())
	comp := doc.Components.Schemas["edgeReq"].(map[string]any)
	props := comp["properties"].(map[string]any)
	mode := props["mode"].(map[string]any)
	if enum, ok := mode["enum"].([]any); !ok || len(enum) != 2 || enum[0] != "fast" || enum[1] != "safe" {
		t.Fatalf("oneof = %+v", mode)
	}
	code := props["code"].(map[string]any)
	if code["minLength"] != 6 || code["maxLength"] != 6 || code["pattern"] != "^[A-Za-z0-9]+$" {
		t.Fatalf("code schema = %+v", code)
	}
	minField := props["min"].(map[string]any)
	if minField["minimum"] != float64(0) || minField["exclusiveMinimum"] != true || minField["maximum"] != float64(10) || minField["exclusiveMaximum"] != true {
		t.Fatalf("numeric bounds = %+v", minField)
	}
	tags := props["tags"].(map[string]any)
	if tags["minItems"] != 1 || tags["maxItems"] != 3 {
		t.Fatalf("array bounds = %+v", tags)
	}
	if _, ok := doc.Components.Schemas["Object"]; ok {
		t.Fatal("anonymous response struct should be inline, not named Object")
	}
}

func TestGenerateErrors(t *testing.T) {
	badStatus := []router.RouteInfo{{
		Method: http.MethodGet, Path: "/x",
		Docs: router.RouteDocs{Responses: []router.RouteResponseDoc{{Status: 999}}},
	}}
	if _, err := apidoc.Generate(badStatus, apidoc.Options{}); err == nil {
		t.Fatal("invalid response status accepted")
	}
	badQuery := []router.RouteInfo{{
		Method: http.MethodGet, Path: "/x",
		Docs: router.RouteDocs{Query: "not-a-struct"},
	}}
	if _, err := apidoc.Generate(badQuery, apidoc.Options{}); err == nil {
		t.Fatal("invalid query model accepted")
	}
	dup := []router.RouteInfo{
		{Method: http.MethodGet, Path: "/x"},
		{Method: http.MethodGet, Path: "/x"},
	}
	if _, err := apidoc.Generate(dup, apidoc.Options{}); err == nil {
		t.Fatal("duplicate operation accepted")
	}
}

func TestGenerateDuplicateFallbackOperationIDs(t *testing.T) {
	doc, err := apidoc.Generate([]router.RouteInfo{
		{Method: http.MethodGet, Path: "/a-b"},
		{Method: http.MethodGet, Path: "/a_b"},
	}, apidoc.Options{})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if doc.Paths["/a-b"]["get"].OperationID != "get_a_b" || doc.Paths["/a_b"]["get"].OperationID != "get_a_b_2" {
		t.Fatalf("fallback IDs = %q / %q", doc.Paths["/a-b"]["get"].OperationID, doc.Paths["/a_b"]["get"].OperationID)
	}
}

func TestMarshalAndScalarHTML(t *testing.T) {
	doc := buildDoc(t, nil)
	data, err := apidoc.MarshalJSON(doc)
	if err != nil {
		t.Fatalf("MarshalJSON: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if decoded["openapi"] != apidoc.OpenAPIVersion {
		t.Fatalf("openapi = %v", decoded["openapi"])
	}

	html, err := apidoc.ScalarHTML("/openapi.json", "https://cdn.example/scalar.js", `Docs <API>`)
	if err != nil {
		t.Fatalf("ScalarHTML: %v", err)
	}
	page := string(html)
	for _, want := range []string{
		`id="api-reference"`,
		`data-url="/openapi.json"`,
		`src="https://cdn.example/scalar.js"`,
		`Docs &lt;API&gt;`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("ScalarHTML missing %q:\n%s", want, page)
		}
	}
	if _, err := apidoc.ScalarHTML("/openapi.json", "", "Docs"); err == nil {
		t.Fatal("empty scalar JS URL accepted")
	}
}

type Pagination struct {
	Items []string `json:"items"`
}

type ErrorResponse struct {
	Detail string `json:"detail"`
}

type CursorPagination struct {
	Next string `json:"next"`
}

type embedBase struct {
	ID   string `json:"id"`
	Same string `json:"same"`
}

type embedOuter struct {
	ID int `json:"id"`
	embedBase
}

type embedOptBase struct {
	X int `json:"x"`
}

type embedOptOuter struct {
	embedOptBase `json:",omitempty"`
}

type ambA struct {
	V string
}

type ambB struct {
	V int
}

type ambOuter struct {
	ambA
	ambB
}

type textCode struct {
	raw string
}

func (c *textCode) MarshalText() ([]byte, error) { return []byte(c.raw), nil }

type schemaEdge struct {
	Hash    [32]byte  `json:"hash"`
	Bytes   []byte    `json:"bytes"`
	Code    *textCode `json:"code"`
	Numeric string    `json:"numeric" validate:"numeric"`
}

func schemaProps(t *testing.T, comp map[string]any) map[string]any {
	t.Helper()
	props, ok := comp["properties"].(map[string]any)
	if !ok {
		t.Fatalf("component missing properties: %#v", comp)
	}
	return props
}

func TestGenerateReservedComponentNames(t *testing.T) {
	doc := buildDoc(t, []router.RouteInfo{
		{Method: http.MethodGet, Path: "/p", Docs: router.RouteDocs{Responses: []router.RouteResponseDoc{
			{Status: 200, Description: "p", Body: Pagination{}},
			{Status: 201, Description: "e", Body: ErrorResponse{}},
			{Status: 202, Description: "c", Body: CursorPagination{}},
		}}, Permissions: []string{"p:read"}},
	})
	standardPagination := schemaProps(t, doc.Components.Schemas["Pagination"].(map[string]any))
	if _, ok := standardPagination["page"]; !ok {
		t.Fatalf("standard Pagination schema overwritten: %#v", standardPagination)
	}
	standardError := schemaProps(t, doc.Components.Schemas["ErrorResponse"].(map[string]any))
	if _, ok := standardError["code"]; !ok {
		t.Fatalf("standard ErrorResponse schema overwritten: %#v", standardError)
	}
	standardCursor := schemaProps(t, doc.Components.Schemas["CursorPagination"].(map[string]any))
	if _, ok := standardCursor["has_more"]; !ok {
		t.Fatalf("standard CursorPagination schema overwritten: %#v", standardCursor)
	}
	// The user DTOs must still be emitted under renamed components.
	foundItems, foundDetail, foundNext := false, false, false
	for name, raw := range doc.Components.Schemas {
		comp, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		props, _ := comp["properties"].(map[string]any)
		if _, ok := props["items"]; ok && name != "Pagination" {
			foundItems = true
		}
		if _, ok := props["detail"]; ok && name != "ErrorResponse" {
			foundDetail = true
		}
		if _, ok := props["next"]; ok && name != "CursorPagination" {
			foundNext = true
		}
	}
	if !foundItems || !foundDetail || !foundNext {
		t.Fatalf("user DTO components missing after rename: %v %v %v", foundItems, foundDetail, foundNext)
	}
}

func TestGenerateEmbeddedFieldPrecedence(t *testing.T) {
	doc := buildDoc(t, []router.RouteInfo{
		{Method: http.MethodGet, Path: "/e", Docs: router.RouteDocs{Responses: []router.RouteResponseDoc{
			{Status: 200, Description: "outer", Body: embedOuter{}},
			{Status: 201, Description: "opt", Body: embedOptOuter{}},
			{Status: 202, Description: "amb", Body: ambOuter{}},
		}}},
	})
	outer := schemaProps(t, doc.Components.Schemas["embedOuter"].(map[string]any))
	if outer["id"].(map[string]any)["type"] != "integer" {
		t.Fatalf("outer ID should shadow embedded string ID: %#v", outer["id"])
	}
	if outer["same"].(map[string]any)["type"] != "string" {
		t.Fatalf("embedded same field missing: %#v", outer["same"])
	}
	opt := schemaProps(t, doc.Components.Schemas["embedOptOuter"].(map[string]any))
	if _, ok := opt["x"]; !ok {
		t.Fatalf("embedded option-only tag not flattened: %#v", opt)
	}
	if _, ok := opt["embedOptBase"]; ok {
		t.Fatalf("embedded option-only tag kept as named field: %#v", opt)
	}
	amb := schemaProps(t, doc.Components.Schemas["ambOuter"].(map[string]any))
	if _, ok := amb["V"]; ok {
		t.Fatalf("ambiguous equal-depth embedded field should be omitted: %#v", amb["V"])
	}
}

func TestGenerateSchemaEdgeFormats(t *testing.T) {
	doc := buildDoc(t, []router.RouteInfo{
		{Method: http.MethodGet, Path: "/e", Docs: router.RouteDocs{Responses: []router.RouteResponseDoc{
			{Status: 200, Description: "edge", Body: schemaEdge{}},
		}}},
	})
	props := schemaProps(t, doc.Components.Schemas["schemaEdge"].(map[string]any))
	hash := props["hash"].(map[string]any)
	if hash["type"] != "array" {
		t.Fatalf("[32]byte must be array of numbers: %#v", hash)
	}
	bytesSchema := props["bytes"].(map[string]any)
	if bytesSchema["type"] != "string" || bytesSchema["format"] != "byte" {
		t.Fatalf("[]byte schema = %#v", bytesSchema)
	}
	code := props["code"].(map[string]any)
	if code["type"] != "string" || code["nullable"] != true {
		t.Fatalf("pointer TextMarshaler schema = %#v", code)
	}
	num := props["numeric"].(map[string]any)
	if num["pattern"] != `^[-+]?[0-9]+(?:\.[0-9]+)?$` {
		t.Fatalf("numeric pattern = %#v", num["pattern"])
	}
}

func TestOperationIDDoesNotCollideWithExplicitNames(t *testing.T) {
	doc, err := apidoc.Generate([]router.RouteInfo{
		{Method: http.MethodGet, Path: "/a-b"},
		{Method: http.MethodGet, Path: "/a_b"},
		{Method: http.MethodGet, Path: "/x", Name: "get_a_b_2"},
	}, apidoc.Options{})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	seen := map[string]bool{}
	for path, methods := range doc.Paths {
		for method, op := range methods {
			if seen[op.OperationID] {
				t.Fatalf("duplicate operationId %q at %s %s", op.OperationID, method, path)
			}
			seen[op.OperationID] = true
		}
	}
	if doc.Paths["/x"]["get"].OperationID != "get_a_b_2" {
		t.Fatalf("explicit name changed: %q", doc.Paths["/x"]["get"].OperationID)
	}
	if doc.Paths["/a-b"]["get"].OperationID != "get_a_b" || doc.Paths["/a_b"]["get"].OperationID != "get_a_b_3" {
		t.Fatalf("fallback IDs = %q / %q", doc.Paths["/a-b"]["get"].OperationID, doc.Paths["/a_b"]["get"].OperationID)
	}
}

type refInner struct {
	Value string `json:"value"`
}

type refOuter struct {
	Addr refInner          `json:"addr" doc:"nested address" example:"home"`
	Meta map[string]string `json:"meta" validate:"len=2"`
}

func TestRefAnnotationsAndObjectLen(t *testing.T) {
	doc := buildDoc(t, []router.RouteInfo{
		{Method: http.MethodGet, Path: "/ref", Docs: router.RouteDocs{
			Responses: []router.RouteResponseDoc{{Status: 200, Body: refOuter{}}},
		}},
	})
	props := schemaProps(t, doc.Components.Schemas["refOuter"].(map[string]any))
	addr, ok := props["addr"].(map[string]any)
	if !ok {
		t.Fatalf("addr schema = %#v", props["addr"])
	}
	if addr["description"] != "nested address" || addr["example"] != "home" {
		t.Fatalf("addr metadata = %#v", addr)
	}
	allOf, ok := addr["allOf"].([]any)
	if !ok || len(allOf) != 1 || allOf[0].(map[string]any)["$ref"] != "#/components/schemas/refInner" {
		t.Fatalf("addr ref wrapper = %#v", addr)
	}
	meta := props["meta"].(map[string]any)
	if meta["minProperties"] != 2 || meta["maxProperties"] != 2 {
		t.Fatalf("meta object len = %#v", meta)
	}
}
