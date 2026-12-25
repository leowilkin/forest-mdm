// Package op is Forest's operation registry. Every capability of the server is
// registered here exactly once and is then served three ways from that single
// definition: as a REST endpoint, as an entry in the OpenAPI document and as an
// MCP tool. That is how the API and the MCP server stay complete and in step.
package op

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"regexp"
	"sort"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"

	"forestmdm/internal/core"
)

// Role is a permission level. Higher levels include lower ones.
type Role string

const (
	Public   Role = ""         // no authentication
	Viewer   Role = "viewer"   // read everything except secrets
	Operator Role = "operator" // act on devices
	Admin    Role = "admin"    // change configuration, users, tokens
)

func (r Role) level() int {
	switch r {
	case Viewer:
		return 1
	case Operator:
		return 2
	case Admin:
		return 3
	}
	return 0
}

// Allows reports whether an actor holding r may call something that needs min.
func (r Role) Allows(min Role) bool { return r.level() >= min.level() }

func ValidRole(s string) bool {
	return s == string(Viewer) || s == string(Operator) || s == string(Admin)
}

// Actor is whoever is calling an operation.
type Actor struct {
	SessionHash string `json:"-"`
	Type        string // user, token, device or system
	ID          string
	Name        string
	Role        Role
	IP          string
}

// System is the actor used for work the server does on its own.
var System = &Actor{Type: "system", Name: "system", Role: Admin}

type ctxKey int

const (
	actorKey ctxKey = iota
	httpKey
)

func WithActor(ctx context.Context, a *Actor) context.Context {
	return context.WithValue(ctx, actorKey, a)
}

// ActorFrom returns the calling actor, or an anonymous one.
func ActorFrom(ctx context.Context) *Actor {
	if a, ok := ctx.Value(actorKey).(*Actor); ok && a != nil {
		return a
	}
	return &Actor{Type: "anonymous"}
}

// HTTP carries the raw request and response for the few operations that need
// them (setting a session cookie). It is nil when called over MCP.
type HTTP struct {
	W http.ResponseWriter
	R *http.Request
}

func WithHTTP(ctx context.Context, h *HTTP) context.Context {
	return context.WithValue(ctx, httpKey, h)
}
func HTTPFrom(ctx context.Context) *HTTP {
	h, _ := ctx.Value(httpKey).(*HTTP)
	return h
}

// Error is an error with an HTTP status and a stable machine-readable code.
type Error struct {
	Status  int               `json:"-"`
	Code    string            `json:"code"`
	Message string            `json:"message"`
	Fields  map[string]string `json:"fields,omitempty"`
}

func (e *Error) Error() string { return e.Message }

func Errorf(status int, code, format string, a ...any) *Error {
	return &Error{Status: status, Code: code, Message: fmt.Sprintf(format, a...)}
}
func BadRequest(format string, a ...any) *Error { return Errorf(400, "bad_request", format, a...) }
func NotFound(what string) *Error               { return Errorf(404, "not_found", "%s not found", what) }
func Forbidden(format string, a ...any) *Error  { return Errorf(403, "forbidden", format, a...) }
func Conflict(format string, a ...any) *Error   { return Errorf(409, "conflict", format, a...) }
func Unauthorized() *Error                      { return Errorf(401, "unauthorized", "sign in or send an API token") }

// Unavailable is for features whose setup is not finished (e.g. no push certificate yet).
func Unavailable(format string, a ...any) *Error {
	return Errorf(409, "not_configured", format, a...)
}

// Invalid is a 422 naming the offending input field.
func Invalid(field, format string, a ...any) *Error {
	msg := fmt.Sprintf(format, a...)
	return &Error{Status: 422, Code: "invalid", Message: field + ": " + msg, Fields: map[string]string{field: msg}}
}

// File is returned by operations that produce a download instead of JSON.
type File struct {
	Name        string `json:"name"`
	ContentType string `json:"content_type"`
	Data        []byte `json:"data"`
}

// Upload is a file sent as the raw request body. An input struct may hold
// one field of type *Upload, tagged json:"-": over REST the body is streamed
// into it (the other fields then come from the path and query string), and
// over MCP it stays nil, so the operation must also offer another way in, such
// as a URL the server downloads.
type Upload struct {
	Name        string    // file name from the filename query parameter, may be empty
	ContentType string    // Content-Type of the request
	Size        int64     // Content-Length, or -1 when unknown
	Body        io.Reader // the bytes; read it once
}

// Empty is the input or output of operations that take or return nothing.
type Empty struct{}

// Meta describes an operation.
type Meta struct {
	// ID is the stable dotted name, e.g. "devices.list". The MCP tool name is
	// the ID with dots replaced by underscores.
	ID string
	// Method and Path are the REST binding; Path is relative to /api/v1 and may
	// contain {name} segments bound to input fields tagged `path:"name"`.
	Method string
	Path   string
	// Summary is one short line. Description may be longer and is shown to
	// people in the API reference and to models as the tool description.
	Summary     string
	Description string
	Tag         string
	// Role is the minimum role required. Public operations need no credentials.
	Role Role
	// Destructive marks operations that delete data or disrupt a device (wipe).
	Destructive bool
	// NoMCP hides browser-only operations (sign-in, sign-out) from MCP.
	NoMCP bool
	// NoAudit skips the audit log for mutating operations that are not worth recording.
	NoAudit bool
}

func (m Meta) ReadOnly() bool   { return m.Method == http.MethodGet }
func (m Meta) ToolName() string { return strings.ReplaceAll(m.ID, ".", "_") }

// Param is an input field bound to the URL instead of the JSON body.
type Param struct {
	Name     string // name in path or query
	JSONName string // property name in the input schema
	In       string // "path" or "query"
	Index    []int  // struct field index path
	Required bool
}

// Operation is a registered operation with its reflected shape.
type Operation struct {
	Meta
	InType    reflect.Type
	OutType   reflect.Type
	InSchema  *jsonschema.Schema // all input fields in one object: this is the MCP input schema
	OutSchema *jsonschema.Schema // nil for Empty and File
	Params    []Param
	HasBody   bool
	// Upload is the index of the *Upload input field, nil when there is none.
	Upload []int
	// Call runs the handler. decode fills the freshly allocated input struct.
	Call func(ctx context.Context, decode func(in any) error) (any, error)
}

// Registry is the set of all operations.
type Registry struct {
	Authorize func(context.Context, Meta, any) error
	ops       map[string]*Operation
	list      []*Operation
}

func NewRegistry() *Registry { return &Registry{ops: map[string]*Operation{}} }

func (r *Registry) All() []*Operation {
	out := append([]*Operation(nil), r.list...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Tag != out[j].Tag {
			return out[i].Tag < out[j].Tag
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (r *Registry) Get(id string) *Operation { return r.ops[id] }

var schemaOpts = &jsonschema.ForOptions{TypeSchemas: map[reflect.Type]*jsonschema.Schema{
	reflect.TypeFor[core.Time]():       {Types: []string{"null", "string"}, Format: "date-time"},
	reflect.TypeFor[json.RawMessage](): {},
	reflect.TypeFor[[]byte]():          {Type: "string", Description: "base64"},
}}

var idRe = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)
var pathParamRe = regexp.MustCompile(`\{([a-z_]+)\}`)

// Register adds an operation. It panics on a malformed definition, because
// definitions are static and a bad one is a programming error caught at start.
func Register[In, Out any](r *Registry, m Meta, h func(ctx context.Context, in In) (Out, error)) {
	inT, outT := reflect.TypeFor[In](), reflect.TypeFor[Out]()
	fail := func(format string, a ...any) { panic("op " + m.ID + ": " + fmt.Sprintf(format, a...)) }
	if !idRe.MatchString(m.ID) {
		fail("id must look like noun.verb")
	}
	if _, dup := r.ops[m.ID]; dup {
		fail("registered twice")
	}
	if m.Method == "" || !strings.HasPrefix(m.Path, "/") || m.Summary == "" || m.Tag == "" {
		fail("method, path, summary and tag are required")
	}
	if inT.Kind() != reflect.Struct {
		fail("input must be a struct")
	}
	o := &Operation{Meta: m, InType: inT, OutType: outT}

	inSchema, err := jsonschema.ForType(inT, schemaOpts)
	if err != nil {
		fail("input schema: %v", err)
	}
	o.InSchema = inSchema
	if outT != reflect.TypeFor[Empty]() && outT != reflect.TypeFor[*File]() {
		if o.OutSchema, err = jsonschema.ForType(outT, schemaOpts); err != nil {
			fail("output schema: %v", err)
		}
	}

	bound := map[string]bool{}
	bodyFields := 0
	for _, f := range reflect.VisibleFields(inT) {
		if f.Type == reflect.TypeFor[*Upload]() {
			if f.Tag.Get("json") != "-" || o.Upload != nil {
				fail("one *op.Upload field is allowed and it must be tagged json:\"-\"")
			}
			o.Upload = f.Index
			continue
		}
		jsonName, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if f.Anonymous || !f.IsExported() || jsonName == "-" {
			continue
		}
		if jsonName == "" {
			fail("field %s needs a json tag", f.Name)
		}
		switch {
		case f.Tag.Get("path") != "":
			o.Params = append(o.Params, Param{Name: f.Tag.Get("path"), JSONName: jsonName, In: "path", Index: f.Index, Required: true})
			bound[f.Tag.Get("path")] = true
		case f.Tag.Get("query") != "":
			o.Params = append(o.Params, Param{Name: f.Tag.Get("query"), JSONName: jsonName, In: "query", Index: f.Index,
				Required: !strings.Contains(f.Tag.Get("json"), "omitempty")})
		default:
			bodyFields++
		}
	}
	for _, mm := range pathParamRe.FindAllStringSubmatch(m.Path, -1) {
		if !bound[mm[1]] {
			fail("path segment {%s} has no input field tagged path:%q", mm[1], mm[1])
		}
	}
	o.HasBody = bodyFields > 0
	if o.Upload != nil && (o.HasBody || m.Method != http.MethodPost) {
		fail("an upload operation is a POST whose other fields are all tagged path or query")
	}
	if o.HasBody && (m.Method == http.MethodGet || m.Method == http.MethodDelete) {
		fail("%s operations cannot have body fields; tag them query or path", m.Method)
	}

	o.Call = func(ctx context.Context, decode func(any) error) (any, error) {
		var in In
		if err := decode(&in); err != nil {
			return nil, err
		}
		if a := ActorFrom(ctx); !a.Role.Allows(m.Role) {
			if a.Type == "anonymous" {
				return nil, Unauthorized()
			}
			return nil, Forbidden("this needs the %s role", m.Role)
		}
		if r.Authorize != nil {
			if err := r.Authorize(ctx, m, in); err != nil {
				return nil, err
			}
		}
		return h(ctx, in)
	}
	r.ops[m.ID] = o
	r.list = append(r.list, o)
}

// BodySchema returns the input schema without URL-bound fields: the REST request body.
func (o *Operation) BodySchema() *jsonschema.Schema {
	s := *o.InSchema
	s.Properties = map[string]*jsonschema.Schema{}
	skip := map[string]bool{}
	for _, p := range o.Params {
		skip[p.JSONName] = true
	}
	for k, v := range o.InSchema.Properties {
		if !skip[k] {
			s.Properties[k] = v
		}
	}
	s.Required, s.PropertyOrder = nil, nil
	for _, k := range o.InSchema.Required {
		if !skip[k] {
			s.Required = append(s.Required, k)
		}
	}
	for _, k := range o.InSchema.PropertyOrder {
		if !skip[k] {
			s.PropertyOrder = append(s.PropertyOrder, k)
		}
	}
	return &s
}

// Page is the standard envelope for list operations.
type Page[T any] struct {
	Items []T `json:"items"`
	Total int `json:"total" jsonschema:"number of matching items before limit and offset"`
}

// Paging is embedded by list inputs.
type Paging struct {
	Limit  int `json:"limit,omitempty" query:"limit" jsonschema:"page size, default 100, at most 1000"`
	Offset int `json:"offset,omitempty" query:"offset"`
}

func (p Paging) Norm() (limit, offset int) {
	limit, offset = p.Limit, p.Offset
	if limit <= 0 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000
	}
	if offset < 0 {
		offset = 0
	}
	return
}
