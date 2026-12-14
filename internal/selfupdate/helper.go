package selfupdate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Helper installs one release (root, started by the path unit).
type Helper struct {
	Version string // of this program = installed version
	Service string // systemd service of the server
	Exe     string // its program
	DataDir string

	// StartTimeout: until then the new version has to listen; StableFor: and then keep running.
	StartTimeout, StableFor time.Duration

	client Client
	status Status
}

func systemctl(args ...string) (string, error) {
	out, err := exec.Command("systemctl", args...).CombinedOutput()
	s := strings.TrimSpace(string(out))
	if err != nil {
		return s, fmt.Errorf("systemctl %s: %w %s", args[0], err, s)
	}
	return s, nil
}

// Run takes the request and installs the version. The result goes to status.json.
func (h *Helper) Run(ctx context.Context) error {
	if h.StartTimeout == 0 {
		h.StartTimeout, h.StableFor = 90*time.Second, 10*time.Second
	}
	data, err := os.OpenRoot(h.DataDir)
	if err != nil {
		return err
	}
	defer data.Close()
	var r request
	err = readJSON(data, requestFile, &r)
	if rerr := data.Remove(requestFile); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
		return rerr // it would start the helper again and again
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("request: %w", err)
	}
	if age := time.Since(time.Unix(r.Requested, 0)); age > requestAge || age < -requestAge || !ValidVersion(r.Version) {
		return fmt.Errorf("request for %q dropped (age %s)", r.Version, age.Round(time.Second))
	}
	h.client = Client{Version: h.Version}
	h.status = Status{State: Running, From: h.Version, Version: r.Version, Started: time.Now().Unix()}
	err = h.install(ctx, data, r.Version)
	h.status.State, h.status.Step, h.status.Finished = Done, "", time.Now().Unix()
	if err != nil {
		h.status.State, h.status.Error = Failed, err.Error()
	}
	if werr := writeJSON(filepath.Join(StateDir, statusFile), h.status); werr != nil {
		log.Printf("status: %v", werr)
	}
	return err
}

func (h *Helper) step(s string) error {
	log.Printf("update %s → %s: %s", h.Version, h.status.Version, s)
	h.status.Step = s
	return writeJSON(filepath.Join(StateDir, statusFile), h.status)
}

// swap is one file to replace: staged (new) → target, previous copy for the way back.
type swap struct{ staged, target, previous string }

func (h *Helper) install(ctx context.Context, data *os.Root, version string) error {
	if !Newer(version, h.Version) {
		return fmt.Errorf("installiert ist %s, die Version %s ist nicht neuer", h.Version, version)
	}
	if err := onlyRoot(h.Exe, filepath.Dir(h.Exe), StateDir); err != nil {
		return err
	}
	if err := h.step("download"); err != nil {
		return err
	}
	m, err := h.client.Release(ctx, version)
	if err != nil {
		return err
	}
	stage, prev := filepath.Join(StateDir, "staging"), filepath.Join(StateDir, "previous")
	for _, d := range []string{stage, prev} {
		if err := os.RemoveAll(d); err != nil {
			return err
		}
		if err := os.Mkdir(d, 0o700); err != nil {
			return err
		}
	}
	defer os.RemoveAll(stage)
	server := ServerFile(runtime.GOOS, runtime.GOARCH)
	files := []swap{{filepath.Join(stage, server), h.Exe, filepath.Join(prev, "pk95planboard")}}
	for _, f := range files {
		if err := h.client.Download(ctx, m, filepath.Base(f.staged), f.staged); err != nil {
			return err
		}
	}
	if err := h.step("verify"); err != nil {
		return err
	}
	tctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	out, err := exec.CommandContext(tctx, filepath.Join(stage, server), "version").Output()
	cancel()
	if f := strings.Fields(string(out)); err != nil || len(f) < 2 || f[0] != product || f[1] != version {
		return fmt.Errorf("das neue Programm startet auf diesem System nicht (Probelauf: %.80q)", out)
	}
	// Everything that can fail for lack of space happens before the server stops.
	fresh := func(f swap) string { return f.target + ".pk95new" }
	defer func() {
		for _, f := range files {
			os.Remove(fresh(f))
		}
	}()
	for _, f := range files {
		if err := copyFile(f.target, f.previous); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("bisherige Version sichern: %w", err)
		}
		os.Remove(fresh(f))
		if err := copyFile(f.staged, fresh(f)); err != nil {
			return fmt.Errorf("neue Version ablegen: %w", err)
		}
	}
	if err := h.step("restart"); err != nil {
		return err
	}
	if _, err := systemctl("stop", h.Service); err != nil {
		_, _ = systemctl("start", h.Service)
		return err
	}
	err = nil
	for _, f := range files {
		if err = os.Rename(fresh(f), f.target); err != nil {
			break
		}
	}
	if err == nil {
		err = h.startAndWait(ctx, data, version)
	}
	if err == nil {
		return nil
	}
	log.Printf("update failed, restoring %s: %v", h.Version, err)
	_, _ = systemctl("stop", h.Service)
	if rerr := restore(files); rerr != nil {
		_, _ = systemctl("start", h.Service)
		return fmt.Errorf("%w; die bisherige Version ließ sich nicht zurückholen: %v", err, rerr)
	}
	_, _ = systemctl("reset-failed", h.Service) // the start limit of the broken version
	if serr := h.startAndWait(context.WithoutCancel(ctx), data, ""); serr != nil {
		return fmt.Errorf("%w; auch die zurückgeholte Version %s startet nicht: %v", err, h.Version, serr)
	}
	h.status.Restored = true
	return err
}

// startAndWait starts the service and waits until this very process listens and stays. Version ""
// = the previous one: versions before the self-update do not report, then running is enough.
func (h *Helper) startAndWait(ctx context.Context, data *os.Root, version string) error {
	if _, err := systemctl("start", h.Service); err != nil {
		return err
	}
	var since time.Time
	last := 0
	for end := time.Now().Add(h.StartTimeout); time.Now().Before(end) && ctx.Err() == nil; time.Sleep(250 * time.Millisecond) {
		out, _ := systemctl("show", "--property=MainPID", "--value", h.Service)
		pid, _ := strconv.Atoi(out)
		var s started
		up := pid > 0 && (version == "" || readJSON(data, startedFile, &s) == nil && s.Version == version && s.PID == pid)
		switch {
		case !up:
			last = 0
		case pid != last:
			last, since = pid, time.Now()
		case time.Since(since) >= h.StableFor:
			return nil
		}
	}
	return errors.New("die neue Version ist nicht richtig gestartet")
}

func restore(files []swap) error {
	for _, f := range files {
		tmp := f.target + ".pk95old"
		os.Remove(tmp)
		err := copyFile(f.previous, tmp)
		if errors.Is(err, os.ErrNotExist) { // was not there before
			os.Remove(f.target)
			continue
		}
		if err == nil {
			err = os.Rename(tmp, f.target)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func copyFile(from, to string) (err error) {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755)
	if err != nil {
		return err
	}
	if _, err = io.Copy(out, in); err == nil {
		err = out.Chmod(0o755) // whatever the umask
	}
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(to)
	}
	return err
}
