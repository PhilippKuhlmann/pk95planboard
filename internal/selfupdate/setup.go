package selfupdate

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const unit = "pk95planboard-update"

// UnitDir is where the units go (tests replace it).
var UnitDir = "/etc/systemd/system"

var (
	pathRe    = regexp.MustCompile(`^(/[A-Za-z0-9._-]+)+$`)
	serviceRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9@._-]*\.service$`)
)

// Setup installs the units of the helper for a service. Directories that are not given come from
// the environment of the service.
func (h Helper) Setup() (Helper, error) {
	if !strings.HasSuffix(h.Service, ".service") {
		h.Service += ".service"
	}
	if !serviceRe.MatchString(h.Service) {
		return h, fmt.Errorf("ungültiger Dienstname %q", h.Service)
	}
	run, err := systemctl("show", "--property=ExecStart", "--value", h.Service)
	if err != nil {
		return h, err
	}
	if !strings.Contains(run, "path="+h.Exe+" ") {
		return h, fmt.Errorf("der Dienst %s startet nicht %s – bitte das Programm aufrufen, das der Dienst benutzt, oder --service angeben", h.Service, h.Exe)
	}
	env, err := systemctl("show", "--property=Environment", "--value", h.Service)
	if err != nil {
		return h, err
	}
	for _, kv := range strings.Fields(env) {
		k, v, _ := strings.Cut(strings.Trim(kv, `"`), "=")
		if k == "PK95PLANBOARD_DATA_DIR" && h.DataDir == "" {
			h.DataDir = v
		}
	}
	if h.DataDir == "" {
		h.DataDir = serverData
	}
	for _, p := range []string{h.Exe, h.DataDir} {
		if !pathRe.MatchString(p) || filepath.Clean(p) != p {
			return h, fmt.Errorf("der Pfad %q wird nicht unterstützt", p)
		}
	}
	if _, err := os.Stat(filepath.Join(h.DataDir, "pk95planboard.db")); err != nil {
		return h, fmt.Errorf("in %s liegt keine Datenbank von PK95 PlanBoard (--data angeben)", h.DataDir)
	}
	if err := os.MkdirAll(StateDir, 0o755); err != nil {
		return h, err
	}
	if err := onlyRoot(h.Exe, filepath.Dir(h.Exe), StateDir); err != nil {
		return h, err
	}
	units := map[string]string{
		unit + ".path": `[Unit]
Description=PK95 PlanBoard: update requested

[Path]
PathExists=` + filepath.Join(h.DataDir, requestFile) + `

[Install]
WantedBy=multi-user.target
`,
		// ExecStopPost: whatever happens to the helper, the server must not stay stopped.
		unit + ".service": `[Unit]
Description=PK95 PlanBoard: install an update
After=network-online.target
Wants=network-online.target

[Service]
Type=oneshot
ExecStart=` + h.Exe + ` update-helper run --service ` + h.Service + ` --data ` + h.DataDir + `
ExecStopPost=-systemctl start --no-block ` + h.Service + `
TimeoutStartSec=30min
StateDirectory=` + filepath.Base(StateDir) + `
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
ReadWritePaths=` + filepath.Dir(h.Exe) + ` ` + h.DataDir + `
`}
	for name, text := range units {
		if err := os.WriteFile(filepath.Join(UnitDir, name), []byte(text), 0o644); err != nil {
			return h, err
		}
	}
	for _, args := range [][]string{{"daemon-reload"}, {"enable", "--now", unit + ".path"}} {
		if _, err := systemctl(args...); err != nil {
			return h, err
		}
	}
	return h, writeJSON(filepath.Join(StateDir, helperFile), map[string]string{"service": h.Service})
}

// Remove takes the units away again; the previous version in StateDir goes too.
func Remove() error {
	_, derr := systemctl("disable", "--now", unit+".path")
	for _, name := range []string{unit + ".path", unit + ".service"} {
		if err := os.Remove(filepath.Join(UnitDir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := os.RemoveAll(StateDir); err != nil {
		return err
	}
	if _, err := systemctl("daemon-reload"); err != nil {
		return err
	}
	return derr
}
