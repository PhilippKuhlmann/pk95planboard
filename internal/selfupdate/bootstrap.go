package selfupdate

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// Server is a new installation on a Linux machine with systemd ("pk95planboard install").
type Server struct {
	Version   string
	Listen    string // ":8095"
	PublicURL string // PK95_UI_URL: the address browsers use; turns passkeys on
}

// Credentials are made by Install for a new installation and shown once; empty when an earlier
// installation left its settings.
type Credentials struct {
	User, Password, Token string
}

const (
	serverUnit = "/etc/systemd/system/pk95planboard.service"
	serverEnv  = "/etc/pk95planboard/pk95planboard.env"
	serverExe  = "/usr/local/bin/pk95planboard"
	serverData = "/var/lib/pk95planboard"
)

var publicRe = regexp.MustCompile(`^https?://[A-Za-z0-9.:\[\]-]+$`)

// Install puts the signed program of this version in place and creates the service and the
// update helper.
func (s Server) Install(ctx context.Context) (Credentials, error) {
	var cred Credentials
	if runtime.GOOS != "linux" {
		return cred, errors.New("nur unter Linux möglich")
	}
	if _, err := exec.LookPath("systemctl"); err != nil {
		return cred, errors.New("systemd fehlt auf diesem System")
	}
	_, port, err := net.SplitHostPort(s.Listen)
	n, perr := strconv.Atoi(port)
	if err != nil || perr != nil || n < 1 || n > 65535 || strings.ContainsAny(s.Listen, " \t\n\"'\\%$") {
		return cred, fmt.Errorf("--listen %q: erwartet wird z. B. :8095", s.Listen)
	}
	if s.PublicURL != "" && !publicRe.MatchString(s.PublicURL) {
		return cred, fmt.Errorf("--url %q: erwartet wird z. B. https://planboard.example.com", s.PublicURL)
	}
	for _, p := range []string{serverUnit, filepath.Join(serverData, "pk95planboard.db")} {
		if _, err := os.Stat(p); err == nil {
			return cred, fmt.Errorf("PK95 PlanBoard ist hier schon installiert (%s)", p)
		}
	}
	// Checked before anything is changed: the helper refuses such directories.
	for _, dir := range []string{"/usr/local", "/usr/local/bin"} {
		if err := onlyRoot(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
			return cred, fmt.Errorf("%w (chown root:root %s && chmod 755 %s)", err, dir, dir)
		}
	}
	ln, err := net.Listen("tcp", s.Listen)
	if err != nil {
		return cred, fmt.Errorf("der Port ist nicht frei: %w", err)
	}
	ln.Close()

	fmt.Println("Programm laden und prüfen …")
	c := Client{Version: s.Version}
	m, err := c.Release(ctx, s.Version)
	if err != nil {
		return cred, err
	}
	stage, err := os.MkdirTemp("", "pk95planboard-")
	if err != nil {
		return cred, err
	}
	defer os.RemoveAll(stage)
	server := ServerFile(runtime.GOOS, runtime.GOARCH)
	if err := c.Download(ctx, m, server, filepath.Join(stage, server)); err != nil {
		return cred, err
	}

	fmt.Println("Dienst einrichten …")
	for _, dir := range []string{filepath.Dir(serverEnv), filepath.Dir(serverExe)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return cred, err
		}
	}
	tmp := serverExe + ".pk95new"
	os.Remove(tmp)
	if err := copyFile(filepath.Join(stage, server), tmp); err != nil {
		return cred, err
	}
	if err := os.Rename(tmp, serverExe); err != nil {
		return cred, err
	}
	if _, err := user.Lookup("pk95planboard"); err != nil {
		if out, err := exec.Command("useradd", "--system", "--user-group", "--no-create-home", "--home-dir", serverData, "--shell", "/usr/sbin/nologin", "pk95planboard").CombinedOutput(); err != nil {
			return cred, fmt.Errorf("Benutzer pk95planboard anlegen: %w %s", err, out)
		}
	}
	if _, err := os.Stat(serverEnv); errors.Is(err, os.ErrNotExist) { // keeps the settings of an earlier installation
		if cred, err = newCredentials(); err != nil {
			return cred, err
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(cred.Password), bcrypt.DefaultCost)
		if err != nil {
			return cred, err
		}
		env := "# Einstellungen von PK95 PlanBoard (alle Variablen: README). Danach: systemctl restart pk95planboard\n" +
			"PK95PLANBOARD_LISTEN=" + s.Listen + "\n" +
			"PK95_UI_USER=" + cred.User + "\n" +
			"PK95_UI_PASSWORD_HASH=" + string(hash) + "\n" +
			"# Token für API und MCP (Authorization: Bearer …)\n" +
			"PK95PLANBOARD_TOKEN=" + cred.Token + "\n"
		if s.PublicURL != "" {
			env += "PK95_UI_URL=" + s.PublicURL + "\n"
		}
		if err := os.WriteFile(serverEnv, []byte(env), 0o600); err != nil {
			return cred, err
		}
	}
	if err := os.WriteFile(serverUnit, []byte(serviceUnit), 0o644); err != nil {
		return cred, err
	}
	for _, args := range [][]string{{"daemon-reload"}, {"enable", "--now", "pk95planboard.service"}} {
		if _, err := systemctl(args...); err != nil {
			return cred, err
		}
	}
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(250 * time.Millisecond) {
		var st started
		if readDir(serverData, startedFile, &st) == nil && st.Version == s.Version {
			break
		}
		if time.Now().After(end) {
			return cred, errors.New("der Dienst startet nicht (journalctl -u pk95planboard)")
		}
	}
	_, err = Helper{Version: s.Version, Service: "pk95planboard.service", Exe: serverExe}.Setup()
	return cred, err
}

// newCredentials makes the first login and the API token.
func newCredentials() (Credentials, error) {
	pw, tok := make([]byte, 15), make([]byte, 32)
	if _, err := rand.Read(pw); err != nil {
		return Credentials{}, err
	}
	if _, err := rand.Read(tok); err != nil {
		return Credentials{}, err
	}
	return Credentials{User: "admin", Password: base64.RawURLEncoding.EncodeToString(pw), Token: hex.EncodeToString(tok)}, nil
}

// The service may write only its data directory; ports below 1024 need the capability.
const serviceUnit = `[Unit]
Description=PK95 PlanBoard
Documentation=https://github.com/PhilippKuhlmann/pk95planboard
After=network-online.target
Wants=network-online.target

[Service]
User=pk95planboard
Group=pk95planboard
Environment=PK95PLANBOARD_DATA_DIR=` + serverData + `
EnvironmentFile=` + serverEnv + `
ExecStart=` + serverExe + `
Restart=always
RestartSec=5
StateDirectory=pk95planboard
StateDirectoryMode=0700
AmbientCapabilities=CAP_NET_BIND_SERVICE
CapabilityBoundingSet=CAP_NET_BIND_SERVICE
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes

[Install]
WantedBy=multi-user.target
`
