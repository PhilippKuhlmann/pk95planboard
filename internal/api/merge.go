package api

import (
	"strconv"
	"strings"

	"pk95planboard/internal/store"
)

// cardFields are the fields of a card an update may send; nil: not sent.
type cardFields struct {
	ColumnID    *int64             `json:"column_id"`
	ProductID   *int64             `json:"product_id"`
	Title       *string            `json:"title"`
	Description *string            `json:"description"`
	Kind        *string            `json:"kind"`
	Priority    *string            `json:"priority"`
	Due         *string            `json:"due"`
	Release     *string            `json:"release"`
	Labels      *[]string          `json:"labels"`
	Checklist   *[]store.CheckItem `json:"checklist"`
}

// cardUpdate is how PUT /api/cards/{id} is read for merging. Base is optional: the value each sent field
// had when the client loaded the card. With it, a field changed elsewhere in the meantime is kept
// instead of overwritten, and the same field changed in both places is a conflict (409). Without it an
// update sets what it sends, as it always did (MCP tools, scripts).
type cardUpdate struct {
	cardFields
	Base *cardFields `json:"base"`
}

// mergeCard applies the sent fields of u to in (which holds cur, the card as stored now) where nobody
// else changed them since base. It returns the fields that were changed in both places, with their
// current value, so the client can show both versions.
func mergeCard(in *cardInput, cur store.Card, u cardUpdate) map[string]any {
	sent, base := u.cardFields, *u.Base
	conflicts := map[string]any{}
	// ours tells whether the sent value wins: no base for the field, untouched elsewhere, or the same change.
	ours := func(name string, hasBase, sameBase, sameSent bool, theirs any) bool {
		if !hasBase || sameBase || sameSent {
			return true
		}
		conflicts[name] = theirs
		return false
	}
	str := func(name string, s, b *string, cur string, norm func(string) string, dst *string) {
		if s == nil {
			return
		}
		*dst = cur
		if ours(name, b != nil, b != nil && norm(*b) == norm(cur), norm(*s) == norm(cur), cur) {
			*dst = *s
		}
	}
	id := func(name string, s, b *int64, cur int64, dst *int64) {
		if s == nil {
			return
		}
		*dst = cur
		if ours(name, b != nil, b != nil && max(*b, 0) == max(cur, 0), max(*s, 0) == max(cur, 0), cur) {
			*dst = *s
		}
	}
	text := func(s string) string { return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")) }

	id("column_id", sent.ColumnID, base.ColumnID, cur.ColumnID, &in.ColumnID)
	id("product_id", sent.ProductID, base.ProductID, cur.ProductID, &in.ProductID)
	str("title", sent.Title, base.Title, cur.Title, clean, &in.Title)
	str("description", sent.Description, base.Description, cur.Description, text, &in.Description)
	str("kind", sent.Kind, base.Kind, cur.Kind, strings.TrimSpace, &in.Kind)
	str("priority", sent.Priority, base.Priority, cur.Priority, strings.TrimSpace, &in.Priority)
	str("due", sent.Due, base.Due, cur.Due, strings.TrimSpace, &in.Due)
	str("release", sent.Release, base.Release, cur.Release, clean, &in.Release)

	if sent.Labels != nil {
		in.Labels = cur.Labels
		if ours("labels", base.Labels != nil, base.Labels != nil && sameLabels(*base.Labels, cur.Labels),
			sameLabels(*sent.Labels, cur.Labels), cur.Labels) {
			in.Labels = *sent.Labels
		}
	}
	if sent.Checklist != nil {
		in.Checklist = *sent.Checklist
		if base.Checklist != nil {
			merged, ok := mergeChecklist(*base.Checklist, *sent.Checklist, cur.Checklist)
			if ok {
				in.Checklist = merged
			} else {
				conflicts["checklist"] = cur.Checklist
				in.Checklist = cur.Checklist
			}
		}
	}
	return conflicts
}

// sameLabels compares two label lists the way validCard stores them (trimmed, case ignored).
func sameLabels(a, b []string) bool {
	norm := func(l []string) []string {
		out := []string{}
		for _, s := range l {
			if s = clean(s); s != "" {
				out = append(out, strings.ToLower(s))
			}
		}
		return out
	}
	x, y := norm(a), norm(b)
	if len(x) != len(y) {
		return false
	}
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}

// itemKeys names each item by its text and how often that text came before, so equal texts stay apart.
func itemKeys(list []store.CheckItem) []string {
	seen := map[string]int{}
	keys := make([]string, len(list))
	for i, it := range list {
		t := clean(it.Text)
		keys[i] = t + "\x00" + strconv.Itoa(seen[t])
		seen[t]++
	}
	return keys
}

// mergeChecklist merges the client's checklist (mine, edited from base) into the stored one (cur), item
// by item, so ticks, additions and removals on both sides survive. An item is identified by its text:
// an edited text counts as removed and added. Removing or re-ticking an item whose tick changed
// elsewhere, or ticking one removed elsewhere, is a conflict (false). The order is that of cur, with
// the client's new items at the end.
func mergeChecklist(base, mine, cur []store.CheckItem) ([]store.CheckItem, bool) {
	done := func(list []store.CheckItem) map[string]bool {
		m := map[string]bool{}
		for i, k := range itemKeys(list) {
			m[k] = list[i].Done
		}
		return m
	}
	inBase, inMine, inCur := done(base), done(mine), done(cur)

	out := []store.CheckItem{}
	for i, k := range itemKeys(cur) {
		it := cur[i]
		b, wasThere := inBase[k]
		m, kept := inMine[k]
		switch {
		case !wasThere: // added elsewhere: keep
		case !kept: // removed by the client
			if it.Done != b {
				return nil, false
			}
			continue
		case m != b: // ticked or unticked by the client; the same change elsewhere is fine
			it.Done = m
		}
		out = append(out, it)
	}
	for k, b := range inBase {
		if _, still := inCur[k]; still {
			continue
		}
		if m, kept := inMine[k]; kept && m != b { // removed elsewhere, but ticked by the client
			return nil, false
		}
	}
	for i, k := range itemKeys(mine) {
		_, wasThere := inBase[k]
		_, there := inCur[k]
		if !wasThere && !there {
			out = append(out, mine[i])
		}
	}
	return out, true
}
