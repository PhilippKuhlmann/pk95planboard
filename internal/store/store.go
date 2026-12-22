// Package store keeps the board in SQLite (modernc.org/sqlite, pure Go): products, columns and
// cards. Positions are dense integers per column (0, 1, 2 …); every move renumbers the columns it
// touches, which is cheap for a planning board of a few hundred cards.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// ErrNotFound: no row with that id.
var ErrNotFound = errors.New("not found")

// ErrColumnNotEmpty: a column with cards cannot be deleted.
var ErrColumnNotEmpty = errors.New("column not empty")

// ErrLastColumn: the board keeps at least one column.
var ErrLastColumn = errors.New("last column")

// Product groups cards: an app, a device, a service – whatever is planned.
type Product struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Color       string `json:"color"`
	Position    int    `json:"position"`
	Archived    bool   `json:"archived"`
	CreatedAt   int64  `json:"created_at"`
	UpdatedAt   int64  `json:"updated_at"`
}

// Column is a stage of the board. Cards in a Done column count as finished.
type Column struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Position  int    `json:"position"`
	WIPLimit  int    `json:"wip_limit"` // 0: none
	Done      bool   `json:"done"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

// CheckItem is one line of a card's checklist.
type CheckItem struct {
	Text string `json:"text"`
	Done bool   `json:"done"`
}

// Card is a feature, improvement, bug or task.
type Card struct {
	ID          int64       `json:"id"`
	ColumnID    int64       `json:"column_id"`
	ProductID   int64       `json:"product_id"` // 0: no product
	Position    int         `json:"position"`
	Title       string      `json:"title"`
	Description string      `json:"description"`
	Kind        string      `json:"kind"`
	Priority    string      `json:"priority"`
	Due         string      `json:"due"`     // YYYY-MM-DD or ""
	Release     string      `json:"release"` // target version, e.g. "1.4"
	Labels      []string    `json:"labels"`
	Checklist   []CheckItem `json:"checklist"`
	CreatedAt   int64       `json:"created_at"`
	UpdatedAt   int64       `json:"updated_at"`
	DoneAt      int64       `json:"done_at"` // when it reached a Done column; 0 otherwise
}

// Board is everything the board page shows.
type Board struct {
	Columns  []Column  `json:"columns"`
	Products []Product `json:"products"`
	Cards    []Card    `json:"cards"`
}

// Store is the database. One connection: SQLite has one writer anyway, and the mutex keeps
// read-modify-write sequences (positions) consistent.
type Store struct {
	db  *sql.DB
	mu  sync.Mutex
	Now func() time.Time
}

const schema = `
CREATE TABLE IF NOT EXISTS products (
	id INTEGER PRIMARY KEY,
	name TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	color TEXT NOT NULL DEFAULT 'cerulean',
	position INTEGER NOT NULL DEFAULT 0,
	archived INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS columns (
	id INTEGER PRIMARY KEY,
	name TEXT NOT NULL,
	position INTEGER NOT NULL DEFAULT 0,
	wip_limit INTEGER NOT NULL DEFAULT 0,
	done INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS cards (
	id INTEGER PRIMARY KEY,
	column_id INTEGER NOT NULL REFERENCES columns(id),
	product_id INTEGER REFERENCES products(id) ON DELETE SET NULL,
	position INTEGER NOT NULL DEFAULT 0,
	title TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	kind TEXT NOT NULL DEFAULT 'feature',
	priority TEXT NOT NULL DEFAULT 'normal',
	due TEXT NOT NULL DEFAULT '',
	release TEXT NOT NULL DEFAULT '',
	labels TEXT NOT NULL DEFAULT '[]',
	checklist TEXT NOT NULL DEFAULT '[]',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL,
	done_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS cards_column ON cards(column_id, position);
CREATE INDEX IF NOT EXISTS cards_product ON cards(product_id);
`

// DefaultColumns are the stages of a new board.
var DefaultColumns = []Column{
	{Name: "Ideen"},
	{Name: "Geplant"},
	{Name: "In Arbeit", WIPLimit: 3},
	{Name: "Test"},
	{Name: "Fertig", Done: true},
}

// Open opens (and creates) the database; a new one gets the default columns.
func Open(path string) (*Store, error) {
	dsn := "file:" + path + "?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("schema: %w", err)
	}
	s := &Store{db: db, Now: time.Now}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM columns`).Scan(&n); err != nil {
		db.Close()
		return nil, err
	}
	if n == 0 {
		for _, c := range DefaultColumns {
			if _, err := s.CreateColumn(context.Background(), c); err != nil {
				db.Close()
				return nil, err
			}
		}
	}
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// Checkpoint writes the WAL into the database file (before a backup or at shutdown).
func (s *Store) Checkpoint() error {
	_, err := s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	return err
}

// CopyTo writes a consistent copy of the database to path, replacing one already there (before
// an update: a new version may change the schema).
func (s *Store) CopyTo(path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	_, err := s.db.Exec(`VACUUM INTO ?`, path)
	return err
}

// Ping reports whether the database answers.
func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

func (s *Store) now() int64 { return s.Now().Unix() }

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ---------------------------------------------------------------- board

// Board returns columns, products and cards, each in display order.
func (s *Store) Board(ctx context.Context) (Board, error) {
	var b Board
	var err error
	if b.Columns, err = s.Columns(ctx); err != nil {
		return b, err
	}
	if b.Products, err = s.Products(ctx); err != nil {
		return b, err
	}
	if b.Cards, err = s.Cards(ctx, 0); err != nil {
		return b, err
	}
	return b, nil
}

// ---------------------------------------------------------------- products

const productCols = `id, name, description, color, position, archived, created_at, updated_at`

func scanProduct(sc interface{ Scan(...any) error }) (Product, error) {
	var p Product
	var archived int
	err := sc.Scan(&p.ID, &p.Name, &p.Description, &p.Color, &p.Position, &archived, &p.CreatedAt, &p.UpdatedAt)
	p.Archived = archived != 0
	return p, err
}

// Products lists all products, active ones first, then by position and name.
func (s *Store) Products(ctx context.Context) ([]Product, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+productCols+` FROM products ORDER BY archived, position, name COLLATE NOCASE, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Product{}
	for rows.Next() {
		p, err := scanProduct(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, p)
	}
	return list, rows.Err()
}

// Product returns one product.
func (s *Store) Product(ctx context.Context, id int64) (Product, error) {
	p, err := scanProduct(s.db.QueryRowContext(ctx, `SELECT `+productCols+` FROM products WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	return p, err
}

// ProductNameTaken reports whether another product (not except) has this name, ignoring case.
func (s *Store) ProductNameTaken(ctx context.Context, name string, except int64) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM products WHERE name = ? COLLATE NOCASE AND id != ?`, name, except).Scan(&n)
	return n > 0, err
}

// CreateProduct adds a product at the end.
func (s *Store) CreateProduct(ctx context.Context, p Product) (Product, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	var pos int
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(position) + 1, 0) FROM products`).Scan(&pos); err != nil {
		return p, err
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO products (name, description, color, position, archived, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, p.Name, p.Description, p.Color, pos, b2i(p.Archived), now, now)
	if err != nil {
		return p, err
	}
	id, _ := res.LastInsertId()
	return s.Product(ctx, id)
}

// UpdateProduct changes name, description, colour and the archive flag.
func (s *Store) UpdateProduct(ctx context.Context, id int64, p Product) (Product, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.ExecContext(ctx, `UPDATE products SET name = ?, description = ?, color = ?, archived = ?, updated_at = ? WHERE id = ?`,
		p.Name, p.Description, p.Color, b2i(p.Archived), s.now(), id)
	if err != nil {
		return p, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return p, ErrNotFound
	}
	return s.Product(ctx, id)
}

// DeleteProduct removes a product; its cards stay, without a product.
func (s *Store) DeleteProduct(ctx context.Context, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE cards SET product_id = NULL, updated_at = ? WHERE product_id = ?`, s.now(), id); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM products WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

// ---------------------------------------------------------------- columns

const columnCols = `id, name, position, wip_limit, done, created_at, updated_at`

func scanColumn(sc interface{ Scan(...any) error }) (Column, error) {
	var c Column
	var done int
	err := sc.Scan(&c.ID, &c.Name, &c.Position, &c.WIPLimit, &done, &c.CreatedAt, &c.UpdatedAt)
	c.Done = done != 0
	return c, err
}

// Columns lists the columns from left to right.
func (s *Store) Columns(ctx context.Context) ([]Column, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+columnCols+` FROM columns ORDER BY position, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Column{}
	for rows.Next() {
		c, err := scanColumn(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, c)
	}
	return list, rows.Err()
}

// Column returns one column.
func (s *Store) Column(ctx context.Context, id int64) (Column, error) {
	c, err := scanColumn(s.db.QueryRowContext(ctx, `SELECT `+columnCols+` FROM columns WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	return c, err
}

// CreateColumn adds a column at the right end.
func (s *Store) CreateColumn(ctx context.Context, c Column) (Column, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	var pos int
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(position) + 1, 0) FROM columns`).Scan(&pos); err != nil {
		return c, err
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO columns (name, position, wip_limit, done, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
		c.Name, pos, c.WIPLimit, b2i(c.Done), now, now)
	if err != nil {
		return c, err
	}
	id, _ := res.LastInsertId()
	return s.Column(ctx, id)
}

// UpdateColumn changes name, WIP limit and the Done flag. Turning Done on or off stamps or
// clears done_at of the cards in it.
func (s *Store) UpdateColumn(ctx context.Context, id int64, c Column) (Column, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return c, err
	}
	defer tx.Rollback()
	now := s.now()
	res, err := tx.ExecContext(ctx, `UPDATE columns SET name = ?, wip_limit = ?, done = ?, updated_at = ? WHERE id = ?`,
		c.Name, c.WIPLimit, b2i(c.Done), now, id)
	if err != nil {
		return c, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return c, ErrNotFound
	}
	if c.Done {
		_, err = tx.ExecContext(ctx, `UPDATE cards SET done_at = ? WHERE column_id = ? AND done_at = 0`, now, id)
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE cards SET done_at = 0 WHERE column_id = ?`, id)
	}
	if err != nil {
		return c, err
	}
	if err := tx.Commit(); err != nil {
		return c, err
	}
	return s.Column(ctx, id)
}

// DeleteColumn removes an empty column; the board keeps at least one.
func (s *Store) DeleteColumn(ctx context.Context, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.Column(ctx, id); err != nil {
		return err
	}
	var cards, cols int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM cards WHERE column_id = ?`, id).Scan(&cards); err != nil {
		return err
	}
	if cards > 0 {
		return ErrColumnNotEmpty
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM columns`).Scan(&cols); err != nil {
		return err
	}
	if cols <= 1 {
		return ErrLastColumn
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM columns WHERE id = ?`, id); err != nil {
		return err
	}
	return s.renumberColumnsLocked(ctx)
}

func (s *Store) renumberColumnsLocked(ctx context.Context) error {
	cols, err := s.Columns(ctx)
	if err != nil {
		return err
	}
	for i, c := range cols {
		if c.Position != i {
			if _, err := s.db.ExecContext(ctx, `UPDATE columns SET position = ? WHERE id = ?`, i, c.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// ReorderColumns puts the columns in the order of ids, which must name every column once.
func (s *Store) ReorderColumns(ctx context.Context, ids []int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cols, err := s.Columns(ctx)
	if err != nil {
		return err
	}
	if len(ids) != len(cols) {
		return ErrNotFound
	}
	known := map[int64]bool{}
	for _, c := range cols {
		known[c.ID] = true
	}
	seen := map[int64]bool{}
	for _, id := range ids {
		if !known[id] || seen[id] {
			return ErrNotFound
		}
		seen[id] = true
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i, id := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE columns SET position = ? WHERE id = ?`, i, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ---------------------------------------------------------------- cards

const cardCols = `id, column_id, COALESCE(product_id, 0), position, title, description, kind, priority, due, release,
	labels, checklist, created_at, updated_at, done_at`

func scanCard(sc interface{ Scan(...any) error }) (Card, error) {
	var c Card
	var labels, checklist string
	err := sc.Scan(&c.ID, &c.ColumnID, &c.ProductID, &c.Position, &c.Title, &c.Description, &c.Kind, &c.Priority,
		&c.Due, &c.Release, &labels, &checklist, &c.CreatedAt, &c.UpdatedAt, &c.DoneAt)
	if err != nil {
		return c, err
	}
	_ = json.Unmarshal([]byte(labels), &c.Labels)
	_ = json.Unmarshal([]byte(checklist), &c.Checklist)
	if c.Labels == nil {
		c.Labels = []string{}
	}
	if c.Checklist == nil {
		c.Checklist = []CheckItem{}
	}
	return c, nil
}

// Cards lists the cards of one product (0: all) by column and position.
func (s *Store) Cards(ctx context.Context, productID int64) ([]Card, error) {
	q := `SELECT ` + cardCols + ` FROM cards`
	var args []any
	if productID > 0 {
		q += ` WHERE product_id = ?`
		args = append(args, productID)
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY column_id, position, id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Card{}
	for rows.Next() {
		c, err := scanCard(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, c)
	}
	return list, rows.Err()
}

// Card returns one card.
func (s *Store) Card(ctx context.Context, id int64) (Card, error) {
	c, err := scanCard(s.db.QueryRowContext(ctx, `SELECT `+cardCols+` FROM cards WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	return c, err
}

func nullID(id int64) any {
	if id <= 0 {
		return nil
	}
	return id
}

func encode(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// doneAt is the done_at a card gets in column col: kept when it was already done.
func (s *Store) doneAt(ctx context.Context, col int64, before int64) (int64, error) {
	c, err := s.Column(ctx, col)
	if err != nil {
		return 0, err
	}
	switch {
	case !c.Done:
		return 0, nil
	case before > 0:
		return before, nil
	}
	return s.now(), nil
}

// CreateCard adds a card at the end of its column (or at the top with top).
func (s *Store) CreateCard(ctx context.Context, c Card, top bool) (Card, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	done, err := s.doneAt(ctx, c.ColumnID, 0)
	if err != nil {
		return c, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return c, err
	}
	defer tx.Rollback()
	var pos int
	if top {
		if _, err := tx.ExecContext(ctx, `UPDATE cards SET position = position + 1 WHERE column_id = ?`, c.ColumnID); err != nil {
			return c, err
		}
	} else if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(position) + 1, 0) FROM cards WHERE column_id = ?`, c.ColumnID).Scan(&pos); err != nil {
		return c, err
	}
	now := s.now()
	res, err := tx.ExecContext(ctx, `INSERT INTO cards (column_id, product_id, position, title, description, kind, priority, due,
		release, labels, checklist, created_at, updated_at, done_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ColumnID, nullID(c.ProductID), pos, c.Title, c.Description, c.Kind, c.Priority, c.Due, c.Release,
		encode(c.Labels), encode(c.Checklist), now, now, done)
	if err != nil {
		return c, err
	}
	if err := tx.Commit(); err != nil {
		return c, err
	}
	id, _ := res.LastInsertId()
	return s.Card(ctx, id)
}

// UpdateCard changes a card's content. A new column puts it at the end there.
func (s *Store) UpdateCard(ctx context.Context, id int64, c Card) (Card, error) {
	return s.UpdateCardWith(ctx, id, func(Card) (Card, error) { return c, nil })
}

// UpdateCardWith reads the card, lets change compute its new content from it and writes that, all in
// one step: no other change to the card can come in between. An error from change is returned as it
// is, with the card unchanged. change may read the store, but not write to it.
func (s *Store) UpdateCardWith(ctx context.Context, id int64, change func(old Card) (Card, error)) (Card, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	old, err := s.Card(ctx, id)
	if err != nil {
		return old, err
	}
	c, err := change(old)
	if err != nil {
		return old, err
	}
	pos := old.Position
	done := old.DoneAt
	if c.ColumnID != old.ColumnID {
		if done, err = s.doneAt(ctx, c.ColumnID, old.DoneAt); err != nil {
			return c, err
		}
		if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(position) + 1, 0) FROM cards WHERE column_id = ?`, c.ColumnID).Scan(&pos); err != nil {
			return c, err
		}
	}
	_, err = s.db.ExecContext(ctx, `UPDATE cards SET column_id = ?, product_id = ?, position = ?, title = ?, description = ?,
		kind = ?, priority = ?, due = ?, release = ?, labels = ?, checklist = ?, updated_at = ?, done_at = ? WHERE id = ?`,
		c.ColumnID, nullID(c.ProductID), pos, c.Title, c.Description, c.Kind, c.Priority, c.Due, c.Release,
		encode(c.Labels), encode(c.Checklist), s.now(), done, id)
	if err != nil {
		return c, err
	}
	if c.ColumnID != old.ColumnID {
		if err := s.renumberCardsLocked(ctx, old.ColumnID); err != nil {
			return c, err
		}
	}
	return s.Card(ctx, id)
}

// DeleteCard removes a card.
func (s *Store) DeleteCard(ctx context.Context, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	old, err := s.Card(ctx, id)
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM cards WHERE id = ?`, id); err != nil {
		return err
	}
	return s.renumberCardsLocked(ctx, old.ColumnID)
}

// MoveCard puts a card into column col at index (clamped to the column's length).
func (s *Store) MoveCard(ctx context.Context, id, col int64, index int) (Card, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	card, err := s.Card(ctx, id)
	if err != nil {
		return card, err
	}
	done := card.DoneAt
	if col != card.ColumnID {
		if done, err = s.doneAt(ctx, col, card.DoneAt); err != nil {
			return card, err
		}
	}
	ids, err := s.cardIDsLocked(ctx, col)
	if err != nil {
		return card, err
	}
	order := make([]int64, 0, len(ids)+1)
	for _, x := range ids {
		if x != id {
			order = append(order, x)
		}
	}
	if index < 0 {
		index = 0
	}
	if index > len(order) {
		index = len(order)
	}
	order = append(order[:index], append([]int64{id}, order[index:]...)...)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return card, err
	}
	defer tx.Rollback()
	now := s.now()
	if _, err := tx.ExecContext(ctx, `UPDATE cards SET column_id = ?, done_at = ?, updated_at = ? WHERE id = ?`, col, done, now, id); err != nil {
		return card, err
	}
	for i, x := range order {
		if _, err := tx.ExecContext(ctx, `UPDATE cards SET position = ? WHERE id = ?`, i, x); err != nil {
			return card, err
		}
	}
	if err := tx.Commit(); err != nil {
		return card, err
	}
	if col != card.ColumnID {
		if err := s.renumberCardsLocked(ctx, card.ColumnID); err != nil {
			return card, err
		}
	}
	return s.Card(ctx, id)
}

func (s *Store) cardIDsLocked(ctx context.Context, col int64) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM cards WHERE column_id = ? ORDER BY position, id`, col)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Store) renumberCardsLocked(ctx context.Context, col int64) error {
	ids, err := s.cardIDsLocked(ctx, col)
	if err != nil {
		return err
	}
	for i, id := range ids {
		if _, err := s.db.ExecContext(ctx, `UPDATE cards SET position = ? WHERE id = ? AND position != ?`, i, id, i); err != nil {
			return err
		}
	}
	return nil
}

// ---------------------------------------------------------------- statistics

// ProductStats counts open and finished cards per product.
type ProductStats struct {
	Open int `json:"open"`
	Done int `json:"done"`
}

// Stats returns the counts per product id (0: cards without a product).
func (s *Store) Stats(ctx context.Context) (map[int64]ProductStats, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT COALESCE(c.product_id, 0), k.done, COUNT(*) FROM cards c
		JOIN columns k ON k.id = c.column_id GROUP BY 1, 2`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]ProductStats{}
	for rows.Next() {
		var id int64
		var done, n int
		if err := rows.Scan(&id, &done, &n); err != nil {
			return nil, err
		}
		st := out[id]
		if done != 0 {
			st.Done += n
		} else {
			st.Open += n
		}
		out[id] = st
	}
	return out, rows.Err()
}

// Labels returns every label in use, sorted, for suggestions.
func (s *Store) Labels(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT j.value FROM cards, json_each(cards.labels) j ORDER BY j.value COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var l string
		if err := rows.Scan(&l); err != nil {
			return nil, err
		}
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out, rows.Err()
}
