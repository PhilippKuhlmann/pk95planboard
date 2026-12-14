// Package selfupdate updates PK95 PlanBoard itself: signed releases, and the helper that
// installs them. The server runs without the right to replace its own program. It only looks for
// releases and asks (request.json in the data directory); the helper, started by a systemd path
// unit as root, downloads the release itself, checks the signature and swaps the files. Whoever
// controls the server process can therefore at most install a genuine, newer release.
package selfupdate

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Release source; strings so that a test build can set them (-ldflags -X).
var (
	// Base is the address of the releases (layout of GitHub).
	Base = "https://github.com/PhilippKuhlmann/pk95planboard/releases"
	// Keys are the public keys releases are signed with (base64, separated by commas: an old and
	// a new one while the key changes). Empty: this build knows no source of updates.
	Keys = "ANZkvTfbgGrw3vjY4a7eqcAVkxVM3R3vcKA/eb6/mJc="
	// StateDir belongs to root: what the helper reports, the previous version.
	StateDir = "/var/lib/pk95planboard-update"
)

const (
	product      = "pk95planboard"
	ManifestFile = "release.json"
	SigFile      = "release.json.sig"
	signPrefix   = "pk95planboard release v1\n" // a signature for anything else is none for a release
	maxManifest  = 256 << 10
	maxFile      = 128 << 20
)

// File is one file of a release.
type File struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// Manifest describes a release; its exact bytes are signed.
type Manifest struct {
	Product  string          `json:"product"`
	Version  string          `json:"version"`
	Released int64           `json:"released"`
	Notes    string          `json:"notes"`
	Files    map[string]File `json:"files"`
}

// ServerFile is the server program of a release.
func ServerFile(goos, goarch string) string { return "pk95planboard-" + goos + "-" + goarch }

var (
	versionRe = regexp.MustCompile(`^(0|[1-9]\d{0,5})\.(0|[1-9]\d{0,5})\.(0|[1-9]\d{0,5})$`)
	sumRe     = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// ValidVersion reports whether v is a release version ("0.1.34").
func ValidVersion(v string) bool { return versionRe.MatchString(v) }

// Newer reports whether release a is newer than b; a development build is never older.
func Newer(a, b string) bool {
	ma, mb := versionRe.FindStringSubmatch(a), versionRe.FindStringSubmatch(b)
	if ma == nil || mb == nil {
		return false
	}
	for i := 1; i <= 3; i++ {
		x, _ := strconv.Atoi(ma[i])
		y, _ := strconv.Atoi(mb[i])
		if x != y {
			return x > y
		}
	}
	return false
}

// Enabled reports whether this build can check releases.
func Enabled() bool { return len(publicKeys()) > 0 }

func publicKeys() []ed25519.PublicKey {
	var out []ed25519.PublicKey
	for _, k := range strings.Split(Keys, ",") {
		if b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(k)); err == nil && len(b) == ed25519.PublicKeySize {
			out = append(out, b)
		}
	}
	return out
}

// Sign signs the bytes of a manifest.
func Sign(key ed25519.PrivateKey, raw []byte) string {
	return base64.StdEncoding.EncodeToString(ed25519.Sign(key, append([]byte(signPrefix), raw...))) + "\n"
}

// Open checks the signature first and then the content of a manifest.
func Open(raw, sig []byte) (Manifest, error) {
	var m Manifest
	s, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sig)))
	ok := false
	for _, k := range publicKeys() {
		ok = ok || err == nil && ed25519.Verify(k, append([]byte(signPrefix), raw...), s)
	}
	if !ok {
		return m, errors.New("die Signatur der Version stimmt nicht")
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return m, errors.New("die Beschreibung der Version ist nicht lesbar")
	}
	if m.Product != product || !ValidVersion(m.Version) {
		return m, errors.New("die Beschreibung gehört nicht zu PK95 PlanBoard")
	}
	for name, f := range m.Files {
		if !sumRe.MatchString(f.SHA256) || f.Size <= 0 || f.Size > maxFile {
			return m, fmt.Errorf("die Beschreibung der Datei %q ist ungültig", name)
		}
	}
	return m, nil
}

// Client fetches releases; Version is what it tells the server (nothing else goes out).
type Client struct {
	HTTP    *http.Client
	Version string
}

func (c Client) get(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "pk95planboard/"+c.Version)
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 15 * time.Minute}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("GitHub ist nicht erreichbar: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound {
			return nil, errors.New("keine veröffentlichte Version gefunden")
		}
		return nil, fmt.Errorf("GitHub antwortet mit HTTP %d", resp.StatusCode)
	}
	return resp, nil
}

// Release returns the checked description of a version ("" = the newest).
func (c Client) Release(ctx context.Context, version string) (Manifest, error) {
	if !Enabled() {
		return Manifest{}, errors.New("in dieser Fassung ist keine Update-Quelle hinterlegt")
	}
	base := Base + "/latest/download/"
	if version != "" {
		base = Base + "/download/v" + version + "/"
	}
	var parts [2][]byte
	for i, name := range []string{ManifestFile, SigFile} {
		resp, err := c.get(ctx, base+name)
		if err != nil {
			return Manifest{}, err
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, maxManifest+1))
		resp.Body.Close()
		if err != nil || len(b) > maxManifest {
			return Manifest{}, errors.New("die Beschreibung der Version ist nicht lesbar")
		}
		parts[i] = b
	}
	m, err := Open(parts[0], parts[1])
	if err == nil && version != "" && m.Version != version {
		err = fmt.Errorf("unter %s liegt die Version %s", version, m.Version)
	}
	return m, err
}

// Download stores a file of a release at path; it stays only when size and SHA-256 fit.
func (c Client) Download(ctx context.Context, m Manifest, name, path string) (err error) {
	f, ok := m.Files[name]
	if !ok {
		return fmt.Errorf("die Version %s enthält die Datei %s nicht", m.Version, name)
	}
	resp, err := c.get(ctx, Base+"/download/v"+m.Version+"/"+name)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(path)
		}
	}()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), io.LimitReader(resp.Body, f.Size+1))
	if err != nil {
		return fmt.Errorf("%s laden: %w", name, err)
	}
	if n != f.Size || hex.EncodeToString(h.Sum(nil)) != f.SHA256 {
		return fmt.Errorf("die Prüfsumme von %s stimmt nicht", name)
	}
	return out.Sync()
}
