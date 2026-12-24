// Package update is the page Einstellungen → Aktualisierung: PK95 PlanBoard looks for signed
// releases on GitHub and asks the helper (internal/selfupdate) to install one, by click or, when
// switched on, by itself at night.
package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"pk95planboard/internal/selfupdate"
)

const (
	checkEvery = 12 * time.Hour
	// helperWait: the path unit reacts at once; after this time the helper does not run.
	helperWait = 2 * time.Minute
	// Automatic installs happen between these hours (local time): nobody plans then.
	nightFrom, nightTo = 3, 5
	stateFile          = "update/state.json"
)

// Config wires the manager.
type Config struct {
	Version string
	DataDir string
	Demo    bool
	// Backup writes a copy of the database to path before an install.
	Backup func(path string) error
}

// Manager keeps the state of updates.
type Manager struct {
	c   Config
	now func() time.Time
	mu  sync.Mutex
}

// New builds the manager.
func New(c Config) *Manager { return &Manager{c: c, now: time.Now} }

// Info is what the page shows.
type Info struct {
	Current     string `json:"current"`
	Latest      string `json:"latest"`
	Available   bool   `json:"available"`
	Notes       string `json:"notes"`
	Released    int64  `json:"released"`
	Checked     int64  `json:"checked"`
	Error       string `json:"error,omitempty"`
	AutoCheck   bool   `json:"auto_check"`
	AutoInstall bool   `json:"auto_install"`
	Window      string `json:"window"`
	// Source: this build knows where updates come from. Helper: it can install with a click.
	Source    bool `json:"source"`
	Helper    bool `json:"helper"`
	Container bool `json:"container"`
	Demo      bool `json:"demo"`
	// Phase of the last update: requested, running, done, failed.
	Phase        string `json:"phase,omitempty"`
	Step         string `json:"step,omitempty"`
	PhaseVersion string `json:"phase_version,omitempty"`
	PhaseError   string `json:"phase_error,omitempty"`
	Restored     bool   `json:"restored,omitempty"`
	Finished     int64  `json:"finished,omitempty"`
	CanInstall   bool   `json:"can_install"`
	Reason       string `json:"reason,omitempty"`
}

type state struct {
	Latest      string `json:"latest"`
	Notes       string `json:"notes"`
	Released    int64  `json:"released"`
	Checked     int64  `json:"checked"`
	Error       string `json:"error,omitempty"`
	AutoOff     bool   `json:"auto_off,omitempty"`
	AutoInstall bool   `json:"auto_install,omitempty"`
	// AutoTried: the newest version the night asked for; a failed one is not asked again.
	AutoTried string `json:"auto_tried,omitempty"`
	Reported  string `json:"reported,omitempty"` // "<version>/<time>" of the last logged result
}

func (m *Manager) load() state {
	var st state
	b, err := os.ReadFile(filepath.Join(m.c.DataDir, stateFile))
	if err == nil {
		err = json.Unmarshal(b, &st)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Warn("update state", "error", err)
	}
	return st
}

// change changes the stored state under the lock.
func (m *Manager) change(f func(*state)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.changeLocked(f)
}

func (m *Manager) changeLocked(f func(*state)) error {
	st := m.load()
	f(&st)
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	path := filepath.Join(m.c.DataDir, stateFile)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// shortError: what the page shows of a failed check, a short German sentence (the part before
// the details, which name addresses and Go errors); the whole error goes to the log.
func shortError(err error) string {
	slog.Warn("update check", "error", err)
	s := err.Error()
	if i := strings.Index(s, ": "); i > 0 {
		s = s[:i]
	}
	return sentence(s)
}

// sentence turns an error text into a sentence for the page.
func sentence(s string) string {
	if s == "" {
		return ""
	}
	r := []rune(s)
	s = strings.ToUpper(string(r[:1])) + string(r[1:])
	if !strings.ContainsAny(s[len(s)-1:], ".!?") {
		s += "."
	}
	return s
}

// phase returns the last update and whether one is under way.
func (m *Manager) phase() (selfupdate.Status, string, bool) {
	now := time.Now() // the helper stamps with the real clock
	s, ok := selfupdate.LastStatus()
	s.Error = sentence(s.Error)
	if v, at, asked := selfupdate.Requested(m.c.DataDir); asked {
		if now.Sub(at) < helperWait {
			return selfupdate.Status{Version: v}, "requested", true
		}
		return selfupdate.Status{Version: v, Finished: at.Unix(),
			Error: "Der Update-Helfer reagiert nicht (systemctl status pk95planboard-update.path)."}, selfupdate.Failed, false
	}
	if !ok {
		return s, "", false
	}
	if s.State == selfupdate.Running && now.Sub(time.Unix(s.Started, 0)) > selfupdate.MaxRun {
		s.State, s.Error = selfupdate.Failed, "Der Update-Helfer wurde unterbrochen (journalctl -u pk95planboard-update)."
	}
	return s, s.State, s.State == selfupdate.Running
}

func inContainer() bool {
	for _, f := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(f); err == nil {
			return true
		}
	}
	return false
}

// Info returns the known state.
func (m *Manager) Info() Info {
	st := m.load()
	info := Info{Current: m.c.Version, Latest: st.Latest, Available: selfupdate.Newer(st.Latest, m.c.Version), Notes: st.Notes,
		Released: st.Released, Checked: st.Checked, Error: st.Error, AutoCheck: !st.AutoOff, AutoInstall: st.AutoInstall,
		Window: fmt.Sprintf("%d und %d Uhr", nightFrom, nightTo), Source: selfupdate.Enabled(), Demo: m.c.Demo}
	busy := false
	if !m.c.Demo {
		info.Helper, info.Container = selfupdate.HelperReady(), inContainer()
		var s selfupdate.Status
		s, info.Phase, busy = m.phase()
		info.Step, info.PhaseVersion, info.PhaseError, info.Restored, info.Finished = s.Step, s.Version, s.Error, s.Restored, s.Finished
	}
	switch {
	case m.c.Demo:
		info.Reason = "In der Demo nicht möglich."
	case !info.Source:
		info.Reason = "In dieser Fassung ist keine Update-Quelle hinterlegt."
	case busy:
		info.Reason = "Das Update läuft bereits."
	case !info.Available:
		info.Reason = "Es ist keine neuere Version bekannt."
	case !info.Helper:
		info.Reason = "Der Update-Helfer ist nicht eingerichtet."
	default:
		info.CanInstall = true
	}
	return info
}

// ErrDemo: the demo does not look outside or install.
var ErrDemo = errors.New("In der Demo nicht möglich.")

// SetOptions turns the regular look and the automatic install on or off; nil keeps a value.
func (m *Manager) SetOptions(autoCheck, autoInstall *bool) error {
	if m.c.Demo {
		return ErrDemo
	}
	return m.change(func(st *state) {
		if autoCheck != nil {
			st.AutoOff = !*autoCheck
		}
		if autoInstall != nil {
			st.AutoInstall = *autoInstall
		}
	})
}

// Check looks for the newest release; a failure also stands in the answer (error).
func (m *Manager) Check(ctx context.Context) (Info, error) {
	if m.c.Demo {
		return m.Info(), ErrDemo
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	rel, err := selfupdate.Client{Version: m.c.Version}.Release(ctx, "")
	serr := m.change(func(st *state) {
		st.Checked, st.Error = m.now().Unix(), ""
		if err != nil {
			st.Error = shortError(err)
			return
		}
		notes := strings.TrimSpace(rel.Notes)
		if r := []rune(notes); len(r) > 4000 {
			notes = string(r[:4000]) + " …"
		}
		st.Latest, st.Notes, st.Released = rel.Version, notes, rel.Released
	})
	return m.Info(), errors.Join(err, serr)
}

// Install asks the helper to install the newest known release.
func (m *Manager) Install(by string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	info := m.Info()
	if !info.CanInstall {
		return errors.New(info.Reason)
	}
	if m.c.Backup != nil {
		if err := os.MkdirAll(filepath.Join(m.c.DataDir, "update"), 0o700); err != nil {
			return err
		}
		if err := m.c.Backup(filepath.Join(m.c.DataDir, "update", "before-update.db")); err != nil {
			return fmt.Errorf("Datenbank sichern: %w", err)
		}
	}
	if err := selfupdate.Request(m.c.DataDir, info.Latest, time.Now()); err != nil {
		return fmt.Errorf("Update anfordern: %w", err)
	}
	slog.Info("update requested", "from", m.c.Version, "to", info.Latest, "by", by)
	return nil
}

// Run looks regularly until ctx ends.
func (m *Manager) Run(ctx context.Context) {
	if m.c.Demo {
		return
	}
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		m.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Tick looks for new versions when it is time, installs one at night when switched on and logs
// the result of an update once.
func (m *Manager) Tick(ctx context.Context) {
	if m.c.Demo || !selfupdate.Enabled() {
		return
	}
	st := m.load()
	now := m.now()
	if (!st.AutoOff || st.AutoInstall) && now.Unix()-st.Checked >= int64(checkEvery.Seconds()) {
		if _, err := m.Check(ctx); err != nil {
			slog.Warn("update check", "error", err)
		}
		st = m.load()
	}
	if h := now.Hour(); st.AutoInstall && h >= nightFrom && h < nightTo {
		if info := m.Info(); info.CanInstall && st.AutoTried != info.Latest {
			if err := m.change(func(st *state) { st.AutoTried = info.Latest }); err == nil {
				if err := m.Install("automatisch"); err != nil {
					slog.Warn("automatic update", "error", err)
				}
			}
		}
	}
	s, phase, _ := m.phase()
	key := fmt.Sprintf("%s/%d", s.Version, max(s.Started, s.Finished))
	if phase != selfupdate.Done && phase != selfupdate.Failed || st.Reported == key {
		return
	}
	if err := m.change(func(st *state) { st.Reported = key }); err != nil {
		return
	}
	if phase == selfupdate.Done {
		slog.Info("updated", "from", s.From, "to", s.Version)
	} else {
		slog.Warn("update failed", "to", s.Version, "error", s.Error, "restored", s.Restored)
	}
}
