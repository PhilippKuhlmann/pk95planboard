package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"pk95planboard/internal/store"
)

// Kinds, priorities and product colours the API accepts (labels: docs/api.md).
var (
	Kinds      = []string{"feature", "improvement", "bug", "task"}
	Priorities = []string{"low", "normal", "high", "critical"}
	Colors     = []string{"cerulean", "violet", "emerald", "amber", "rose", "green", "red", "gray"}
)

func oneOf(v string, list []string) bool {
	for _, x := range list {
		if v == x {
			return true
		}
	}
	return false
}

func length(s string) int { return utf8.RuneCountInString(s) }

// clean trims and folds line breaks out of single-line text.
func clean(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// ---------------------------------------------------------------- board

func (a *API) handleBoard(w http.ResponseWriter, r *http.Request) {
	b, err := a.d.Store.Board(r.Context())
	if err != nil {
		storeError(w, err, "")
		return
	}
	writeJSON(w, http.StatusOK, b)
}

func (a *API) handleLabels(w http.ResponseWriter, r *http.Request) {
	l, err := a.d.Store.Labels(r.Context())
	if err != nil {
		storeError(w, err, "")
		return
	}
	writeJSON(w, http.StatusOK, l)
}

// ---------------------------------------------------------------- products

type productInput struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Color       string `json:"color"`
	Archived    bool   `json:"archived"`
}

// ProductEntry is a product with its card counts (GET /api/products).
type ProductEntry struct {
	store.Product
	Open int `json:"open"`
	Done int `json:"done"`
}

func (a *API) validProduct(r *http.Request, in *productInput, id int64) map[string]string {
	errs := map[string]string{}
	in.Name = clean(in.Name)
	in.Description = strings.TrimSpace(in.Description)
	if in.Color == "" {
		in.Color = "cerulean"
	}
	switch n := length(in.Name); {
	case n == 0:
		errs["name"] = "Bitte einen Namen eingeben."
	case n > 60:
		errs["name"] = "Höchstens 60 Zeichen."
	default:
		taken, err := a.d.Store.ProductNameTaken(r.Context(), in.Name, id)
		if err == nil && taken {
			errs["name"] = "Ein Produkt mit diesem Namen gibt es schon."
		}
	}
	if length(in.Description) > 500 {
		errs["description"] = "Höchstens 500 Zeichen."
	}
	if !oneOf(in.Color, Colors) {
		errs["color"] = "Unbekannte Farbe."
	}
	return errs
}

func (a *API) handleProducts(w http.ResponseWriter, r *http.Request) {
	list, err := a.d.Store.Products(r.Context())
	if err != nil {
		storeError(w, err, "")
		return
	}
	stats, err := a.d.Store.Stats(r.Context())
	if err != nil {
		storeError(w, err, "")
		return
	}
	out := make([]ProductEntry, 0, len(list))
	for _, p := range list {
		st := stats[p.ID]
		out = append(out, ProductEntry{Product: p, Open: st.Open, Done: st.Done})
	}
	none := stats[0]
	writeJSON(w, http.StatusOK, map[string]any{"products": out, "unassigned": none})
}

func (a *API) handleProduct(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	p, err := a.d.Store.Product(r.Context(), id)
	if err != nil {
		storeError(w, err, "Das Produkt")
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (a *API) handleProductCreate(w http.ResponseWriter, r *http.Request) {
	var in productInput
	if !decode(w, r, &in) {
		return
	}
	if errs := a.validProduct(r, &in, 0); len(errs) > 0 {
		writeFields(w, errs)
		return
	}
	p, err := a.d.Store.CreateProduct(r.Context(), store.Product{Name: in.Name, Description: in.Description,
		Color: in.Color, Archived: in.Archived})
	if err != nil {
		storeError(w, err, "")
		return
	}
	writeJSON(w, http.StatusCreated, p)
}

func (a *API) handleProductUpdate(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	old, err := a.d.Store.Product(r.Context(), id)
	if err != nil {
		storeError(w, err, "Das Produkt")
		return
	}
	in := productInput{Name: old.Name, Description: old.Description, Color: old.Color, Archived: old.Archived}
	if !decode(w, r, &in) {
		return
	}
	if errs := a.validProduct(r, &in, id); len(errs) > 0 {
		writeFields(w, errs)
		return
	}
	p, err := a.d.Store.UpdateProduct(r.Context(), id, store.Product{Name: in.Name, Description: in.Description,
		Color: in.Color, Archived: in.Archived})
	if err != nil {
		storeError(w, err, "Das Produkt")
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (a *API) handleProductDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := a.d.Store.DeleteProduct(r.Context(), id); err != nil {
		storeError(w, err, "Das Produkt")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---------------------------------------------------------------- columns

type columnInput struct {
	Name     string `json:"name"`
	WIPLimit int    `json:"wip_limit"`
	Done     bool   `json:"done"`
}

func validColumn(in *columnInput) map[string]string {
	errs := map[string]string{}
	in.Name = clean(in.Name)
	switch n := length(in.Name); {
	case n == 0:
		errs["name"] = "Bitte einen Namen eingeben."
	case n > 40:
		errs["name"] = "Höchstens 40 Zeichen."
	}
	if in.WIPLimit < 0 || in.WIPLimit > 99 {
		errs["wip_limit"] = "Zwischen 0 (kein Limit) und 99."
	}
	return errs
}

func (a *API) handleColumns(w http.ResponseWriter, r *http.Request) {
	cols, err := a.d.Store.Columns(r.Context())
	if err != nil {
		storeError(w, err, "")
		return
	}
	writeJSON(w, http.StatusOK, cols)
}

func (a *API) handleColumnCreate(w http.ResponseWriter, r *http.Request) {
	var in columnInput
	if !decode(w, r, &in) {
		return
	}
	if errs := validColumn(&in); len(errs) > 0 {
		writeFields(w, errs)
		return
	}
	c, err := a.d.Store.CreateColumn(r.Context(), store.Column{Name: in.Name, WIPLimit: in.WIPLimit, Done: in.Done})
	if err != nil {
		storeError(w, err, "")
		return
	}
	writeJSON(w, http.StatusCreated, c)
}

func (a *API) handleColumnUpdate(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	old, err := a.d.Store.Column(r.Context(), id)
	if err != nil {
		storeError(w, err, "Die Spalte")
		return
	}
	in := columnInput{Name: old.Name, WIPLimit: old.WIPLimit, Done: old.Done}
	if !decode(w, r, &in) {
		return
	}
	if errs := validColumn(&in); len(errs) > 0 {
		writeFields(w, errs)
		return
	}
	c, err := a.d.Store.UpdateColumn(r.Context(), id, store.Column{Name: in.Name, WIPLimit: in.WIPLimit, Done: in.Done})
	if err != nil {
		storeError(w, err, "Die Spalte")
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (a *API) handleColumnOrder(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs []int64 `json:"ids"`
	}
	if !decode(w, r, &in) {
		return
	}
	if err := a.d.Store.ReorderColumns(r.Context(), in.IDs); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeFields(w, map[string]string{"ids": "Bitte jede Spalte genau einmal angeben."})
			return
		}
		storeError(w, err, "")
		return
	}
	cols, err := a.d.Store.Columns(r.Context())
	if err != nil {
		storeError(w, err, "")
		return
	}
	writeJSON(w, http.StatusOK, cols)
}

func (a *API) handleColumnDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	switch err := a.d.Store.DeleteColumn(r.Context(), id); {
	case errors.Is(err, store.ErrColumnNotEmpty):
		writeError(w, http.StatusConflict, "Die Spalte enthält noch Karten. Bitte sie zuerst verschieben.")
	case errors.Is(err, store.ErrLastColumn):
		writeError(w, http.StatusConflict, "Das Board braucht mindestens eine Spalte.")
	case err != nil:
		storeError(w, err, "Die Spalte")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// ---------------------------------------------------------------- cards

type cardInput struct {
	ColumnID    int64             `json:"column_id"`
	ProductID   int64             `json:"product_id"`
	Title       string            `json:"title"`
	Description string            `json:"description"`
	Kind        string            `json:"kind"`
	Priority    string            `json:"priority"`
	Due         string            `json:"due"`
	Release     string            `json:"release"`
	Labels      []string          `json:"labels"`
	Checklist   []store.CheckItem `json:"checklist"`
	Top         bool              `json:"top"` // new card: at the top of the column
}

func (a *API) validCard(r *http.Request, in *cardInput) map[string]string {
	errs := map[string]string{}
	ctx := r.Context()
	in.Title = clean(in.Title)
	in.Description = strings.TrimSpace(strings.ReplaceAll(in.Description, "\r\n", "\n"))
	in.Release = clean(in.Release)
	in.Due = strings.TrimSpace(in.Due)
	if in.Kind == "" {
		in.Kind = "feature"
	}
	if in.Priority == "" {
		in.Priority = "normal"
	}
	switch n := length(in.Title); {
	case n == 0:
		errs["title"] = "Bitte einen Titel eingeben."
	case n > 200:
		errs["title"] = "Höchstens 200 Zeichen."
	}
	if length(in.Description) > 10000 {
		errs["description"] = "Höchstens 10 000 Zeichen."
	}
	if !oneOf(in.Kind, Kinds) {
		errs["kind"] = "Unbekannte Art."
	}
	if !oneOf(in.Priority, Priorities) {
		errs["priority"] = "Unbekannte Priorität."
	}
	if in.Due != "" {
		if _, err := time.Parse("2006-01-02", in.Due); err != nil {
			errs["due"] = "Bitte ein Datum wählen (JJJJ-MM-TT)."
		}
	}
	if length(in.Release) > 30 {
		errs["release"] = "Höchstens 30 Zeichen."
	}
	if _, err := a.d.Store.Column(ctx, in.ColumnID); err != nil {
		errs["column_id"] = "Bitte eine Spalte wählen."
	}
	if in.ProductID < 0 {
		in.ProductID = 0
	}
	if in.ProductID > 0 {
		if _, err := a.d.Store.Product(ctx, in.ProductID); err != nil {
			errs["product_id"] = "Das Produkt gibt es nicht."
		}
	}
	labels := []string{}
	seen := map[string]bool{}
	for _, l := range in.Labels {
		l = clean(l)
		if l == "" || seen[strings.ToLower(l)] {
			continue
		}
		if length(l) > 30 {
			errs["labels"] = "Ein Label hat höchstens 30 Zeichen."
		}
		seen[strings.ToLower(l)] = true
		labels = append(labels, l)
	}
	if len(labels) > 10 {
		errs["labels"] = "Höchstens 10 Labels."
	}
	in.Labels = labels
	items := []store.CheckItem{}
	for _, it := range in.Checklist {
		it.Text = clean(it.Text)
		if it.Text == "" {
			continue
		}
		if length(it.Text) > 200 {
			errs["checklist"] = "Ein Punkt hat höchstens 200 Zeichen."
		}
		items = append(items, it)
	}
	if len(items) > 50 {
		errs["checklist"] = "Höchstens 50 Punkte."
	}
	in.Checklist = items
	return errs
}

func (in cardInput) card() store.Card {
	return store.Card{ColumnID: in.ColumnID, ProductID: in.ProductID, Title: in.Title, Description: in.Description,
		Kind: in.Kind, Priority: in.Priority, Due: in.Due, Release: in.Release, Labels: in.Labels, Checklist: in.Checklist}
}

func (a *API) handleCard(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	c, err := a.d.Store.Card(r.Context(), id)
	if err != nil {
		storeError(w, err, "Die Karte")
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (a *API) handleCardCreate(w http.ResponseWriter, r *http.Request) {
	var in cardInput
	if !decode(w, r, &in) {
		return
	}
	if errs := a.validCard(r, &in); len(errs) > 0 {
		writeFields(w, errs)
		return
	}
	c, err := a.d.Store.CreateCard(r.Context(), in.card(), in.Top)
	if err != nil {
		storeError(w, err, "")
		return
	}
	writeJSON(w, http.StatusCreated, c)
}

func (a *API) handleCardUpdate(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var raw json.RawMessage
	if !decode(w, r, &raw) {
		return
	}
	var u cardUpdate
	if !decodeJSON(w, raw, &u) {
		return
	}
	c, err := a.d.Store.UpdateCardWith(r.Context(), id, func(old store.Card) (store.Card, error) {
		// fields left out keep their value; copies, as decoding into a slice reuses its array
		in := cardInput{ColumnID: old.ColumnID, ProductID: old.ProductID, Title: old.Title, Description: old.Description,
			Kind: old.Kind, Priority: old.Priority, Due: old.Due, Release: old.Release,
			Labels: slices.Clone(old.Labels), Checklist: slices.Clone(old.Checklist)}
		if err := json.Unmarshal(raw, &in); err != nil { // the same types as cardUpdate, which decoded
			return old, err
		}
		if u.Base != nil { // without base the sent fields win, as before
			if conflicts := mergeCard(&in, old, u); len(conflicts) > 0 {
				return old, conflictError(conflicts)
			}
		}
		if errs := a.validCard(r, &in); len(errs) > 0 {
			return old, fieldErrors(errs)
		}
		return in.card(), nil
	})
	var conflicts conflictError
	var fields fieldErrors
	switch {
	case errors.As(err, &conflicts):
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":     "Die Karte wurde inzwischen an anderer Stelle geändert.",
			"conflicts": map[string]any(conflicts),
			"card":      c,
		})
	case errors.As(err, &fields):
		writeFields(w, fields)
	case err != nil:
		storeError(w, err, "Die Karte")
	default:
		writeJSON(w, http.StatusOK, c)
	}
}

// conflictError: fields changed both by the request and elsewhere, with their current values.
type conflictError map[string]any

func (conflictError) Error() string { return "conflict" }

// fieldErrors: the request failed validCard.
type fieldErrors map[string]string

func (fieldErrors) Error() string { return "invalid" }

func (a *API) handleCardDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := a.d.Store.DeleteCard(r.Context(), id); err != nil {
		storeError(w, err, "Die Karte")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) handleCardMove(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in struct {
		ColumnID int64 `json:"column_id"`
		Index    int   `json:"index"`
	}
	if !decode(w, r, &in) {
		return
	}
	if _, err := a.d.Store.Column(r.Context(), in.ColumnID); err != nil {
		writeFields(w, map[string]string{"column_id": "Die Spalte gibt es nicht."})
		return
	}
	c, err := a.d.Store.MoveCard(r.Context(), id, in.ColumnID, in.Index)
	if err != nil {
		storeError(w, err, "Die Karte")
		return
	}
	writeJSON(w, http.StatusOK, c)
}
