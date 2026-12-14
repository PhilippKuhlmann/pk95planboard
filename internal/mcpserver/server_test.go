package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"pk95planboard/internal/api"
	"pk95planboard/internal/store"
)

const testToken = "test-token-0123456789-0123456789-abcdef"

// bearer adds the token to every request of the MCP client.
type bearer struct{ token string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

func newServer(t *testing.T) *httptest.Server {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	a := api.New(api.Deps{Version: "test", Token: testToken, Store: st})
	srv := httptest.NewServer(New(Config{Version: "test", Token: testToken, API: a, Auth: a.ValidBearer}))
	t.Cleanup(srv.Close)
	return srv
}

func connect(t *testing.T, srv *httptest.Server) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: srv.URL,
		HTTPClient: &http.Client{Transport: bearer{testToken}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// call runs a tool; wantErr says whether it should answer with an error.
func call(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any, wantErr bool) string {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	if res.IsError != wantErr {
		t.Fatalf("%s: IsError = %v, want %v: %s", name, res.IsError, wantErr, text)
	}
	return text
}

func decodeInto[T any](t *testing.T, text string) T {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(text), &v); err != nil {
		t.Fatalf("decode %q: %v", text, err)
	}
	return v
}

func TestNeedsToken(t *testing.T) {
	srv := newServer(t)
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	for _, auth := range []string{"", "Bearer wrong-token-0123456789-0123456789"} {
		req, _ := http.NewRequest(http.MethodPost, srv.URL, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusUnauthorized {
			t.Errorf("auth %q: status %d, want 401", auth, res.StatusCode)
		}
	}
}

func TestTools(t *testing.T) {
	cs := connect(t, newServer(t))
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]*mcp.Tool{}
	for _, tool := range res.Tools {
		got[tool.Name] = tool
	}
	for _, name := range []string{"get_board", "get_card", "create_card", "update_card", "move_card", "delete_card",
		"list_products", "create_product", "update_product", "delete_product", "list_columns"} {
		if got[name] == nil {
			t.Errorf("tool %s missing", name)
		}
	}
	if len(got) != 11 {
		t.Errorf("%d tools, want 11", len(got))
	}
	if !got["get_board"].Annotations.ReadOnlyHint || !*got["delete_card"].Annotations.DestructiveHint {
		t.Error("annotations: get_board must be read-only, delete_card destructive")
	}
}

func TestWorkflow(t *testing.T) {
	cs := connect(t, newServer(t))

	// a product gets a colour of its own
	p1 := decodeInto[productEntry](t, call(t, cs, "create_product", map[string]any{"name": "Kundenportal"}, false))
	p2 := decodeInto[productEntry](t, call(t, cs, "create_product", map[string]any{"name": "Muster Shop"}, false))
	if p1.Color == p2.Color {
		t.Errorf("both products got colour %s", p1.Color)
	}
	if msg := call(t, cs, "create_product", map[string]any{"name": "kundenportal"}, true); !strings.Contains(msg, "gibt es schon") {
		t.Errorf("duplicate product: %s", msg)
	}

	// cards by product name, default column, labels and checklist
	c := decodeInto[cardDetail](t, call(t, cs, "create_card", map[string]any{"title": "Checkout mit PayPal",
		"product": "muster shop", "kind": "feature", "priority": "high", "labels": []string{"Zahlung"},
		"checklist": []map[string]any{{"text": "Sandbox testen"}, {"text": "Doku", "done": true}}}, false))
	if c.Column != "Ideen" || c.Product != "Muster Shop" || len(c.Checklist) != 2 || c.Priority != "high" {
		t.Errorf("created card: %+v", c)
	}
	other := decodeInto[cardDetail](t, call(t, cs, "create_card", map[string]any{"title": "Login", "column": "Geplant",
		"product": "Kundenportal"}, false))

	// the API's validation comes through, worded for the tool's parameters
	msg := call(t, cs, "create_card", map[string]any{"title": " ", "due": "morgen"}, true)
	if !strings.Contains(msg, "title: Bitte einen Titel eingeben.") || !strings.Contains(msg, "due:") {
		t.Errorf("validation: %s", msg)
	}
	if msg := call(t, cs, "create_card", map[string]any{"title": "x", "column": "Backlog"}, true); !strings.Contains(msg, "„Ideen“") {
		t.Errorf("unknown column should list the columns: %s", msg)
	}

	// board filters
	b := decodeInto[boardView](t, call(t, cs, "get_board", map[string]any{"product": "Muster Shop"}, false))
	if len(b.Columns) != len(store.DefaultColumns) || len(b.Columns[0].Cards) != 1 || len(b.Columns[1].Cards) != 0 ||
		b.Columns[1].Count != 1 || b.Columns[0].Cards[0].Checklist != "1/2" {
		t.Errorf("filtered board: %+v", b.Columns)
	}
	b = decodeInto[boardView](t, call(t, cs, "get_board", map[string]any{"query": "paypal", "column": "Ideen"}, false))
	if len(b.Columns) != 1 || len(b.Columns[0].Cards) != 1 {
		t.Errorf("query: %+v", b.Columns)
	}

	// update keeps what is left out; an empty product removes it
	u := decodeInto[cardDetail](t, call(t, cs, "update_card", map[string]any{"id": c.ID, "labels": []string{},
		"product": "", "due": "2027-01-31"}, false))
	if u.Title != c.Title || len(u.Labels) != 0 || u.Product != "" || u.Due != "2027-01-31" || len(u.Checklist) != 2 {
		t.Errorf("updated card: %+v", u)
	}

	// moving: position, WIP note, done column
	call(t, cs, "move_card", map[string]any{"id": c.ID, "column": "Geplant", "position": 0}, false)
	g := decodeInto[boardView](t, call(t, cs, "get_board", map[string]any{"column": "Geplant"}, false))
	if ids := g.Columns[0].Cards; len(ids) != 2 || ids[0].ID != c.ID || ids[1].ID != other.ID {
		t.Errorf("order in Geplant: %+v", ids)
	}
	for i := 0; i < 3; i++ {
		x := decodeInto[cardDetail](t, call(t, cs, "create_card", map[string]any{"title": "Arbeit", "column": "In Arbeit"}, false))
		if x.Note != "" {
			t.Errorf("note before the limit: %s", x.Note)
		}
	}
	m := decodeInto[cardDetail](t, call(t, cs, "move_card", map[string]any{"id": other.ID, "column": "in arbeit"}, false))
	if !strings.Contains(m.Note, "WIP-Limit ist 3") {
		t.Errorf("WIP note missing: %+v", m)
	}
	d := decodeInto[cardDetail](t, call(t, cs, "move_card", map[string]any{"id": c.ID, "column": "Fertig"}, false))
	if d.Done == "" {
		t.Errorf("card in the done column has no done time: %+v", d)
	}

	// products with counts; archiving hides the cards from the board
	pl := decodeInto[struct {
		Products []productEntry `json:"products"`
	}](t, call(t, cs, "list_products", nil, false))
	if len(pl.Products) != 2 || pl.Products[0].Open != 1 {
		t.Errorf("products: %+v", pl.Products)
	}
	call(t, cs, "update_product", map[string]any{"product": "Kundenportal", "archived": true}, false)
	b = decodeInto[boardView](t, call(t, cs, "get_board", map[string]any{"column": "In Arbeit"}, false))
	if len(b.Columns[0].Cards) != 3 || b.Columns[0].Count != 4 {
		t.Errorf("archived product's card still shown: %+v", b.Columns[0])
	}

	// deleting
	call(t, cs, "delete_card", map[string]any{"id": c.ID}, false)
	if msg := call(t, cs, "get_card", map[string]any{"id": c.ID}, true); !strings.Contains(msg, "gibt es nicht") {
		t.Errorf("deleted card: %s", msg)
	}
	call(t, cs, "delete_product", map[string]any{"product": "Kundenportal"}, false)
	if g := decodeInto[cardDetail](t, call(t, cs, "get_card", map[string]any{"id": other.ID}, false)); g.Product != "" {
		t.Errorf("card keeps a deleted product: %+v", g)
	}
	if msg := call(t, cs, "update_card", map[string]any{"id": other.ID}, true); !strings.Contains(msg, "Nichts zu ändern") {
		t.Errorf("empty update: %s", msg)
	}
}

func TestDoneLimit(t *testing.T) {
	cs := connect(t, newServer(t))
	for i := 0; i < 5; i++ {
		call(t, cs, "create_card", map[string]any{"title": "Erledigt", "column": "Fertig"}, false)
	}
	b := decodeInto[boardView](t, call(t, cs, "get_board", map[string]any{"column": "Fertig", "done_limit": 2}, false))
	if col := b.Columns[0]; len(col.Cards) != 2 || col.Omitted != 3 || col.Count != 5 {
		t.Errorf("done limit: %+v", col)
	}
	b = decodeInto[boardView](t, call(t, cs, "get_board", map[string]any{"column": "Fertig", "done_limit": 0}, false))
	if len(b.Columns[0].Cards) != 5 {
		t.Errorf("done_limit 0 should show all: %+v", b.Columns[0])
	}
}
