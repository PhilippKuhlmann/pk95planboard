package update

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pk95planboard/internal/selfupdate"
)

// release serves a signed release of version as the newest one.
func release(t *testing.T, version string) {
	t.Helper()
	pub, key, _ := ed25519.GenerateKey(nil)
	raw, _ := json.Marshal(selfupdate.Manifest{Product: "pk95planboard", Version: version, Released: 1, Notes: "Neue Spalten",
		Files: map[string]selfupdate.File{"pk95planboard-linux-amd64": {SHA256: strings.Repeat("a", 64), Size: 1}}})
	files := map[string][]byte{"/latest/download/" + selfupdate.ManifestFile: raw,
		"/latest/download/" + selfupdate.SigFile: []byte(selfupdate.Sign(key, raw))}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if b, ok := files[r.URL.Path]; ok {
			_, _ = w.Write(b)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	oldBase, oldKeys, oldState := selfupdate.Base, selfupdate.Keys, selfupdate.StateDir
	t.Cleanup(func() { selfupdate.Base, selfupdate.Keys, selfupdate.StateDir = oldBase, oldKeys, oldState })
	selfupdate.Base, selfupdate.Keys = srv.URL, base64.StdEncoding.EncodeToString(pub)
	selfupdate.StateDir = t.TempDir()
}

func helperReady(t *testing.T) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(selfupdate.StateDir, "helper.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newManager(t *testing.T, backups *int) *Manager {
	t.Helper()
	m := New(Config{Version: "1.0.0", DataDir: t.TempDir(), Backup: func(path string) error {
		*backups++
		return os.WriteFile(path, []byte("db"), 0o600)
	}})
	return m
}

func ptr(b bool) *bool { return &b }

func TestCheckAndInstall(t *testing.T) {
	release(t, "1.1.0")
	backups := 0
	m := newManager(t, &backups)
	if i := m.Info(); i.Available || !i.AutoCheck || i.AutoInstall || !i.Source {
		t.Errorf("fresh: %+v", i)
	}
	i, err := m.Check(context.Background())
	if err != nil || !i.Available || i.Latest != "1.1.0" || i.Notes != "Neue Spalten" || i.Checked == 0 {
		t.Fatalf("check: %+v %v", i, err)
	}
	if i.CanInstall || i.Reason != "Der Update-Helfer ist nicht eingerichtet." {
		t.Errorf("without helper: %+v", i)
	}
	if err := m.Install("test"); err == nil {
		t.Error("installed without the helper")
	}
	helperReady(t)
	if err := m.Install("test"); err != nil {
		t.Fatal(err)
	}
	if v, _, ok := selfupdate.Requested(m.c.DataDir); !ok || v != "1.1.0" || backups != 1 {
		t.Errorf("request %q %v, backups %d", v, ok, backups)
	}
	if i := m.Info(); i.Phase != "requested" || i.CanInstall {
		t.Errorf("while requested: %+v", i)
	}
}

func TestOptions(t *testing.T) {
	release(t, "1.1.0")
	m := newManager(t, new(int))
	if err := m.SetOptions(ptr(false), ptr(true)); err != nil {
		t.Fatal(err)
	}
	if i := m.Info(); i.AutoCheck || !i.AutoInstall {
		t.Errorf("options: %+v", i)
	}
	if err := m.SetOptions(nil, ptr(false)); err != nil {
		t.Fatal(err)
	}
	if i := m.Info(); i.AutoCheck || i.AutoInstall {
		t.Errorf("nil must keep auto_check: %+v", i)
	}
	d := New(Config{Version: "1.0.0", DataDir: t.TempDir(), Demo: true})
	if err := d.SetOptions(ptr(true), nil); err != ErrDemo {
		t.Errorf("demo: %v", err)
	}
	if i := d.Info(); i.CanInstall || i.Reason != "In der Demo nicht möglich." {
		t.Errorf("demo info: %+v", i)
	}
}

// At night the manager installs a new version once; a failed one is not asked again.
func TestAutoInstall(t *testing.T) {
	release(t, "1.1.0")
	helperReady(t)
	backups := 0
	m := newManager(t, &backups)
	day := time.Date(2026, 12, 14, 14, 0, 0, 0, time.Local)
	m.now = func() time.Time { return day }
	if err := m.SetOptions(ptr(false), ptr(true)); err != nil {
		t.Fatal(err)
	}
	m.Tick(context.Background())
	if i := m.Info(); i.Latest != "1.1.0" {
		t.Fatalf("auto install must look even without auto_check: %+v", i)
	}
	if _, _, ok := selfupdate.Requested(m.c.DataDir); ok {
		t.Fatal("installed in the daytime")
	}
	m.now = func() time.Time { return day.Add(13*time.Hour + 30*time.Minute) } // 03:30
	m.Tick(context.Background())
	if v, _, ok := selfupdate.Requested(m.c.DataDir); !ok || v != "1.1.0" || backups != 1 {
		t.Fatalf("night: %q %v, backups %d", v, ok, backups)
	}
	selfupdate.CancelRequest(m.c.DataDir) // as if the helper had tried and failed
	m.Tick(context.Background())
	if _, _, ok := selfupdate.Requested(m.c.DataDir); ok || backups != 1 {
		t.Error("the same version was asked for again")
	}
}

// A failed check shows a short sentence; the address and the Go error go to the log only.
func TestCheckErrorIsShort(t *testing.T) {
	release(t, "1.1.0")
	srv := httptest.NewServer(http.NotFoundHandler())
	addr := srv.URL
	srv.Close() // nobody answers there now
	selfupdate.Base = addr + "/ein/sehr/langer/pfad/zu/den/releases/von/pk95planboard"
	var backups int
	m := newManager(t, &backups)
	info, _ := m.Check(context.Background())
	if info.Error != "GitHub ist nicht erreichbar." {
		t.Fatalf("error = %q", info.Error)
	}
}
