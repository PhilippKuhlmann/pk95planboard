// Package demo fills a fresh database with sample data for PK95_DEMO=1 (ui-kit README → Demo
// mode): products and cards of the fictional Muster GmbH, due dates relative to the start.
package demo

import (
	"context"
	"time"

	"pk95planboard/internal/store"
)

type card struct {
	col      int // index into the default columns
	product  int // index into products, -1: none
	title    string
	desc     string
	kind     string
	priority string
	dueDays  int // 0: none
	release  string
	labels   []string
	check    []store.CheckItem
}

var products = []store.Product{
	{Name: "Kundenportal", Description: "Self-Service für die Kunden der Muster GmbH: Verträge, Rechnungen, Tickets.", Color: "cerulean"},
	{Name: "Mobile App", Description: "iOS- und Android-App zum Kundenportal.", Color: "violet"},
	{Name: "Website", Description: "muster.example – Produktseiten, Blog und Kontakt.", Color: "emerald"},
	{Name: "Interne Tools", Description: "Kleine Helfer für Vertrieb und Support.", Color: "amber"},
}

func ci(text string, done bool) store.CheckItem { return store.CheckItem{Text: text, Done: done} }

var cards = []card{
	{0, 0, "Rechnungen als PDF herunterladen", "Kunden wollen alle Rechnungen eines Jahres als ZIP.", "feature", "normal", 0, "2.0", []string{"Rechnungen"}, nil},
	{0, 1, "Push-Mitteilung bei neuer Rechnung", "", "feature", "low", 0, "", []string{"Benachrichtigungen"}, nil},
	{0, 2, "Blog mit Tags und Suche", "Artikel nach Themen filtern, Volltextsuche.", "improvement", "low", 0, "", []string{"Content"}, nil},
	{0, -1, "Dark Mode für alle Oberflächen", "Einheitlich über Portal, App und Website.", "feature", "normal", 0, "", []string{"UI"}, nil},

	{1, 0, "Zwei-Faktor-Anmeldung", "TOTP und Passkeys für das Kundenkonto.", "feature", "high", 21, "1.6", []string{"Sicherheit"},
		[]store.CheckItem{ci("Konzept abstimmen", true), ci("TOTP einbauen", false), ci("Passkeys einbauen", false), ci("Hilfeseite schreiben", false)}},
	{1, 1, "Offline-Modus für Verträge", "Verträge ohne Netz ansehen.", "feature", "normal", 35, "3.1", []string{"Offline"}, nil},
	{1, 3, "Export der Supportfälle nach CSV", "", "task", "low", 14, "", []string{"Support"}, nil},

	{2, 0, "Ticketsystem: Anhänge bis 25 MB", "Upload direkt in S3, Fortschrittsbalken.", "improvement", "high", 5, "1.5", []string{"Tickets"},
		[]store.CheckItem{ci("Upload-Endpunkt", true), ci("Fortschrittsbalken", true), ci("Virenscan", false)}},
	{2, 1, "Absturz beim Öffnen alter Rechnungen", "Tritt nur unter Android 12 auf, Rechnungen vor 2024.", "bug", "critical", 2, "3.0.2", []string{"Android"}, nil},
	{2, 2, "Neue Startseite", "Entwurf ist abgestimmt, Umsetzung läuft.", "feature", "normal", 10, "", []string{"UI", "Content"},
		[]store.CheckItem{ci("Hero-Bereich", true), ci("Produktkacheln", false), ci("Kundenstimmen", false)}},

	{3, 0, "Vertragsübersicht schneller laden", "Seitenweise laden, Abfragen bündeln.", "improvement", "normal", 3, "1.5", []string{"Performance"}, nil},
	{3, 3, "Angebotsrechner für den Vertrieb", "", "feature", "normal", -2, "", []string{"Vertrieb"},
		[]store.CheckItem{ci("Preislogik", true), ci("PDF-Angebot", true)}},

	{4, 0, "Passwort zurücksetzen per E-Mail", "", "feature", "high", 0, "1.4", []string{"Sicherheit"}, nil},
	{4, 1, "Anmeldung mit Face ID", "", "feature", "normal", 0, "3.0", []string{"Sicherheit"}, nil},
	{4, 2, "Cookie-Banner nach neuer Vorgabe", "", "task", "high", 0, "", []string{"Recht"}, nil},
}

// Seed adds the sample products and cards to a fresh store with the default columns.
func Seed(ctx context.Context, s *store.Store, now time.Time) error {
	ps := make([]store.Product, 0, len(products))
	for _, p := range products {
		created, err := s.CreateProduct(ctx, p)
		if err != nil {
			return err
		}
		ps = append(ps, created)
	}
	cols, err := s.Columns(ctx)
	if err != nil {
		return err
	}
	for _, c := range cards {
		if c.col >= len(cols) {
			continue
		}
		in := store.Card{ColumnID: cols[c.col].ID, Title: c.title, Description: c.desc, Kind: c.kind,
			Priority: c.priority, Release: c.release, Labels: c.labels, Checklist: c.check}
		if c.product >= 0 {
			in.ProductID = ps[c.product].ID
		}
		if c.dueDays != 0 {
			in.Due = now.AddDate(0, 0, c.dueDays).Format("2006-01-02")
		}
		if in.Labels == nil {
			in.Labels = []string{}
		}
		if in.Checklist == nil {
			in.Checklist = []store.CheckItem{}
		}
		if _, err := s.CreateCard(ctx, in, false); err != nil {
			return err
		}
	}
	return nil
}
