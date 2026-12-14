package mcpserver

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"pk95planboard/internal/api"
	"pk95planboard/internal/store"
)

// ---------------------------------------------------------------- views

// cardSummary is one card in the board overview.
type cardSummary struct {
	ID        int64    `json:"id"`
	Title     string   `json:"title"`
	Kind      string   `json:"kind"`
	Priority  string   `json:"priority"`
	Product   string   `json:"product,omitempty"`
	Due       string   `json:"due,omitempty"`
	Release   string   `json:"release,omitempty"`
	Labels    []string `json:"labels,omitempty"`
	Checklist string   `json:"checklist,omitempty"` // done/total
	Done      string   `json:"done,omitempty"`      // when it reached a done column
}

// columnEntry is a column with its card count.
type columnEntry struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	WIPLimit int    `json:"wip_limit,omitempty"`
	Done     bool   `json:"done,omitempty"`
	Count    int    `json:"count"` // all cards in the column, filters aside
}

// columnView is a column of the board overview.
type columnView struct {
	columnEntry
	Cards   []cardSummary `json:"cards"`             // the cards the filters let through
	Omitted int           `json:"omitted,omitempty"` // older finished cards left out (done_limit)
}

type productRef struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Color    string `json:"color"`
	Archived bool   `json:"archived,omitempty"`
}

type boardView struct {
	Today    string       `json:"today"`
	Columns  []columnView `json:"columns"`
	Products []productRef `json:"products"`
}

// cardDetail is one card with everything.
type cardDetail struct {
	ID          int64             `json:"id"`
	Title       string            `json:"title"`
	Column      string            `json:"column"`
	ColumnID    int64             `json:"column_id"`
	Position    int               `json:"position"`
	Product     string            `json:"product,omitempty"`
	ProductID   int64             `json:"product_id,omitempty"`
	Kind        string            `json:"kind"`
	Priority    string            `json:"priority"`
	Due         string            `json:"due,omitempty"`
	Release     string            `json:"release,omitempty"`
	Labels      []string          `json:"labels"`
	Checklist   []store.CheckItem `json:"checklist"`
	Description string            `json:"description"`
	Created     string            `json:"created"`
	Updated     string            `json:"updated"`
	Done        string            `json:"done,omitempty"`
	Note        string            `json:"note,omitempty"`
}

func (s *Server) detail(b store.Board, c store.Card) cardDetail {
	d := cardDetail{ID: c.ID, Title: c.Title, ColumnID: c.ColumnID, Position: c.Position, ProductID: c.ProductID,
		Kind: c.Kind, Priority: c.Priority, Due: c.Due, Release: c.Release, Labels: c.Labels, Checklist: c.Checklist,
		Description: c.Description, Created: s.stamp(c.CreatedAt), Updated: s.stamp(c.UpdatedAt), Done: s.stamp(c.DoneAt)}
	for _, col := range b.Columns {
		if col.ID == c.ColumnID {
			d.Column = col.Name
		}
	}
	for _, p := range b.Products {
		if p.ID == c.ProductID {
			d.Product = p.Name
		}
	}
	if d.Labels == nil {
		d.Labels = []string{}
	}
	if d.Checklist == nil {
		d.Checklist = []store.CheckItem{}
	}
	return d
}

// ---------------------------------------------------------------- lookups

func (s *Server) board(ctx context.Context) (store.Board, error) {
	var b store.Board
	err := s.call(ctx, http.MethodGet, "/api/board", nil, &b)
	return b, err
}

func names[T any](list []T, name func(T) string) string {
	out := make([]string, 0, len(list))
	for _, x := range list {
		out = append(out, "„"+name(x)+"“")
	}
	return strings.Join(out, ", ")
}

// findColumn resolves a column by id or name (case-insensitive).
func findColumn(b store.Board, ref string) (store.Column, error) {
	ref = strings.TrimSpace(ref)
	id, _ := strconv.ParseInt(ref, 10, 64)
	for _, c := range b.Columns {
		if (id > 0 && c.ID == id) || strings.EqualFold(c.Name, ref) {
			return c, nil
		}
	}
	return store.Column{}, fmt.Errorf("Die Spalte „%s“ gibt es nicht. Vorhanden: %s.", ref,
		names(b.Columns, func(c store.Column) string { return c.Name }))
}

// findProduct resolves a product by id or name (case-insensitive), archived ones included.
func findProduct(b store.Board, ref string) (store.Product, error) {
	ref = strings.TrimSpace(ref)
	id, _ := strconv.ParseInt(ref, 10, 64)
	for _, p := range b.Products {
		if (id > 0 && p.ID == id) || strings.EqualFold(p.Name, ref) {
			return p, nil
		}
	}
	if len(b.Products) == 0 {
		return store.Product{}, fmt.Errorf("Das Produkt „%s“ gibt es nicht; es gibt noch keine Produkte.", ref)
	}
	return store.Product{}, fmt.Errorf("Das Produkt „%s“ gibt es nicht. Vorhanden: %s.", ref,
		names(b.Products, func(p store.Product) string { return p.Name }))
}

func findCard(b store.Board, id int64) (store.Card, error) {
	for _, c := range b.Cards {
		if c.ID == id {
			return c, nil
		}
	}
	return store.Card{}, fmt.Errorf("Die Karte %d gibt es nicht (mehr).", id)
}

// cardsIn are the cards of a column in board order.
func cardsIn(b store.Board, col int64) []store.Card {
	var out []store.Card
	for _, c := range b.Cards {
		if c.ColumnID == col {
			out = append(out, c)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Position < out[j].Position })
	return out
}

// wipNote warns when a column holds more cards than its WIP limit.
func wipNote(b store.Board, col store.Column) string {
	if col.WIPLimit == 0 {
		return ""
	}
	if n := len(cardsIn(b, col.ID)); n > col.WIPLimit {
		return fmt.Sprintf("„%s“ hat jetzt %d Karten, das WIP-Limit ist %d.", col.Name, n, col.WIPLimit)
	}
	return ""
}

// ---------------------------------------------------------------- tools

var (
	no  = false
	yes = true
)

func readOnly() *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: &no}
}

func writes(idempotent bool) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{DestructiveHint: &no, IdempotentHint: idempotent, OpenWorldHint: &no}
}

func deletes() *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{DestructiveHint: &yes, IdempotentHint: true, OpenWorldHint: &no}
}

type checkItem struct {
	Text string `json:"text" jsonschema:"the item, at most 200 characters"`
	Done bool   `json:"done,omitempty" jsonschema:"whether it is ticked"`
}

func toStore(items []checkItem) []store.CheckItem {
	out := make([]store.CheckItem, 0, len(items))
	for _, it := range items {
		out = append(out, store.CheckItem{Text: it.Text, Done: it.Done})
	}
	return out
}

const (
	kindHelp     = "feature, improvement, bug or task"
	priorityHelp = "low, normal, high or critical"
)

var colorHelp = strings.Join(api.Colors, ", ")

type boardInput struct {
	Product         string `json:"product,omitempty" jsonschema:"only cards of this product (name or id); none for cards without a product"`
	Column          string `json:"column,omitempty" jsonschema:"only this column (name or id)"`
	Kind            string `json:"kind,omitempty" jsonschema:"only this kind: feature, improvement, bug or task"`
	Query           string `json:"query,omitempty" jsonschema:"only cards whose title, description or labels contain this text (case-insensitive)"`
	IncludeArchived bool   `json:"include_archived,omitempty" jsonschema:"also cards of archived products, which the board hides unless that product is filtered"`
	DoneLimit       *int   `json:"done_limit,omitempty" jsonschema:"at most this many of the most recently finished cards per done column (default 20, 0 = all)"`
}

type cardID struct {
	ID int64 `json:"id" jsonschema:"the card's id"`
}

type createCardInput struct {
	Title       string      `json:"title" jsonschema:"short title, at most 200 characters"`
	Column      string      `json:"column,omitempty" jsonschema:"column name or id; default: the first column"`
	Product     string      `json:"product,omitempty" jsonschema:"product name or id; leave out for no product"`
	Kind        string      `json:"kind,omitempty" jsonschema:"feature (default), improvement, bug or task"`
	Priority    string      `json:"priority,omitempty" jsonschema:"low, normal (default), high or critical"`
	Due         string      `json:"due,omitempty" jsonschema:"due date YYYY-MM-DD"`
	Release     string      `json:"release,omitempty" jsonschema:"target release, e.g. 2.1"`
	Description string      `json:"description,omitempty" jsonschema:"details; plain text with line breaks"`
	Labels      []string    `json:"labels,omitempty" jsonschema:"up to 10 labels of at most 30 characters"`
	Checklist   []checkItem `json:"checklist,omitempty" jsonschema:"up to 50 items"`
	Top         bool        `json:"top,omitempty" jsonschema:"put the card at the top of the column instead of the bottom"`
}

type updateCardInput struct {
	ID          int64       `json:"id" jsonschema:"the card's id"`
	Title       *string     `json:"title,omitempty" jsonschema:"new title"`
	Product     *string     `json:"product,omitempty" jsonschema:"product name or id; empty string removes the product"`
	Kind        *string     `json:"kind,omitempty" jsonschema:"feature, improvement, bug or task"`
	Priority    *string     `json:"priority,omitempty" jsonschema:"low, normal, high or critical"`
	Due         *string     `json:"due,omitempty" jsonschema:"due date YYYY-MM-DD; empty string removes it"`
	Release     *string     `json:"release,omitempty" jsonschema:"target release; empty string removes it"`
	Description *string     `json:"description,omitempty" jsonschema:"replaces the description"`
	Labels      []string    `json:"labels,omitempty" jsonschema:"replaces all labels; an empty list removes them"`
	Checklist   []checkItem `json:"checklist,omitempty" jsonschema:"replaces the whole checklist; an empty list removes it"`
}

type moveCardInput struct {
	ID       int64  `json:"id" jsonschema:"the card's id"`
	Column   string `json:"column" jsonschema:"target column, name or id"`
	Position *int   `json:"position,omitempty" jsonschema:"0-based position in the target column; default: the end"`
}

type productInput struct {
	Name        string `json:"name" jsonschema:"unique name, at most 60 characters"`
	Description string `json:"description,omitempty" jsonschema:"at most 500 characters"`
	Color       string `json:"color,omitempty" jsonschema:"one of the board colours; default: one not yet in use"`
}

type productRefInput struct {
	Product string `json:"product" jsonschema:"product name or id"`
}

type updateProductInput struct {
	Product     string  `json:"product" jsonschema:"product name or id"`
	Name        *string `json:"name,omitempty" jsonschema:"new name"`
	Description *string `json:"description,omitempty" jsonschema:"new description"`
	Color       *string `json:"color,omitempty" jsonschema:"new colour"`
	Archived    *bool   `json:"archived,omitempty" jsonschema:"true archives the product (its cards leave the board view), false brings it back"`
}

func (s *Server) addTools(srv *mcp.Server) {
	mcp.AddTool(srv, &mcp.Tool{Name: "get_board", Title: "Board ansehen", Annotations: readOnly(),
		Description: "The board: its columns left to right with their cards (summaries), and the products. " +
			"Filters narrow the cards; count is always the column's full number. Use get_card for a card's description and checklist."},
		s.getBoard)
	mcp.AddTool(srv, &mcp.Tool{Name: "get_card", Title: "Karte ansehen", Annotations: readOnly(),
		Description: "One card with everything: description, checklist, labels, dates, column and product."},
		s.getCard)
	mcp.AddTool(srv, &mcp.Tool{Name: "create_card", Title: "Karte anlegen", Annotations: writes(false),
		Description: "Adds a card. kind: " + kindHelp + ". priority: " + priorityHelp + "."},
		s.createCard)
	mcp.AddTool(srv, &mcp.Tool{Name: "update_card", Title: "Karte ändern", Annotations: writes(true),
		Description: "Changes a card; fields left out keep their value. labels and checklist replace the whole list, " +
			"so read the card first to keep the rest. To change the column use move_card."},
		s.updateCard)
	mcp.AddTool(srv, &mcp.Tool{Name: "move_card", Title: "Karte verschieben", Annotations: writes(true),
		Description: "Moves a card to a column and position. Moving into a done column marks it finished."},
		s.moveCard)
	mcp.AddTool(srv, &mcp.Tool{Name: "delete_card", Title: "Karte löschen", Annotations: deletes(),
		Description: "Deletes a card for good. Only on the user's explicit wish; finished work belongs in a done column instead."},
		s.deleteCard)
	mcp.AddTool(srv, &mcp.Tool{Name: "list_products", Title: "Produkte ansehen", Annotations: readOnly(),
		Description: "All products, archived ones included, with their open and finished card counts."},
		s.listProducts)
	mcp.AddTool(srv, &mcp.Tool{Name: "create_product", Title: "Produkt anlegen", Annotations: writes(false),
		Description: "Adds a product. color: " + colorHelp + "."},
		s.createProduct)
	mcp.AddTool(srv, &mcp.Tool{Name: "update_product", Title: "Produkt ändern", Annotations: writes(true),
		Description: "Renames, describes, recolours, archives or restores a product; fields left out keep their value. color: " + colorHelp + "."},
		s.updateProduct)
	mcp.AddTool(srv, &mcp.Tool{Name: "delete_product", Title: "Produkt löschen", Annotations: deletes(),
		Description: "Deletes a product for good; its cards stay, without a product. Only on the user's explicit wish; archiving keeps it."},
		s.deleteProduct)
	mcp.AddTool(srv, &mcp.Tool{Name: "list_columns", Title: "Spalten ansehen", Annotations: readOnly(),
		Description: "The columns left to right with WIP limit, done flag and card count."},
		s.listColumns)
}

func (s *Server) getBoard(ctx context.Context, _ *mcp.CallToolRequest, in boardInput) (*mcp.CallToolResult, any, error) {
	b, err := s.board(ctx)
	if err != nil {
		return nil, nil, err
	}
	var col store.Column
	if in.Column != "" {
		if col, err = findColumn(b, in.Column); err != nil {
			return nil, nil, err
		}
	}
	product, noProduct := int64(0), strings.EqualFold(strings.TrimSpace(in.Product), "none")
	if in.Product != "" && !noProduct {
		p, err := findProduct(b, in.Product)
		if err != nil {
			return nil, nil, err
		}
		product = p.ID
	}
	doneLimit := 20
	if in.DoneLimit != nil && *in.DoneLimit >= 0 {
		doneLimit = *in.DoneLimit
	}
	products := map[int64]store.Product{}
	view := boardView{Today: s.now().Format("2006-01-02"), Columns: []columnView{}, Products: []productRef{}}
	for _, p := range b.Products {
		products[p.ID] = p
		view.Products = append(view.Products, productRef{ID: p.ID, Name: p.Name, Color: p.Color, Archived: p.Archived})
	}
	query := strings.ToLower(strings.TrimSpace(in.Query))
	keep := func(c store.Card) bool {
		p, hasProduct := products[c.ProductID]
		switch {
		case noProduct && c.ProductID != 0,
			product != 0 && c.ProductID != product,
			product == 0 && hasProduct && p.Archived && !in.IncludeArchived,
			in.Kind != "" && c.Kind != in.Kind:
			return false
		}
		if query == "" {
			return true
		}
		text := strings.ToLower(c.Title + "\n" + c.Description + "\n" + strings.Join(c.Labels, "\n"))
		return strings.Contains(text, query)
	}
	for _, c := range b.Columns {
		if col.ID != 0 && c.ID != col.ID {
			continue
		}
		all := cardsIn(b, c.ID)
		cv := columnView{columnEntry: columnEntry{ID: c.ID, Name: c.Name, WIPLimit: c.WIPLimit, Done: c.Done, Count: len(all)},
			Cards: []cardSummary{}}
		var shown []store.Card
		for _, card := range all {
			if keep(card) {
				shown = append(shown, card)
			}
		}
		if c.Done && doneLimit > 0 && len(shown) > doneLimit {
			// the most recently finished ones, in board order
			recent := append([]store.Card(nil), shown...)
			sort.SliceStable(recent, func(i, j int) bool { return recent[i].DoneAt > recent[j].DoneAt })
			cut := map[int64]bool{}
			for _, x := range recent[doneLimit:] {
				cut[x.ID] = true
			}
			var kept []store.Card
			for _, x := range shown {
				if !cut[x.ID] {
					kept = append(kept, x)
				}
			}
			cv.Omitted = len(shown) - len(kept)
			shown = kept
		}
		for _, card := range shown {
			sum := cardSummary{ID: card.ID, Title: card.Title, Kind: card.Kind, Priority: card.Priority,
				Product: products[card.ProductID].Name, Due: card.Due, Release: card.Release, Labels: card.Labels}
			if n := len(card.Checklist); n > 0 {
				done := 0
				for _, it := range card.Checklist {
					if it.Done {
						done++
					}
				}
				sum.Checklist = fmt.Sprintf("%d/%d", done, n)
			}
			if c.Done {
				sum.Done = s.stamp(card.DoneAt)
			}
			cv.Cards = append(cv.Cards, sum)
		}
		view.Columns = append(view.Columns, cv)
	}
	return result(view)
}

func (s *Server) getCard(ctx context.Context, _ *mcp.CallToolRequest, in cardID) (*mcp.CallToolResult, any, error) {
	b, err := s.board(ctx)
	if err != nil {
		return nil, nil, err
	}
	c, err := findCard(b, in.ID)
	if err != nil {
		return nil, nil, err
	}
	return result(s.detail(b, c))
}

func (s *Server) createCard(ctx context.Context, _ *mcp.CallToolRequest, in createCardInput) (*mcp.CallToolResult, any, error) {
	b, err := s.board(ctx)
	if err != nil {
		return nil, nil, err
	}
	if len(b.Columns) == 0 {
		return nil, nil, fmt.Errorf("Das Board hat keine Spalten.")
	}
	col := b.Columns[0]
	if in.Column != "" {
		if col, err = findColumn(b, in.Column); err != nil {
			return nil, nil, err
		}
	}
	body := map[string]any{"title": in.Title, "column_id": col.ID, "kind": in.Kind, "priority": in.Priority,
		"due": in.Due, "release": in.Release, "description": in.Description, "labels": in.Labels,
		"checklist": toStore(in.Checklist), "top": in.Top}
	if in.Product != "" {
		p, err := findProduct(b, in.Product)
		if err != nil {
			return nil, nil, err
		}
		body["product_id"] = p.ID
	}
	var c store.Card
	if err := s.call(ctx, http.MethodPost, "/api/cards", body, &c); err != nil {
		return nil, nil, err
	}
	return s.answerCard(ctx, c.ID)
}

// answerCard reads the card back with the fresh board, so names and the WIP note are current.
func (s *Server) answerCard(ctx context.Context, id int64) (*mcp.CallToolResult, any, error) {
	b, err := s.board(ctx)
	if err != nil {
		return nil, nil, err
	}
	c, err := findCard(b, id)
	if err != nil {
		return nil, nil, err
	}
	d := s.detail(b, c)
	for _, col := range b.Columns {
		if col.ID == c.ColumnID {
			d.Note = wipNote(b, col)
		}
	}
	return result(d)
}

func (s *Server) updateCard(ctx context.Context, _ *mcp.CallToolRequest, in updateCardInput) (*mcp.CallToolResult, any, error) {
	b, err := s.board(ctx)
	if err != nil {
		return nil, nil, err
	}
	if _, err := findCard(b, in.ID); err != nil {
		return nil, nil, err
	}
	body := map[string]any{}
	set := func(key string, v *string) {
		if v != nil {
			body[key] = *v
		}
	}
	set("title", in.Title)
	set("kind", in.Kind)
	set("priority", in.Priority)
	set("due", in.Due)
	set("release", in.Release)
	set("description", in.Description)
	if in.Product != nil {
		body["product_id"] = 0
		if strings.TrimSpace(*in.Product) != "" {
			p, err := findProduct(b, *in.Product)
			if err != nil {
				return nil, nil, err
			}
			body["product_id"] = p.ID
		}
	}
	if in.Labels != nil {
		body["labels"] = in.Labels
	}
	if in.Checklist != nil {
		body["checklist"] = toStore(in.Checklist)
	}
	if len(body) == 0 {
		return nil, nil, fmt.Errorf("Nichts zu ändern: bitte mindestens ein Feld angeben.")
	}
	if err := s.call(ctx, http.MethodPut, fmt.Sprintf("/api/cards/%d", in.ID), body, nil); err != nil {
		return nil, nil, err
	}
	return s.answerCard(ctx, in.ID)
}

func (s *Server) moveCard(ctx context.Context, _ *mcp.CallToolRequest, in moveCardInput) (*mcp.CallToolResult, any, error) {
	b, err := s.board(ctx)
	if err != nil {
		return nil, nil, err
	}
	card, err := findCard(b, in.ID)
	if err != nil {
		return nil, nil, err
	}
	col, err := findColumn(b, in.Column)
	if err != nil {
		return nil, nil, err
	}
	// the end: the column's cards without the moved one
	index := 0
	for _, c := range cardsIn(b, col.ID) {
		if c.ID != card.ID {
			index++
		}
	}
	if in.Position != nil && *in.Position >= 0 && *in.Position < index {
		index = *in.Position
	}
	body := map[string]any{"column_id": col.ID, "index": index}
	if err := s.call(ctx, http.MethodPost, fmt.Sprintf("/api/cards/%d/move", in.ID), body, nil); err != nil {
		return nil, nil, err
	}
	return s.answerCard(ctx, in.ID)
}

func (s *Server) deleteCard(ctx context.Context, _ *mcp.CallToolRequest, in cardID) (*mcp.CallToolResult, any, error) {
	b, err := s.board(ctx)
	if err != nil {
		return nil, nil, err
	}
	c, err := findCard(b, in.ID)
	if err != nil {
		return nil, nil, err
	}
	if err := s.call(ctx, http.MethodDelete, fmt.Sprintf("/api/cards/%d", in.ID), nil, nil); err != nil {
		return nil, nil, err
	}
	return result(map[string]any{"deleted": c.ID, "title": c.Title})
}

type productEntry struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Color       string `json:"color"`
	Archived    bool   `json:"archived,omitempty"`
	Open        int    `json:"open"`
	Done        int    `json:"done"`
}

func (s *Server) listProducts(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
	var res struct {
		Products   []api.ProductEntry `json:"products"`
		Unassigned struct {
			Open int `json:"open"`
			Done int `json:"done"`
		} `json:"unassigned"`
	}
	if err := s.call(ctx, http.MethodGet, "/api/products", nil, &res); err != nil {
		return nil, nil, err
	}
	out := make([]productEntry, 0, len(res.Products))
	for _, p := range res.Products {
		out = append(out, productEntry{ID: p.ID, Name: p.Name, Description: p.Description, Color: p.Color,
			Archived: p.Archived, Open: p.Open, Done: p.Done})
	}
	return result(map[string]any{"products": out, "without_product": res.Unassigned})
}

func (s *Server) createProduct(ctx context.Context, _ *mcp.CallToolRequest, in productInput) (*mcp.CallToolResult, any, error) {
	color := in.Color
	if color == "" {
		b, err := s.board(ctx)
		if err != nil {
			return nil, nil, err
		}
		color = freeColor(b.Products)
	}
	var p store.Product
	body := map[string]any{"name": in.Name, "description": in.Description, "color": color}
	if err := s.call(ctx, http.MethodPost, "/api/products", body, &p); err != nil {
		return nil, nil, err
	}
	return result(productEntry{ID: p.ID, Name: p.Name, Description: p.Description, Color: p.Color, Archived: p.Archived})
}

// freeColor is the first colour no active product uses, else the least used one.
func freeColor(products []store.Product) string {
	used := map[string]int{}
	for _, p := range products {
		if !p.Archived {
			used[p.Color]++
		}
	}
	best := api.Colors[0]
	for _, c := range api.Colors {
		if used[c] < used[best] {
			best = c
		}
	}
	return best
}

func (s *Server) updateProduct(ctx context.Context, _ *mcp.CallToolRequest, in updateProductInput) (*mcp.CallToolResult, any, error) {
	b, err := s.board(ctx)
	if err != nil {
		return nil, nil, err
	}
	p, err := findProduct(b, in.Product)
	if err != nil {
		return nil, nil, err
	}
	body := map[string]any{}
	if in.Name != nil {
		body["name"] = *in.Name
	}
	if in.Description != nil {
		body["description"] = *in.Description
	}
	if in.Color != nil {
		body["color"] = *in.Color
	}
	if in.Archived != nil {
		body["archived"] = *in.Archived
	}
	if len(body) == 0 {
		return nil, nil, fmt.Errorf("Nichts zu ändern: bitte mindestens ein Feld angeben.")
	}
	var out store.Product
	if err := s.call(ctx, http.MethodPut, fmt.Sprintf("/api/products/%d", p.ID), body, &out); err != nil {
		return nil, nil, err
	}
	return result(productEntry{ID: out.ID, Name: out.Name, Description: out.Description, Color: out.Color, Archived: out.Archived})
}

func (s *Server) deleteProduct(ctx context.Context, _ *mcp.CallToolRequest, in productRefInput) (*mcp.CallToolResult, any, error) {
	b, err := s.board(ctx)
	if err != nil {
		return nil, nil, err
	}
	p, err := findProduct(b, in.Product)
	if err != nil {
		return nil, nil, err
	}
	if err := s.call(ctx, http.MethodDelete, fmt.Sprintf("/api/products/%d", p.ID), nil, nil); err != nil {
		return nil, nil, err
	}
	return result(map[string]any{"deleted": p.ID, "name": p.Name})
}

func (s *Server) listColumns(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
	b, err := s.board(ctx)
	if err != nil {
		return nil, nil, err
	}
	out := make([]columnEntry, 0, len(b.Columns))
	for _, c := range b.Columns {
		out = append(out, columnEntry{ID: c.ID, Name: c.Name, WIPLimit: c.WIPLimit, Done: c.Done, Count: len(cardsIn(b, c.ID))})
	}
	return result(map[string]any{"columns": out})
}
