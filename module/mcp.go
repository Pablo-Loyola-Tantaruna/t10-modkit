package module

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"

	"github.com/tactenai/t10-modkit/mcpserver"
)

// Tool is one agent tool. Run gets the person the agent acts for, never the agent's own rights.
type Tool struct {
	Name, Description string
	// Action is the delegated action calling it needs, such as crm:read. It must be in the
	// catalog's agent block, the one place a module says what its tools need.
	Action string
	// ReadOnly tells harnesses the tool changes nothing.
	ReadOnly bool
	Schema   map[string]any
	// Meta is listed as the tool's _meta: the ontology's generated tools name
	// their module and role there.
	Meta map[string]any
	Run  func(ctx context.Context, c Caller, args json.RawMessage) (any, error)
	// result answers the MCP result itself, for the ontology's generated tools.
	result func(ctx context.Context, c Caller, args json.RawMessage) map[string]any
}

// tools are the module's own tools, then its ontology's.
func (m *Module) tools() []Tool { return append(slices.Clip(m.Tools), m.ontologyTools()...) }

// ErrBadArguments is what Run returns when the arguments don't fit; Args returns it for you.
var ErrBadArguments = errors.New("the arguments don't fit this tool")

// Args decodes a tool's arguments into A, refusing fields it doesn't know.
func Args[A any](run func(ctx context.Context, c Caller, a A) (any, error)) func(context.Context, Caller, json.RawMessage) (any, error) {
	return func(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
		var a A
		if len(bytes.TrimSpace(raw)) > 0 && string(bytes.TrimSpace(raw)) != "null" {
			d := json.NewDecoder(bytes.NewReader(raw))
			d.DisallowUnknownFields()
			if d.Decode(&a) != nil {
				return nil, ErrBadArguments
			}
		}
		return run(ctx, c, a)
	}
}

// Schema is a tool's input schema: an object with these properties, no others.
func Schema(required []string, properties map[string]any) map[string]any {
	if required == nil {
		required = []string{}
	}
	return map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false}
}

// The tools side of MCP over Streamable HTTP, with no session and no stream. Harnesses reach
// it only through ai-gateway-tools, with a delegated token for the person they act for.

// mcp serves the tools at /mcp.
func (m *Module) mcp() *mcpserver.Server {
	return mcpserver.New(mcpserver.Options{
		Name: m.Service, Version: "1", Admit: m.admit,
		Tools: func(context.Context) ([]map[string]any, error) {
			listed := []map[string]any{}
			for _, t := range m.tools() {
				entry := map[string]any{"name": t.Name, "description": t.Description, "inputSchema": t.Schema,
					"annotations": map[string]any{"readOnlyHint": t.ReadOnly}}
				if len(t.Meta) > 0 {
					entry["_meta"] = t.Meta
				}
				listed = append(listed, entry)
			}
			return listed, nil
		},
		Call: m.call,
	})
}

// admitted is what admit found out about a tool call.
type admitted struct {
	caller Caller
	// tool is nil for a tool the module doesn't have.
	tool *Tool
	// unavailable says the person's access couldn't be checked.
	unavailable bool
}

type admittedKey struct{}

// admit checks a tool call's token before anything says whether the tool exists.
// Listing needs none: harnesses list at startup with no user, and the list holds
// nothing about a tenant.
func (m *Module) admit(w http.ResponseWriter, r *http.Request, message *mcpserver.Message) (context.Context, bool) {
	if message.Method != "tools/call" {
		return r.Context(), true
	}
	tools := m.tools()
	i := slices.IndexFunc(tools, func(t Tool) bool { return t.Name == message.Name })
	// For an unknown tool, check against the first tool's action.
	action := m.ID + ":read"
	if i >= 0 {
		action = tools[i].Action
	} else if len(tools) > 0 {
		action = tools[0].Action
	}
	c, err := m.Access.Agent(r.Context(), r.Header.Get("Authorization"), action)
	if errors.Is(err, ErrUnauthorized) || errors.Is(err, ErrForbidden) {
		Refuse(w, err)
		return nil, false
	}
	a := admitted{caller: c, unavailable: err != nil}
	if i >= 0 {
		a.tool = &tools[i]
	}
	return context.WithValue(r.Context(), admittedKey{}, a), true
}

func (m *Module) call(ctx context.Context, name string, args json.RawMessage) (any, error) {
	a, ok := ctx.Value(admittedKey{}).(admitted)
	if !ok || a.unavailable {
		return toolFailure("unavailable", "this person's access couldn't be checked; try again shortly"), nil
	}
	if a.tool == nil {
		return nil, mcpserver.UnknownTool
	}
	if a.tool.result != nil {
		return a.tool.result(ctx, a.caller, args), nil
	}
	out, err := a.tool.Run(ctx, a.caller, args)
	if errors.Is(err, ErrBadArguments) {
		return toolFailure("invalid_arguments", "check the arguments against the tool's schema; don't repeat the same call"), nil
	}
	if err != nil {
		slog.Error("tool failed", "tool", name, "error", err)
		return toolFailure("unavailable", "the "+m.ID+" module couldn't answer; try again shortly"), nil
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return toolFailure("internal_error", "something went wrong"), nil
	}
	// Marked as data, since people wrote the text in it. json.Marshal escapes <, so the text
	// can't close the tag.
	return map[string]any{"content": []map[string]any{{"type": "text",
		"text": "<module_record module=\"" + m.ID + "\">\n" + string(encoded) + "\n</module_record>"}}}, nil
}

func toolFailure(code, text string) map[string]any {
	return map[string]any{"isError": true, "content": []map[string]any{{"type": "text", "text": code + ": " + text}}}
}
