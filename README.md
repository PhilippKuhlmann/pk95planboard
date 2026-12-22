# PK95 PlanBoard

Kanban-Board für Features und Produkte – im Stil der übrigen PK95-Anwendungen
(PK95 Core UI-Kit, hell/dunkel, Passkeys). Ein einzelnes Go-Binary, Daten in
SQLite, keine externen Dienste.

## Funktionen

- **Board** mit frei konfigurierbaren Spalten (Standard: Ideen, Geplant,
  In Arbeit, Test, Fertig), Drag & Drop und Tastatur (Karte fokussieren,
  Umschalt + Pfeil links/rechts verschiebt sie).
- **Karten** mit Art (Feature, Verbesserung, Fehler, Aufgabe), Priorität,
  Fälligkeit, Release, Beschreibung, Labels und Checkliste.
- **Produkte** mit Farbe; Karten tragen die Produktfarbe, das Board lässt sich
  nach Produkt, Art und Text filtern. Fortschritt je Produkt (offen/fertig).
- **WIP-Limits** je Spalte; eine Fertig-Spalte stempelt das Erledigt-Datum.
- REST-API unter `/api/…` (Bearer-Token oder Sitzung) und das
  PK95-Core-Protokoll unter `/core/…`.
- **MCP-Schnittstelle** unter `/mcp`, damit KI-Assistenten wie Claude das
  Board lesen und bearbeiten können.

## Installation (Linux mit systemd)

Als root:

```bash
curl -fsSL https://github.com/PhilippKuhlmann/pk95planboard/releases/latest/download/install.sh | sh
```

Optional mit Port und Adresse: `… | sh -s -- --listen :8095 --url https://planboard.example.com`.
Der Installer lädt die signierte Version, legt den Dienst `pk95planboard` und den Update-Helfer
an und zeigt einmalig Passwort und API-Token. Einstellungen stehen danach in
`/etc/pk95planboard/pk95planboard.env`.

## Aktualisierung

Unter **Einstellungen → Aktualisierung** sieht PK95 PlanBoard alle 12 Stunden auf GitHub nach
neuen Versionen (übertragen wird nur die Versionsnummer) und installiert sie per Klick – oder,
wenn eingeschaltet, automatisch nachts zwischen 3 und 5 Uhr.

- Der Server darf sein eigenes Programm nicht ändern. Er legt nur eine Anfrage ab; der
  **Update-Helfer** (systemd-Path-Unit, root) lädt die Version selbst, prüft Signatur
  (Ed25519) und Prüfsumme und tauscht das Programm.
- Vorher wird die Datenbank gesichert (`<Daten>/update/before-update.db`). Startet die neue
  Version nicht, holt der Helfer die bisherige zurück.
- Ohne den Installer einmalig einrichten: `sudo pk95planboard update-helper install`
  (entfernen: `update-helper uninstall`).
- Unter PK95 Core übernimmt Core die Updates; die Seite gibt es dann nicht.

## Starten (Entwicklung)

Demo mit Beispieldaten (Anmeldung `demo` / `pk95-demo-2026`):

```bash
PK95_DEMO=1 PK95PLANBOARD_LISTEN=127.0.0.1:8095 go run .
```

Eigener Betrieb:

```bash
go build -o pk95planboard .
PK95PLANBOARD_DATA_DIR=./data PK95_UI_PASSWORD='…' ./pk95planboard
```

Dann <http://localhost:8095> öffnen.

## Konfiguration

| Variable | Standard | Bedeutung |
|---|---|---|
| `PK95PLANBOARD_LISTEN` | `0.0.0.0:8095` | Adresse und Port |
| `PK95PLANBOARD_DATA_DIR` | `/var/lib/pk95planboard` | Ordner für Datenbank und Sitzungen |
| `PK95PLANBOARD_TOKEN` | – | Bearer-Token für API und MCP (mind. 32 Zeichen) |
| `PK95_UI_USER` | `admin` | Benutzername der Weboberfläche |
| `PK95_UI_PASSWORD` / `PK95_UI_PASSWORD_HASH` | – | Schaltet die Weboberfläche ein (Hash: bcrypt) |
| `PK95_UI_URL` | – | Öffentliche URL, z. B. `https://planboard.example.com`; schaltet Passkeys ein |
| `PK95_TRUSTED_PROXIES` | – | IP-Adressen oder Netze (CIDR) des eigenen Reverse-Proxys, mit Komma getrennt, z. B. `192.0.2.10` |
| `PK95_DEMO` | – | `1` = Demo mit Beispieldaten in einem temporären Ordner |
| `PK95_CORE_MODE` / `PK95_CORE_TOKEN` | – | Betrieb hinter PK95 Core (eigene Oberfläche aus) |

Ohne Passwort läuft nur die API.

Nach fünf falschen Anmeldungen wartet eine Adresse 15 Minuten. Hinter einem Reverse-Proxy kommen alle
Besucher von seiner Adresse; mit `PK95_TRUSTED_PROXIES` zählt dann die Besucheradresse aus
`X-Forwarded-For`, aber nur, wenn die Anfrage wirklich von einem dieser Proxys kommt. Ohne die Variable
wird der Header nicht beachtet.

„Angemeldet bleiben“ gilt 30 Tage, auch über einen Neustart. Wer Benutzername oder Passwort ändert,
beendet damit beim nächsten Start alle gemerkten Anmeldungen.

## MCP (Claude & Co.)

Ist ein Token gesetzt, bietet PlanBoard unter `/mcp` einen MCP-Server
(Streamable HTTP). Er verlangt dasselbe Bearer-Token wie die API und nutzt
deren Prüfungen.

Token erzeugen und PlanBoard damit starten:

```bash
export PK95PLANBOARD_TOKEN=$(openssl rand -hex 32)
```

In Claude Code einbinden:

```bash
claude mcp add --transport http planboard http://localhost:8095/mcp --header "Authorization: Bearer $PK95PLANBOARD_TOKEN"
```

Werkzeuge:

| Tool | |
|---|---|
| `get_board` | Spalten mit Karten, filterbar nach Produkt, Spalte, Art, Text |
| `get_card` | eine Karte mit Beschreibung und Checkliste |
| `create_card` / `update_card` | Karte anlegen bzw. ändern |
| `move_card` | Karte in eine Spalte verschieben (meldet überschrittene WIP-Limits) |
| `delete_card` | Karte löschen |
| `list_products` / `create_product` / `update_product` / `delete_product` | Produkte, auch archivieren |
| `list_columns` | Spalten mit WIP-Limit und Kartenzahl |

Spalten und Produkte werden per Name oder ID angegeben. Spalten selbst
(anlegen, umbenennen, sortieren) bleiben der Weboberfläche vorbehalten.

## API (Auszug)

| Methode | Pfad | |
|---|---|---|
| GET | `/api/board` | Spalten, Karten und Produkte |
| GET/POST | `/api/products` | Produkte mit offen/fertig-Zählern |
| PUT/DELETE | `/api/products/{id}` | |
| GET/POST | `/api/columns` | |
| PUT | `/api/columns/order` | `{"ids":[…]}` |
| PUT/DELETE | `/api/columns/{id}` | Löschen nur, wenn leer |
| POST | `/api/cards` | |
| GET/PUT/DELETE | `/api/cards/{id}` | `PUT`: nur die zu ändernden Felder, optional mit `base` (siehe unten) |
| POST | `/api/cards/{id}/move` | `{"column_id":3,"index":0}` |

Fehler bei Eingaben kommen als `422` mit `{"error":…,"fields":{…}}`.

`PUT /api/cards/{id}` ändert die mitgeschickten Felder. Schickt der Aufrufer dazu `base` mit, also den
Stand dieser Felder, von dem er ausging (`{"title":"Neu","base":{"title":"Alt"}}`), werden Änderungen,
die inzwischen an anderer Stelle gemacht wurden, nicht überschrieben: Andere Felder bleiben, eine
Checkliste wird Punkt für Punkt zusammengeführt. Wurde dasselbe Feld an beiden Stellen verschieden
geändert, kommt `409` mit `{"error":…,"conflicts":{"feld":<aktueller Wert>},"card":{…}}`, und es wird
nichts gespeichert. Ohne `base` gilt wie bisher: Die mitgeschickten Felder werden gesetzt (so arbeiten die
MCP-Werkzeuge).

## Release

```bash
make release VERSION=0.1.0 NOTES=notes.md
gh release create v0.1.0 dist/release/* --notes-file notes.md
```

Signiert wird mit `~/.config/pk95planboard/release.key` (nur auf dem Entwicklungsrechner; der
öffentliche Schlüssel steht in `internal/selfupdate`). Ohne diesen Schlüssel nimmt keine
Installation mehr Updates an – bitte sicher aufbewahren.

## Lizenz

PK95 PlanBoard ist freie Software unter der [GNU Affero General Public License, Version 3](LICENSE)
(AGPL-3.0-only), Copyright © 2026 Philipp Kuhlmann. Du darfst es nutzen, ändern und weitergeben. Gibst du es weiter
oder bietest du eine geänderte Version über ein Netzwerk an, gehört der Quellcode unter derselben Lizenz dazu.
Mitgelieferte Bibliotheken, Schriften und Daten behalten ihre eigenen Lizenzen.
