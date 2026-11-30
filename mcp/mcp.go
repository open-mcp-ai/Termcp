// Package mcp is the slice of the Model Context Protocol this project uses,
// written out rather than depended on.
//
// # Why this exists
//
// termcp's MCP surface is one tool and one prompt. For that it pulled in a
// library whose type package alone costs ~2.5 MB — JSON Schema validation, type
// coercion, URI templates — none of which this project calls. Holding a
// dependency whose useful fraction is three structs made every integration pay
// for the rest.
//
// # What is here
//
// Exactly what this project needs, and no more:
//
//   - the request/response shapes of a tool call and a prompt get;
//   - the content blocks a result carries (text only — termcp has no images or
//     audio, and inventing support would be inventing behaviour);
//   - tool and prompt descriptors, with the option setters used at registration;
//   - the JSON-RPC envelopes both transports move.
//
// # What is deliberately absent
//
// Sampling, elicitation, tasks, resource templates, subscriptions, schema
// validation and the annotation vocabulary. Adding one is a small change when
// something needs it — the point is that the absence is a decision rather than an
// oversight.
//
// RESOURCES ARE PARTLY HERE, and only as a REGISTRATION SURFACE: OnMethod accepts
// resources/list and resources/read, and the capability is advertised from what is
// registered. What stays absent is the part with no producer — templates, subscribe,
// and update notifications — because a server that claims them and never sends one
// leaves the client waiting.
//
// # Compatibility
//
// The names mirror the vocabulary of the MCP specification, so a reader who knows
// the spec can find their way here without a translation table. Where this
// project renamed something, the comment says which spec field it is.
package mcp

import (
	"encoding/json"
	"strconv"
	"strings"
)

// ProtocolVersion is what this server answers an initialize with.
//
// It is the version this implementation speaks, not a range: a client that asks
// for something else is answered with this one, which the specification allows
// and which is honest about what the server can do.
const ProtocolVersion = "2025-06-18"

// JSON-RPC error codes.
const (
	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternalError  = -32603
)

// --- wire envelopes ---

// Request is one inbound JSON-RPC frame.
type Request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// Response is one outbound JSON-RPC frame: result or error, never both.
type Response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// Notification is a frame with no id: the sender wants no answer.
type Notification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

// RPCError is the error member of a failed Response.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func (e *RPCError) Error() string { return e.Message }

// IDString renders a request id for a map key. A JSON id is either a number or a
// string, and the two spellings of the same value are different ids.
func IDString(id json.RawMessage) string {
	if len(id) == 0 {
		return ""
	}
	s := strings.TrimSpace(string(id))
	if s == "null" {
		return ""
	}
	if unq, err := strconv.Unquote(s); err == nil {
		return unq
	}
	return s
}

// --- content ---

// Content is one block of a tool result or prompt message.
//
// ONE STRUCT, NOT THE SPEC'S UNION INTERFACE. The union is what the protocol
// describes (text | image | audio | resource), and an interface would be the literal
// shape of it — but an interface cannot be filled in by encoding/json, so every client
// of this package would need a custom unmarshaller to read a result it did not build.
// A struct with every field optional decodes both ways and round-trips: the fields that
// belong to the block's Type are the ones set, and MarshalJSON decides which of them go
// on the wire. It used to carry text only, which was a property of what this server
// produced, not of the protocol — and an image from a peer MCP server is exactly the
// case that ended that (a folded "[image: image/jpeg, 10.4 KB base64]" place-holder is
// not a picture to any model).
type Content struct {
	Type string `json:"type"`
	// Text is the payload of a text block.
	Text string `json:"text,omitempty"`
	// MimeType and Data are the payload of an image (or audio) block. Data is
	// base64 as the peer sent it: this package moves bytes, it does not interpret
	// them.
	MIMEType string `json:"mimeType,omitempty"`
	Data     string `json:"data,omitempty"`
}

// MarshalJSON keeps Type populated even when a caller built the block by hand (the
// common case here), and keeps a text block from carrying empty image keys and an
// image block from carrying an empty `text` — a client that renders one field would
// otherwise show the other as a blank line.
func (c Content) MarshalJSON() ([]byte, error) {
	if c.MIMEType != "" || c.Data != "" {
		type image struct {
			Type     string `json:"type"`
			MIMEType string `json:"mimeType"`
			Data     string `json:"data"`
		}
		typ := c.Type
		if typ == "" {
			typ = "image"
		}
		return json.Marshal(image{Type: typ, MIMEType: c.MIMEType, Data: c.Data})
	}
	type text struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	typ := c.Type
	if typ == "" {
		typ = "text"
	}
	return json.Marshal(text{Type: typ, Text: c.Text})
}

// NewTextContent builds a text block.
func NewTextContent(text string) Content { return Content{Type: "text", Text: text} }

// NewImageContent builds an image block. data is base64, unvalidated: it came from a
// peer and is being handed to a client that will decode it or refuse it.
func NewImageContent(mimeType, data string) Content {
	return NewTypedContent("image", mimeType, data)
}

// NewTypedContent builds a data block of the type the peer used. The protocol has two
// (`image`, `audio`) and a client renders each differently, so the type is carried
// rather than assumed: an audio clip labelled `image` is a broken picture.
func NewTypedContent(typ, mimeType, data string) Content {
	if typ == "" {
		typ = "image"
	}
	return Content{Type: typ, MIMEType: mimeType, Data: data}
}

// --- tool calls ---

// CallToolRequest is an inbound tools/call.
type CallToolRequest struct {
	Params CallToolParams `json:"params"`
}

// CallToolParams is the parameters of a tools/call: which tool, and its arguments.
type CallToolParams struct {
	Name      string `json:"name"`
	Arguments any    `json:"arguments,omitempty"`
	// Meta is the request's _meta object. Kept because the protocol puts
	// per-request metadata there and a client may send it; nothing here reads it.
	Meta map[string]any `json:"_meta,omitempty"`
}

// CallToolResult is the answer to a tools/call.
type CallToolResult struct {
	Content []Content `json:"content"`
	// StructuredContent is the machine-readable twin of Content, when a caller
	// asked for one. This project sets it only where it already had JSON.
	StructuredContent any `json:"structuredContent,omitempty"`
	// IsError marks a result the client should show as a failure. The MCP layer
	// distinguishes this from a JSON-RPC error: the call reached the tool, and the
	// tool reports failure in its own vocabulary.
	IsError bool `json:"isError,omitempty"`
}

// GetArguments returns the arguments map, or nil when the client sent none.
//
// THE TYPE ASSERTION IS THE WHOLE POINT: arguments arrive as whatever the client
// encoded, and a handler that assumed map[string]any would panic on a
// non-object. nil is the answer that makes a caller check.
func (r CallToolRequest) GetArguments() map[string]any {
	if args, ok := r.Params.Arguments.(map[string]any); ok {
		return args
	}
	return nil
}

// NewToolResultText is the common answer: one text block.
func NewToolResultText(text string) *CallToolResult {
	return &CallToolResult{Content: []Content{NewTextContent(text)}}
}

// NewToolResultError is a result the client must read as a failure.
func NewToolResultError(text string) *CallToolResult {
	return &CallToolResult{Content: []Content{NewTextContent(text)}, IsError: true}
}

// --- tool descriptors ---

// Tool is one entry of tools/list.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema ToolInputSchema `json:"inputSchema"`
	// Title is the spec's optional display name: a client renders it where a human
	// reads, and Description where a model does. It is separate from the annotation
	// object's own Title because the spec has both, and a client may read either.
	Title string `json:"title,omitempty"`
	// OutputSchema describes StructuredContent, when the tool produces one. Raw so a
	// server can pass its own document through without this package modelling JSON
	// Schema: the schema is the producer's claim about its own output, and re-encoding
	// it here would be a second opinion.
	OutputSchema json.RawMessage `json:"outputSchema,omitempty"`
	// Annotations is the spec's optional display hints. Passed through as given.
	Annotations *ToolAnnotation `json:"annotations,omitempty"`
}

// ToolInputSchema is a JSON Schema object describing a tool's arguments.
type ToolInputSchema struct {
	Type       string         `json:"type"`
	Properties map[string]any `json:"properties,omitempty"`
	Required   []string       `json:"required,omitempty"`
	Extra      map[string]any `json:"-"`
}

// MarshalJSON keeps any schema keywords this struct does not model.
func (s ToolInputSchema) MarshalJSON() ([]byte, error) {
	out := make(map[string]any, len(s.Extra)+3)
	for k, v := range s.Extra {
		out[k] = v
	}
	out["type"] = s.Type
	if len(s.Properties) > 0 {
		out["properties"] = s.Properties
	}
	if len(s.Required) > 0 {
		out["required"] = s.Required
	}
	return json.Marshal(out)
}

// ToolAnnotation is the spec's optional annotation object for a tool.
type ToolAnnotation struct {
	Title           string `json:"title,omitempty"`
	ReadOnlyHint    *bool  `json:"readOnlyHint,omitempty"`
	DestructiveHint *bool  `json:"destructiveHint,omitempty"`
	IdempotentHint  *bool  `json:"idempotentHint,omitempty"`
	OpenWorldHint   *bool  `json:"openWorldHint,omitempty"`
}

// ToolOption customises a Tool at construction.
type ToolOption func(*Tool)

// PropertyOption customises one property of a tool's input schema.
type PropertyOption func(map[string]any)

// NewTool builds a tool descriptor with a `type: object` input schema.
func NewTool(name string, opts ...ToolOption) Tool {
	t := Tool{
		Name:        name,
		InputSchema: ToolInputSchema{Type: "object", Properties: map[string]any{}},
	}
	for _, opt := range opts {
		opt(&t)
	}
	return t
}

// WithDescription sets the tool's description.
func WithDescription(s string) ToolOption {
	return func(t *Tool) { t.Description = s }
}

// WithTitle sets the tool's display name, which is what a person-facing client
// renders. It is not a substitute for the description: a model reads the description,
// a human reads the title, and a tool that sets one and not the other shows up in one
// of the two places unnamed.
func WithTitle(s string) ToolOption {
	return func(t *Tool) { t.Title = s }
}

// WithOutputSchema declares the shape of this tool's StructuredContent.
//
// It is passed through verbatim: the tool that produces the structure is the only
// thing that knows its shape, and a server re-encoding it here would drift. A tool
// with no StructuredContent must not set one — a schema describing output that never
// arrives is worse than no schema, because a client validates against it.
func WithOutputSchema(schema string) ToolOption {
	return func(t *Tool) {
		if strings.TrimSpace(schema) == "" {
			return
		}
		t.OutputSchema = json.RawMessage(schema)
	}
}

// WithToolAnnotation attaches the annotation object.
func WithToolAnnotation(a ToolAnnotation) ToolOption {
	return func(t *Tool) { t.Annotations = &a }
}

// WithString declares a string argument.
func WithString(name string, opts ...PropertyOption) ToolOption {
	return withProperty(name, "string", opts...)
}

// WithNumber declares a numeric argument.
func WithNumber(name string, opts ...PropertyOption) ToolOption {
	return withProperty(name, "number", opts...)
}

// WithBoolean declares a boolean argument.
func WithBoolean(name string, opts ...PropertyOption) ToolOption {
	return withProperty(name, "boolean", opts...)
}

// WithArray declares an array argument.
func WithArray(name string, opts ...PropertyOption) ToolOption {
	return withProperty(name, "array", opts...)
}

// WithObject declares an object argument.
func WithObject(name string, opts ...PropertyOption) ToolOption {
	return withProperty(name, "object", opts...)
}

func withProperty(name, typ string, opts ...PropertyOption) ToolOption {
	return func(t *Tool) {
		if t.InputSchema.Properties == nil {
			t.InputSchema.Properties = map[string]any{}
		}
		prop := map[string]any{"type": typ}
		for _, opt := range opts {
			opt(prop)
		}
		t.InputSchema.Properties[name] = prop
	}
}

// WithRequired is the option that actually records a required argument. It is
// separate from Required because the requirement belongs to the TOOL, not to one
// property's schema.
func WithRequired(name string) ToolOption {
	return func(t *Tool) { t.InputSchema.Required = append(t.InputSchema.Required, name) }
}

// Description sets a property's description.
func Description(s string) PropertyOption {
	return func(p map[string]any) { p["description"] = s }
}

// Enum restricts a property to the listed values.
func Enum(values ...string) PropertyOption {
	return func(p map[string]any) {
		any := make([]any, len(values))
		for i, v := range values {
			any[i] = v
		}
		p["enum"] = any
	}
}

// DefaultString sets a property's default.
func DefaultString(s string) PropertyOption {
	return func(p map[string]any) { p["default"] = s }
}

// DefaultNumber sets a property's numeric default.
func DefaultNumber(n float64) PropertyOption {
	return func(p map[string]any) { p["default"] = n }
}

// DefaultBool sets a property's boolean default.
func DefaultBool(b bool) PropertyOption {
	return func(p map[string]any) { p["default"] = b }
}

// Min sets a property's minimum.
func Min(n float64) PropertyOption {
	return func(p map[string]any) { p["minimum"] = n }
}

// Items describes an array property's element type.
func Items(items map[string]any) PropertyOption {
	return func(p map[string]any) { p["items"] = items }
}

// AdditionalProperties sets the schema keyword of the same name: either a bool
// or a schema that every extra property must match.
func AdditionalProperties(v any) PropertyOption {
	return func(p map[string]any) { p["additionalProperties"] = v }
}

// ArgumentDescription names one argument in a prompt's descriptor.
type ArgumentDescription struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required,omitempty"`
}

// WithArgument adds an argument to a prompt descriptor.
//
// The name is passed separately from the description because it is the key a
// prompt handler looks up. Both being strings, a positional (name, description)
// pair is one transposition away from a bug that compiles.
func WithArgument(name string, arg ArgumentDescription) PromptOption {
	return func(p *Prompt) {
		arg.Name = name
		p.Arguments = append(p.Arguments, arg)
	}
}

// WithPromptDescription sets a prompt's description.
func WithPromptDescription(s string) PromptOption {
	return func(p *Prompt) { p.Description = s }
}

// --- prompts ---

// Prompt is one entry of prompts/list.
type Prompt struct {
	Name        string                `json:"name"`
	Description string                `json:"description,omitempty"`
	Arguments   []ArgumentDescription `json:"arguments,omitempty"`
}

// PromptOption customises a Prompt at construction.
type PromptOption func(*Prompt)

// NewPrompt builds a prompt descriptor.
func NewPrompt(name string, opts ...PromptOption) Prompt {
	p := Prompt{Name: name}
	for _, opt := range opts {
		opt(&p)
	}
	return p
}

// RoleUser and RoleAssistant are the two roles a prompt message may carry.
const (
	RoleUser      = "user"
	RoleAssistant = "assistant"
)

// PromptMessage is one message of a prompt result.
type PromptMessage struct {
	Role    string  `json:"role"`
	Content Content `json:"content"`
}

// GetPromptRequest is an inbound prompts/get.
type GetPromptRequest struct {
	Params GetPromptParams `json:"params"`
}

// GetPromptParams is the parameters of a prompts/get.
type GetPromptParams struct {
	Name      string            `json:"name"`
	Arguments map[string]string `json:"arguments,omitempty"`
}

// GetPromptResult is the answer to a prompts/get.
type GetPromptResult struct {
	Description string          `json:"description,omitempty"`
	Messages    []PromptMessage `json:"messages"`
}

// --- initialize ---

// InitializeRequest is an inbound initialize.
type InitializeRequest struct {
	Params InitializeParams `json:"params"`
}

// InitializeParams is the client's half of the handshake.
type InitializeParams struct {
	ProtocolVersion string         `json:"protocolVersion"`
	Capabilities    map[string]any `json:"capabilities,omitempty"`
	ClientInfo      Implementation `json:"clientInfo"`
}

// InitializeResult is the server's half of the handshake.
type InitializeResult struct {
	ProtocolVersion string             `json:"protocolVersion"`
	Capabilities    ServerCapabilities `json:"capabilities"`
	ServerInfo      Implementation     `json:"serverInfo"`
	Instructions    string             `json:"instructions,omitempty"`
}

// Implementation names a client or a server.
type Implementation struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// ServerCapabilities says which optional surfaces this server offers.
type ServerCapabilities struct {
	Tools   *ListChangedCapability `json:"tools,omitempty"`
	Prompts *ListChangedCapability `json:"prompts,omitempty"`
	// Completions is advertised when the server answers completion/complete. It is an
	// empty object in the spec — the presence of the key IS the claim — and it is set
	// from the registered handler rather than by hand, so the capability cannot be
	// announced by a build that does not implement it.
	Completions *struct{} `json:"completions,omitempty"`
	// Resources is advertised when the server answers resources/list. Same rule: the
	// key is the promise, and it is filled in only when handlers exist for it.
	Resources *ResourcesCapability `json:"resources,omitempty"`
}

// ResourcesCapability says which resource features this server offers.
//
// Subscribe is not modelled on purpose: nothing here can push a resource update, and
// a client that subscribes to a server which never sends one waits for ever. Absent
// means "list and read only", which is exactly what an embedder that registers the two
// handlers gets.
type ResourcesCapability struct {
	// ListChanged is claimed only when the server can send the notification.
	ListChanged bool `json:"listChanged,omitempty"`
}

// ListChangedCapability is the only capability field this project sets.
type ListChangedCapability struct {
	ListChanged bool `json:"listChanged,omitempty"`
}

// --- list results ---

// ListToolsRequest is an inbound tools/list.
type ListToolsRequest struct {
	Params struct {
		Cursor string `json:"cursor,omitempty"`
	} `json:"params,omitempty"`
}

// ListToolsResult is the answer to a tools/list.
type ListToolsResult struct {
	Tools      []Tool `json:"tools"`
	NextCursor string `json:"nextCursor,omitempty"`
}
