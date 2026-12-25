package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"forestmdm/internal/app"
	"forestmdm/internal/op"
)

// openAPI builds the OpenAPI 3.1 document from the registry.
func (s *Server) openAPI() map[string]any {
	errSchema := map[string]any{"type": "object", "properties": map[string]any{"error": map[string]any{
		"type": "object", "required": []string{"code", "message"}, "properties": map[string]any{
			"code":    map[string]any{"type": "string", "description": "stable machine-readable code"},
			"message": map[string]any{"type": "string"},
			"fields":  map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "per-field messages for invalid input"},
		}}}}
	paths := map[string]any{}
	tags := map[string]bool{}
	for _, o := range s.Registry.All() {
		tags[o.Tag] = true
		item, _ := paths[o.Path].(map[string]any)
		if item == nil {
			item = map[string]any{}
			paths[o.Path] = item
		}
		entry := map[string]any{"operationId": o.ID, "summary": o.Summary, "tags": []string{o.Tag}, "x-role": string(o.Role)}
		if o.Description != "" {
			entry["description"] = o.Description
		}
		if !o.NoMCP {
			entry["x-mcp-tool"] = o.ToolName()
		}
		if o.Role == op.Public {
			entry["security"] = []any{}
		}
		var params []any
		for _, p := range o.Params {
			schema := any(map[string]any{"type": "string"})
			if ps := o.InSchema.Properties[p.JSONName]; ps != nil {
				schema = ps
			}
			params = append(params, map[string]any{"name": p.Name, "in": p.In, "required": p.Required, "schema": schema})
		}
		if params != nil {
			entry["parameters"] = params
		}
		if o.Upload != nil {
			entry["requestBody"] = map[string]any{"description": "The file itself, as the raw request body. Name it with the filename query parameter.",
				"content": map[string]any{"application/octet-stream": map[string]any{"schema": map[string]any{"type": "string", "format": "binary"}}}}
			params = append(params, map[string]any{"name": "filename", "in": "query", "required": false, "schema": map[string]any{"type": "string"}})
			entry["parameters"] = params
		}
		if o.HasBody {
			entry["requestBody"] = map[string]any{"required": true, "content": map[string]any{"application/json": map[string]any{"schema": o.BodySchema()}}}
		}
		responses := map[string]any{"default": map[string]any{"description": "Error", "content": map[string]any{"application/json": map[string]any{"schema": errSchema}}}}
		switch {
		case o.OutSchema != nil:
			responses["200"] = map[string]any{"description": "OK", "content": map[string]any{"application/json": map[string]any{"schema": o.OutSchema}}}
		case o.OutType == reflect.TypeFor[*op.File]():
			responses["200"] = map[string]any{"description": "File", "content": map[string]any{"application/octet-stream": map[string]any{}}}
		default:
			responses["204"] = map[string]any{"description": "Done"}
		}
		entry["responses"] = responses
		item[strings.ToLower(o.Method)] = entry
	}
	var tagList []any
	for _, o := range s.Registry.All() {
		if tags[o.Tag] {
			tagList = append(tagList, map[string]any{"name": o.Tag})
			tags[o.Tag] = false
		}
	}
	return map[string]any{
		"openapi": "3.1.0",
		"info": map[string]any{"title": "Forest MDM", "version": app.Version,
			"description": "Every operation here is also an MCP tool at /mcp (x-mcp-tool names it). Authenticate with `Authorization: Bearer <api token>`; the console uses a session cookie plus the `X-Forest-Request: 1` header on writes. Errors are `{\"error\": {\"code\", \"message\", \"fields\"}}`."},
		"servers":  []any{map[string]any{"url": "/api/v1"}},
		"tags":     tagList,
		"paths":    paths,
		"security": []any{map[string]any{"bearer": []any{}}},
		"components": map[string]any{"securitySchemes": map[string]any{
			"bearer": map[string]any{"type": "http", "scheme": "bearer", "description": "API token created under Settings, or with api_tokens.create"},
		}},
	}
}

const mcpInstructions = `Forest is a self-hosted device management server for Macs, iPhones, iPads, Android devices, Windows PCs and Linux machines.

Concepts: a device is managed through one or more channels (apple, windows, android, agent). Groups collect devices (static, or dynamic by rule; "all" is every device). Policies are platform-neutral settings assigned to groups; each channel enforces what its platform supports and reports the rest as unsupported (see policies_capabilities). Commands are one-off actions sent to devices (devices_command); they are asynchronous, so read the command again for its result.

Start with setup_guides to see what is configured and what is left to do, and devices_summary / devices_list for the fleet. Wipe, unenroll and delete operations cannot be undone: confirm with the person first.`

// mcpHandler serves the registry as MCP tools over streamable HTTP. It is
// stateless so any replica can answer any request.
func (s *Server) mcpHandler() http.Handler {
	type toolDef struct {
		o      *op.Operation
		schema json.RawMessage
	}
	var defs []toolDef
	for _, o := range s.Registry.All() {
		if o.NoMCP {
			continue
		}
		schema, err := json.Marshal(o.InSchema)
		if err != nil {
			panic(err)
		}
		defs = append(defs, toolDef{o, schema})
	}
	build := func(r *http.Request) *mcp.Server {
		actor := op.ActorFrom(r.Context())
		srv := mcp.NewServer(&mcp.Implementation{Name: "forest-mdm", Title: "Forest MDM", Version: app.Version},
			&mcp.ServerOptions{Instructions: mcpInstructions})
		for _, d := range defs {
			o := d.o
			if !actor.Role.Allows(o.Role) {
				continue // tools the token cannot call are not offered
			}
			desc := o.Summary
			if o.Description != "" {
				desc += ". " + o.Description
			}
			destructive := o.Destructive
			tool := &mcp.Tool{Name: o.ToolName(), Title: o.Summary, Description: desc, InputSchema: d.schema,
				Annotations: &mcp.ToolAnnotations{ReadOnlyHint: o.ReadOnly(), DestructiveHint: &destructive, IdempotentHint: o.ReadOnly() || o.Method == "PUT" || o.Method == "DELETE", OpenWorldHint: ptr(false)}}
			srv.AddTool(tool, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				ctx = op.WithActor(ctx, actor)
				out, err := s.invoke(ctx, o, func(in any) error {
					if len(req.Params.Arguments) == 0 {
						return nil
					}
					dec := json.NewDecoder(strings.NewReader(string(req.Params.Arguments)))
					dec.DisallowUnknownFields()
					if err := dec.Decode(in); err != nil {
						return op.BadRequest("invalid arguments: %s", cleanJSONError(err))
					}
					return nil
				})
				if err != nil {
					return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}, nil
				}
				return toolResult(out), nil
			})
		}
		return srv
	}
	h := mcp.NewStreamableHTTPHandler(build, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a := op.ActorFrom(r.Context()); a.Type != "token" && a.Type != "user" {
			w.Header().Set("WWW-Authenticate", `Bearer realm="forest"`)
			writeError(w, op.Errorf(401, "unauthorized", "send an API token as Authorization: Bearer <token>; create one under Settings"))
			return
		}
		h.ServeHTTP(w, r)
	})
}

func ptr[T any](v T) *T { return &v }

func toolResult(out any) *mcp.CallToolResult {
	switch v := out.(type) {
	case op.Empty:
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "done"}}}
	case *op.File:
		text := string(v.Data)
		if !utf8.Valid(v.Data) {
			text = "base64:" + base64.StdEncoding.EncodeToString(v.Data)
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: v.Name + " (" + v.ContentType + ")\n" + text}}}
	}
	b, err := json.Marshal(out)
	if err != nil {
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}, StructuredContent: json.RawMessage(b)}
}
