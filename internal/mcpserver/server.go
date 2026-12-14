// Package mcpserver offers the board to AI assistants over the Model Context Protocol: Streamable
// HTTP at /mcp, guarded by the API token. The tools call the JSON API in-process with that token,
// so they share its validation and rules.
package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const maxBody = 1 << 20

const instructions = `PK95 PlanBoard is a Kanban board for planning features and products.
Cards sit in columns, left to right is the workflow; cards in a column marked done count as finished.
A card may belong to a product. Start with get_board for an overview and get_card for one card's details.
Columns and products are referenced by name or id. The board's content is German: write titles,
descriptions and labels in German unless the user asks otherwise. WIP limits are soft: a move past one
succeeds and the result says so.`

// Config wires the server to the API.
type Config struct {
	Version string
	// Token is the API token the tools call the API with.
	Token string
	// API is the JSON API (api.API).
	API http.Handler
	// Auth checks the bearer token of an MCP request (api.API.ValidBearer).
	Auth func(*http.Request) bool
}

// Server is the /mcp endpoint.
type Server struct {
	api   http.Handler
	token string
	auth  func(*http.Request) bool
	now   func() time.Time
	mcp   http.Handler
}

// New builds the endpoint and its tools.
func New(c Config) *Server {
	s := &Server{api: c.API, token: c.Token, auth: c.Auth, now: time.Now}
	srv := mcp.NewServer(&mcp.Implementation{Name: "pk95planboard", Title: "PK95 PlanBoard", Version: c.Version},
		&mcp.ServerOptions{Instructions: instructions})
	s.addTools(srv)
	s.mcp = mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, &mcp.StreamableHTTPOptions{
		Stateless:    true,
		JSONResponse: true,
		// Every request needs the bearer token, which a DNS-rebinding page cannot know; the
		// check would refuse a reverse proxy on the same host.
		DisableLocalhostProtection: true,
	})
	return s
}

// ServeHTTP admits only requests with the API token.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !s.auth(r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="pk95planboard"`)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"Nicht angemeldet."}` + "\n"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	s.mcp.ServeHTTP(w, r)
}

// apiError is an error answer of the API, worded for the assistant.
type apiError struct {
	Status int
	Msg    string
	Fields map[string]string
}

// The API's field names that the tools call differently.
var fieldNames = map[string]string{"column_id": "column", "product_id": "product"}

func (e *apiError) Error() string {
	if len(e.Fields) == 0 {
		return e.Msg
	}
	keys := make([]string, 0, len(e.Fields))
	for k := range e.Fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		name := k
		if n, ok := fieldNames[k]; ok {
			name = n
		}
		parts = append(parts, name+": "+e.Fields[k])
	}
	return e.Msg + " " + strings.Join(parts, "; ")
}

// call runs one API request in-process and decodes a successful answer into out.
func (s *Server) call(ctx context.Context, method, path string, body, out any) error {
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			return err
		}
	}
	req := httptest.NewRequestWithContext(ctx, method, path, &buf)
	req.Header.Set("Authorization", "Bearer "+s.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	s.api.ServeHTTP(rec, req)
	if rec.Code >= 300 {
		var e struct {
			Error  string            `json:"error"`
			Fields map[string]string `json:"fields"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &e)
		if e.Error == "" {
			e.Error = fmt.Sprintf("Die API antwortet mit Status %d.", rec.Code)
		}
		return &apiError{Status: rec.Code, Msg: e.Error, Fields: e.Fields}
	}
	if out != nil && rec.Body.Len() > 0 {
		return json.Unmarshal(rec.Body.Bytes(), out)
	}
	return nil
}

// result answers a tool call with v as JSON text.
func result(v any) (*mcp.CallToolResult, any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, nil, err
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}, nil, nil
}

// stamp formats a Unix time for the assistant; 0 is empty.
func (s *Server) stamp(t int64) string {
	if t == 0 {
		return ""
	}
	return time.Unix(t, 0).In(s.now().Location()).Format("2006-01-02 15:04")
}
