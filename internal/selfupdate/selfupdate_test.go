//go:build !windows

package selfupdate

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// site is a release page with real signatures; the "programs" are shell scripts.
type site struct {
	t     *testing.T
	key   ed25519.PrivateKey
	files map[string][]byte // "/download/v1.0.1/release.json" …
	last  string
}

func newSite(t *testing.T) *site {
	t.Helper()
	pub, key, _ := ed25519.GenerateKey(nil)
	s := &site{t: t, key: key, files: map[string][]byte{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, ok := s.files[strings.Replace(r.URL.Path, "/latest/download/", "/download/v"+s.last+"/", 1)]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(b)
	}))
	t.Cleanup(srv.Close)
	oldBase, oldKeys, oldState, oldUID, oldUnits := Base, Keys, StateDir, rootUID, UnitDir
	t.Cleanup(func() { Base, Keys, StateDir, rootUID, UnitDir = oldBase, oldKeys, oldState, oldUID, oldUnits })
	Base, Keys, rootUID = srv.URL, base64.StdEncoding.EncodeToString(pub), uint32(os.Getuid())
	return s
}

// program answers "version" and, started as the service, reports like the server does.
func program(version string, broken bool, data string) []byte {
	serve := `printf '{"version":"` + version + `","pid":%s}' $$ > ` + data + `/update/started.json; exec sleep 60`
	if broken {
		serve = "exit 1"
	}
	return []byte("#!/bin/sh\nif [ \"$1\" = version ]; then echo \"pk95planboard " + version + " x/y\"; exit; fi\n" + serve + "\n")
}

func (s *site) publish(version string, server []byte, change func(*Manifest)) {
	m := Manifest{Product: "pk95planboard", Version: version, Released: 1, Notes: "Neu", Files: map[string]File{}}
	put := func(name string, b []byte) {
		h := sha256.Sum256(b)
		m.Files[name] = File{SHA256: hex.EncodeToString(h[:]), Size: int64(len(b))}
		s.files["/download/v"+version+"/"+name] = b
	}
	put(ServerFile(runtime.GOOS, runtime.GOARCH), server)
	if change != nil {
		change(&m)
	}
	raw, _ := json.Marshal(m)
	s.files["/download/v"+version+"/"+ManifestFile] = raw
	s.files["/download/v"+version+"/"+SigFile] = []byte(Sign(s.key, raw))
	s.last = version
}

// newHelper is an installation of 1.0.0 with a systemctl that runs the program.
func newHelper(t *testing.T) *Helper {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := &Helper{Version: "1.0.0", Service: "pk95planboard.service", Exe: dir + "/bin/pk95planboard", DataDir: dir + "/data",
		StartTimeout: 3 * time.Second, StableFor: 300 * time.Millisecond}
	StateDir, UnitDir = dir+"/state", dir+"/units"
	for _, d := range []string{"bin", "data/update", "state", "units", "stub"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(p string, b []byte) {
		if err := os.WriteFile(p, b, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(h.Exe, program("1.0.0", false, h.DataDir))
	write(dir+"/stub/systemctl", []byte(`#!/bin/sh
P=`+dir+`/pid
echo "$*" >> `+dir+`/calls
case "$1" in
stop) [ -f $P ] && kill $(cat $P) 2>/dev/null; rm -f $P ;;
start) `+h.Exe+` >/dev/null 2>&1 & echo $! > $P ;;
show) case "$*" in
  *MainPID*) if [ -f $P ] && kill -0 $(cat $P) 2>/dev/null; then cat $P; else echo 0; fi ;;
  *ExecStart*) echo "{ path=`+h.Exe+` ; argv[]=`+h.Exe+` ; }" ;;
  *Environment*) echo "TZ=Europe/Berlin PK95PLANBOARD_DATA_DIR=`+h.DataDir+`" ;;
  esac ;;
esac
exit 0
`))
	t.Setenv("PATH", dir+"/stub:"+os.Getenv("PATH"))
	t.Cleanup(func() { _, _ = systemctl("stop") })
	if _, err := systemctl("start", h.Service); err != nil {
		t.Fatal(err)
	}
	return h
}

func (h *Helper) installed(t *testing.T) string {
	t.Helper()
	exe, _ := os.ReadFile(h.Exe)
	v := strings.Fields(strings.SplitAfter(string(exe), "pk95planboard ")[1])[0]
	if left, _ := filepath.Glob(filepath.Dir(h.Exe) + "/*.pk95*"); len(left) > 0 {
		t.Errorf("left over: %v", left)
	}
	if pid, _ := systemctl("show", "--property=MainPID"); pid == "0" {
		t.Error("the server does not run")
	}
	return v
}

func TestUpdate(t *testing.T) {
	s, h := newSite(t), newHelper(t)
	s.publish("1.0.1", program("1.0.1", false, h.DataDir), nil)
	m, err := Client{Version: "1.0.0"}.Release(context.Background(), "")
	if err != nil || m.Version != "1.0.1" || m.Notes != "Neu" {
		t.Fatalf("latest: %+v %v", m, err)
	}
	if err := Request(h.DataDir, "1.0.1", time.Now()); err != nil {
		t.Fatal(err)
	}
	if v, _, ok := Requested(h.DataDir); !ok || v != "1.0.1" {
		t.Error("request not readable")
	}
	if err := h.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	st, _ := LastStatus()
	if h.installed(t) != "1.0.1" || st.State != Done || st.From != "1.0.0" || st.Version != "1.0.1" || st.Error != "" {
		t.Errorf("status %+v", st)
	}
	if _, _, ok := Requested(h.DataDir); ok {
		t.Error("the request is still there: the path unit would start the helper again")
	}
	if b, _ := os.ReadFile(StateDir + "/previous/pk95planboard"); !strings.Contains(string(b), "1.0.0") {
		t.Error("the previous version is not kept")
	}
	if err := h.Run(context.Background()); err != nil {
		t.Errorf("without a request: %v", err)
	}
}

// A version that does not start is taken back.
func TestUpdateRestores(t *testing.T) {
	s, h := newSite(t), newHelper(t)
	s.publish("1.0.1", program("1.0.1", true, h.DataDir), nil)
	_ = Request(h.DataDir, "1.0.1", time.Now())
	if err := h.Run(context.Background()); err == nil {
		t.Fatal("no error")
	}
	if st, _ := LastStatus(); h.installed(t) != "1.0.0" || st.State != Failed || !st.Restored || st.Error == "" {
		t.Errorf("status %+v", st)
	}
}

// Nothing of this may touch the installation or stop the server.
func TestUpdateRefuses(t *testing.T) {
	cases := map[string]func(*site, *Helper) string{
		"foreign key": func(s *site, h *Helper) string {
			_, s.key, _ = ed25519.GenerateKey(nil)
			s.publish("1.0.1", program("1.0.1", false, h.DataDir), nil)
			return "1.0.1"
		},
		"changed manifest": func(s *site, h *Helper) string {
			s.publish("1.0.1", program("1.0.1", false, h.DataDir), nil)
			p := "/download/v1.0.1/" + ManifestFile
			s.files[p] = append(s.files[p], ' ')
			return "1.0.1"
		},
		"changed program": func(s *site, h *Helper) string {
			s.publish("1.0.1", program("1.0.1", false, h.DataDir), nil)
			s.files["/download/v1.0.1/"+ServerFile(runtime.GOOS, runtime.GOARCH)] = program("1.0.1", false, h.DataDir+"x")
			return "1.0.1"
		},
		"old release under a new name": func(s *site, h *Helper) string {
			s.publish("0.9.0", program("0.9.0", false, h.DataDir), nil)
			for p, b := range s.files {
				s.files[strings.Replace(p, "v0.9.0", "v1.0.1", 1)] = b
			}
			return "1.0.1"
		},
		"older release": func(s *site, h *Helper) string {
			s.publish("0.9.0", program("0.9.0", false, h.DataDir), nil)
			return "0.9.0"
		},
		"other product": func(s *site, h *Helper) string {
			s.publish("1.0.1", program("1.0.1", false, h.DataDir), func(m *Manifest) { m.Product = "pk95other" })
			return "1.0.1"
		},
		"program missing": func(s *site, h *Helper) string {
			s.publish("1.0.1", program("1.0.1", false, h.DataDir), func(m *Manifest) { delete(m.Files, ServerFile(runtime.GOOS, runtime.GOARCH)) })
			return "1.0.1"
		},
		"program names another version": func(s *site, h *Helper) string {
			s.publish("1.0.1", program("1.0.2", false, h.DataDir), nil)
			return "1.0.1"
		},
		"program writable for others": func(s *site, h *Helper) string {
			s.publish("1.0.1", program("1.0.1", false, h.DataDir), nil)
			_ = os.Chmod(h.Exe, 0o777)
			return "1.0.1"
		},
		"no key": func(s *site, h *Helper) string {
			s.publish("1.0.1", program("1.0.1", false, h.DataDir), nil)
			Keys = ""
			return "1.0.1"
		},
		"not a version": func(s *site, h *Helper) string { return "../../x" },
	}
	for name, prepare := range cases {
		t.Run(name, func(t *testing.T) {
			s, h := newSite(t), newHelper(t)
			v := prepare(s, h)
			_ = Request(h.DataDir, v, time.Now())
			if err := h.Run(context.Background()); err == nil {
				t.Error("accepted")
			}
			calls, _ := os.ReadFile(filepath.Dir(h.DataDir) + "/calls")
			if h.installed(t) != "1.0.0" || strings.Contains(string(calls), "stop") {
				t.Errorf("touched the installation: %s", calls)
			}
			if _, _, ok := Requested(h.DataDir); ok {
				t.Error("the request stays")
			}
		})
	}
}

// The data directory belongs to the server: links and old requests lead nowhere.
func TestRequestUntrusted(t *testing.T) {
	s, h := newSite(t), newHelper(t)
	s.publish("1.0.1", program("1.0.1", false, h.DataDir), nil)
	outside := filepath.Join(filepath.Dir(h.DataDir), "outside.json")
	b, _ := json.Marshal(request{Version: "1.0.1", Requested: time.Now().Unix()})
	_ = os.WriteFile(outside, b, 0o644)
	_ = os.Symlink(outside, filepath.Join(h.DataDir, requestFile))
	if err := h.Run(context.Background()); err == nil || h.installed(t) != "1.0.0" {
		t.Errorf("followed a link: %v", err)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Error("removed a file outside")
	}
	_ = Request(h.DataDir, "1.0.1", time.Now().Add(-time.Hour))
	if err := h.Run(context.Background()); err == nil || h.installed(t) != "1.0.0" {
		t.Errorf("old request: %v", err)
	}
}

func TestSetup(t *testing.T) {
	newSite(t)
	h := newHelper(t)
	in := Helper{Version: h.Version, Service: "pk95planboard", Exe: h.Exe}
	if _, err := in.Setup(); err == nil {
		t.Error("data directory without a database accepted")
	}
	_ = os.WriteFile(h.DataDir+"/pk95planboard.db", nil, 0o600)
	got, err := in.Setup()
	if err != nil || got.DataDir != h.DataDir || !HelperReady() {
		t.Fatalf("%+v %v", got, err)
	}
	svc, _ := os.ReadFile(UnitDir + "/pk95planboard-update.service")
	path, _ := os.ReadFile(UnitDir + "/pk95planboard-update.path")
	if !strings.Contains(string(svc), "ExecStart="+h.Exe+" update-helper run --service pk95planboard.service --data "+h.DataDir+"\n") ||
		!strings.Contains(string(path), "PathExists="+h.DataDir+"/update/request.json\n") {
		t.Errorf("units:\n%s\n%s", svc, path)
	}
	in.Exe = "/usr/bin/other"
	if _, err := in.Setup(); err == nil {
		t.Error("a program the service does not use accepted")
	}
	if err := Remove(); err != nil || HelperReady() {
		t.Errorf("remove: %v", err)
	}
}

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"0.1.34", "0.1.33", true}, {"0.1.10", "0.1.9", true}, {"1.0.0", "0.9.9", true}, {"0.1.33", "0.1.33", false}, {"0.1.32", "0.1.33", false},
		{"0.1.34", "dev", false}, {"", "0.1.1", false}, {"0.1.34-rc1", "0.1.33", false}, {"v0.1.34", "0.1.33", false}} {
		if Newer(c.a, c.b) != c.want {
			t.Errorf("Newer(%q, %q) = %v", c.a, c.b, !c.want)
		}
	}
}
