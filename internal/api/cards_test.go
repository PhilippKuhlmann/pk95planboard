package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"

	"pk95planboard/internal/store"
)

const testToken = "test-token-0123456789-0123456789-abcdef"

func newAPI(t *testing.T) *API {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return New(Deps{Version: "test", Token: testToken, Store: st})
}

// do sends a JSON request with the token and decodes the answer into out (if not nil).
func do(t *testing.T, a *API, method, path string, body any, out any) int {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	r := httptest.NewRequest(method, path, &buf)
	r.Header.Set("Authorization", "Bearer "+testToken)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatalf("%s %s: decode %q: %v", method, path, w.Body.String(), err)
		}
	}
	return w.Code
}

// items builds a checklist; a leading + marks an item as done.
func items(texts ...string) []store.CheckItem {
	list := make([]store.CheckItem, 0, len(texts))
	for _, s := range texts {
		done := s[0] == '+'
		if done {
			s = s[1:]
		}
		list = append(list, store.CheckItem{Text: s, Done: done})
	}
	return list
}

func newCard(t *testing.T, a *API, body map[string]any) store.Card {
	t.Helper()
	if body["column_id"] == nil {
		body["column_id"] = 1 // the first default column
	}
	var c store.Card
	if code := do(t, a, "POST", "/api/cards", body, &c); code != http.StatusCreated {
		t.Fatalf("create: %d", code)
	}
	return c
}

func put(t *testing.T, a *API, id int64, body map[string]any, want int) (store.Card, map[string]any) {
	t.Helper()
	var raw json.RawMessage
	code := do(t, a, "PUT", "/api/cards/"+itoa(id), body, &raw)
	if code != want {
		t.Fatalf("update %v: status %d, want %d: %s", body, code, want, raw)
	}
	var c store.Card
	var m map[string]any
	_ = json.Unmarshal(raw, &c)
	_ = json.Unmarshal(raw, &m)
	return c, m
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// A tab that opened the card before someone else changed it must not undo that change.
func TestUpdateKeepsChangesMadeElsewhere(t *testing.T) {
	a := newAPI(t)
	c := newCard(t, a, map[string]any{"title": "Anmeldung", "description": "alt"})

	// someone else (an assistant over MCP, without base) changes the description
	put(t, a, c.ID, map[string]any{"description": "vom Assistenten"}, http.StatusOK)

	// the old tab changes the title only and says what it started from
	got, _ := put(t, a, c.ID, map[string]any{"title": "Anmeldung mit Passkey", "base": map[string]any{"title": "Anmeldung"}}, http.StatusOK)
	if got.Title != "Anmeldung mit Passkey" || got.Description != "vom Assistenten" {
		t.Fatalf("got title %q, description %q", got.Title, got.Description)
	}
}

// The same field changed in two places: refused, nothing saved, the other version comes back.
func TestUpdateConflictOnSameField(t *testing.T) {
	a := newAPI(t)
	c := newCard(t, a, map[string]any{"title": "Anmeldung", "description": "alt"})
	put(t, a, c.ID, map[string]any{"description": "vom Assistenten"}, http.StatusOK)

	_, m := put(t, a, c.ID, map[string]any{"description": "aus dem Browser", "title": "Neu",
		"base": map[string]any{"description": "alt", "title": "Anmeldung"}}, http.StatusConflict)
	conflicts, _ := m["conflicts"].(map[string]any)
	if conflicts["description"] != "vom Assistenten" || len(conflicts) != 1 {
		t.Fatalf("conflicts = %v", m["conflicts"])
	}
	if card, _ := m["card"].(map[string]any); card["description"] != "vom Assistenten" || card["title"] != "Anmeldung" {
		t.Fatalf("card in the answer = %v", m["card"])
	}
	var now store.Card
	do(t, a, "GET", "/api/cards/"+itoa(c.ID), nil, &now)
	if now.Title != "Anmeldung" || now.Description != "vom Assistenten" {
		t.Fatalf("saved despite the conflict: %q / %q", now.Title, now.Description)
	}
}

// Both sides made the same change: no conflict.
func TestUpdateSameChangeIsNoConflict(t *testing.T) {
	a := newAPI(t)
	c := newCard(t, a, map[string]any{"title": "Anmeldung", "priority": "normal"})
	put(t, a, c.ID, map[string]any{"priority": "high"}, http.StatusOK)
	got, _ := put(t, a, c.ID, map[string]any{"priority": "high", "base": map[string]any{"priority": "normal"}}, http.StatusOK)
	if got.Priority != "high" {
		t.Fatalf("priority %q", got.Priority)
	}
}

// Ticking one item must not undo the tick of another, made elsewhere in the meantime.
func TestUpdateMergesChecklist(t *testing.T) {
	a := newAPI(t)
	start := items("A", "B", "C")
	c := newCard(t, a, map[string]any{"title": "Demo", "checklist": start})

	// elsewhere: A ticked, D added (a client without base replaces the whole list)
	put(t, a, c.ID, map[string]any{"checklist": items("+A", "B", "C", "D")}, http.StatusOK)

	// old tab: B ticked, C removed, E added
	got, _ := put(t, a, c.ID, map[string]any{"checklist": items("A", "+B", "E"), "base": map[string]any{"checklist": start}}, http.StatusOK)
	want := items("+A", "+B", "D", "E")
	if !sameItems(got.Checklist, want) {
		t.Fatalf("checklist = %v, want %v", got.Checklist, want)
	}
}

// Removing an item someone else has just ticked is a conflict.
func TestUpdateChecklistConflict(t *testing.T) {
	a := newAPI(t)
	start := items("A", "B")
	c := newCard(t, a, map[string]any{"title": "Demo", "checklist": start})
	put(t, a, c.ID, map[string]any{"checklist": items("+A", "B")}, http.StatusOK)

	_, m := put(t, a, c.ID, map[string]any{"checklist": items("B"), "base": map[string]any{"checklist": start}}, http.StatusConflict)
	if conflicts, _ := m["conflicts"].(map[string]any); conflicts["checklist"] == nil {
		t.Fatalf("conflicts = %v", m["conflicts"])
	}
}

// Without base (the MCP tools, older clients) an update sets the fields it sends, as before.
func TestUpdateWithoutBaseOverwrites(t *testing.T) {
	a := newAPI(t)
	c := newCard(t, a, map[string]any{"title": "Anmeldung", "checklist": items("A", "B")})
	put(t, a, c.ID, map[string]any{"title": "Zwischenstand"}, http.StatusOK)
	got, _ := put(t, a, c.ID, map[string]any{"title": "Endstand", "checklist": items("X")}, http.StatusOK)
	if got.Title != "Endstand" || !sameItems(got.Checklist, items("X")) {
		t.Fatalf("got %q %v", got.Title, got.Checklist)
	}
}

func sameItems(a, b []store.CheckItem) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Many tabs tick different items at the same time from the same starting state: every tick survives.
func TestUpdateConcurrentTicks(t *testing.T) {
	a := newAPI(t)
	const n = 12
	texts := make([]string, n)
	for i := range texts {
		texts[i] = "Punkt " + itoa(int64(i))
	}
	start := items(texts...)
	c := newCard(t, a, map[string]any{"title": "Viele", "checklist": start})

	var wg sync.WaitGroup
	errs := make(chan string, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			mine := items(texts...)
			mine[i].Done = true
			var raw json.RawMessage
			if code := do(t, a, "PUT", "/api/cards/"+itoa(c.ID), map[string]any{"checklist": mine, "base": map[string]any{"checklist": start}}, &raw); code != http.StatusOK {
				errs <- string(raw)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Error(e)
	}
	var got store.Card
	do(t, a, "GET", "/api/cards/"+itoa(c.ID), nil, &got)
	for _, it := range got.Checklist {
		if !it.Done {
			t.Fatalf("lost a tick: %v", got.Checklist)
		}
	}
	if len(got.Checklist) != n {
		t.Fatalf("checklist = %v", got.Checklist)
	}
}

// Items with the same text are told apart by their order.
func TestMergeChecklistSameText(t *testing.T) {
	base := items("Test", "Test")
	got, ok := mergeChecklist(base, items("Test", "+Test"), items("+Test", "Test"))
	if !ok || !sameItems(got, items("+Test", "+Test")) {
		t.Fatalf("got %v, %v", got, ok)
	}
}
