// pk95planboard-release signs releases (developer machine only; see "make release").
//
//	pk95planboard-release keygen KEYFILE
//	pk95planboard-release sign -version 0.1.34 -key KEYFILE [-notes FILE] DIR
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"pk95planboard/internal/selfupdate"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	switch {
	case len(args) == 2 && args[0] == "keygen":
		return keygen(args[1])
	case len(args) > 1 && args[0] == "sign":
		fs := flag.NewFlagSet("sign", flag.ExitOnError)
		version, key, notes := fs.String("version", "", ""), fs.String("key", "", ""), fs.String("notes", "", "")
		_ = fs.Parse(args[1:])
		return sign(*version, *key, *notes, fs.Arg(0))
	}
	return errors.New("usage: pk95planboard-release keygen KEYFILE | sign -version V -key KEYFILE [-notes FILE] DIR")
}

// keygen never overwrites a key: without it no installation accepts updates any more.
func keygen(path string) error {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintln(f, base64.StdEncoding.EncodeToString(priv.Seed())); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	fmt.Println(base64.StdEncoding.EncodeToString(pub))
	return nil
}

func sign(version, keyFile, notesFile, dir string) error {
	if !selfupdate.ValidVersion(version) {
		return fmt.Errorf("version %q: want X.Y.Z", version)
	}
	b, err := os.ReadFile(keyFile)
	if err != nil {
		return err
	}
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return errors.New("the key file is not valid")
	}
	m := selfupdate.Manifest{Product: "pk95planboard", Version: version, Released: time.Now().Unix(), Files: map[string]selfupdate.File{}}
	if notesFile != "" {
		n, err := os.ReadFile(notesFile)
		if err != nil {
			return err
		}
		m.Notes = strings.TrimSpace(string(n))
	}
	for _, name := range []string{selfupdate.ServerFile("linux", "amd64"), selfupdate.ServerFile("linux", "arm64")} {
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		h := sha256.New()
		n, err := io.Copy(h, f)
		f.Close()
		if err != nil {
			return err
		}
		m.Files[name] = selfupdate.File{SHA256: hex.EncodeToString(h.Sum(nil)), Size: n}
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	sig := selfupdate.Sign(ed25519.NewKeyFromSeed(seed), raw)
	// The installations check with the key in the code: a release they refuse must not go out.
	if _, err := selfupdate.Open(raw, []byte(sig)); err != nil {
		return fmt.Errorf("this key does not belong to selfupdate.Keys: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, selfupdate.ManifestFile), raw, 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, selfupdate.SigFile), []byte(sig), 0o644)
}
