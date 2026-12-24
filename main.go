// PK95 PlanBoard is a Kanban board for planning features and products: one Go binary with SQLite,
// a JSON API (docs/api.md) and a web interface in the PK95 design (docs/design.md).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"pk95planboard/internal/api"
	"pk95planboard/internal/config"
	"pk95planboard/internal/demo"
	"pk95planboard/internal/mcpserver"
	"pk95planboard/internal/selfupdate"
	"pk95planboard/internal/store"
	"pk95planboard/internal/update"
	"pk95planboard/internal/web"
)

// version is set at build time (-ldflags "-X main.version=1.2.3").
var version = "0.2.0"

const usage = `PK95 PlanBoard %s

  pk95planboard                       den Server starten (Einstellungen: Umgebungsvariablen, README)
  pk95planboard version               die Version ausgeben
  pk95planboard install [--listen :8095] [--url https://planboard.example.com]
                                      auf einem Linux-Server mit systemd einrichten (als root)
  pk95planboard update-helper install den Update-Helfer einrichten (als root)
  pk95planboard update-helper uninstall
`

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})))
	args := os.Args[1:]
	name := ""
	if len(args) > 0 {
		name = args[0]
	}
	var err error
	switch {
	case name == "":
		err = run()
	case name == "version":
		// the update helper checks the new program with this line: "pk95planboard <version> <os/arch>"
		fmt.Printf("pk95planboard %s %s/%s\n", version, runtime.GOOS, runtime.GOARCH)
	case name == "install":
		err = install(args[1:])
	case name == "update-helper" && len(args) > 1:
		err = updateHelper(args[1], args[2:])
	default:
		fmt.Fprintf(os.Stderr, usage, version)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "Fehler:", err)
		os.Exit(1)
	}
}

func install(args []string) error {
	fs := flag.NewFlagSet("install", flag.ExitOnError)
	s := selfupdate.Server{Version: version}
	fs.StringVar(&s.Listen, "listen", ":8095", "Adresse und Port")
	fs.StringVar(&s.PublicURL, "url", "", "Adresse, unter der Browser PK95 PlanBoard erreichen (schaltet Passkeys ein)")
	_ = fs.Parse(args)
	if os.Geteuid() != 0 {
		return errors.New("bitte als root ausführen")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cred, err := s.Install(ctx)
	if err != nil {
		return err
	}
	fmt.Printf("\nPK95 PlanBoard %s läuft auf %s.\n\n", version, s.Listen)
	if cred.Password != "" {
		fmt.Printf("  Anmeldung:  %s / %s\n  API-Token:  %s  (für API und MCP)\n\nBitte notieren – das Passwort steht nirgends im Klartext.\n", cred.User, cred.Password, cred.Token)
	}
	fmt.Println("Einstellungen: /etc/pk95planboard/pk95planboard.env")
	return nil
}

func updateHelper(action string, args []string) error {
	fs := flag.NewFlagSet("update-helper "+action, flag.ExitOnError)
	service := fs.String("service", "pk95planboard.service", "systemd-Dienst des Servers")
	data := fs.String("data", "", "Datenverzeichnis (sonst aus dem Dienst)")
	_ = fs.Parse(args)
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		return err
	}
	h := selfupdate.Helper{Version: version, Service: *service, Exe: exe, DataDir: *data}
	if action != "run" && os.Geteuid() != 0 {
		return errors.New("bitte als root ausführen")
	}
	switch action {
	case "run": // by the unit
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return h.Run(ctx)
	case "install":
		if h, err = h.Setup(); err != nil {
			return err
		}
		fmt.Printf("Eingerichtet für %s (Daten %s).\nUpdates lassen sich jetzt unter Einstellungen → Aktualisierung installieren.\n", h.Service, h.DataDir)
		return nil
	case "uninstall":
		return selfupdate.Remove()
	}
	return fmt.Errorf("unbekannter Befehl %q", action)
}

func run() error {
	env := config.FromEnv()
	dataDir := env.DataDir
	if env.Demo {
		// demo: fresh sample data on every start, never in the data volume
		tmp, err := os.MkdirTemp("", "pk95planboard-demo-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		dataDir = tmp
		slog.Info("demo mode: sample data in a temporary directory", "user", config.DemoUser)
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return err
	}
	st, err := store.Open(filepath.Join(dataDir, "pk95planboard.db"))
	if err != nil {
		return err
	}
	defer st.Close()
	if env.Demo {
		if err := demo.Seed(context.Background(), st, time.Now()); err != nil {
			return err
		}
	}

	token := env.Token
	if env.CoreMode {
		token = env.CoreToken
	}
	uiOn := env.UIEnabled() && !env.CoreMode
	switch {
	case len(token) < 32 && uiOn:
		slog.Info("no API token: the API answers only the web interface's session")
	case len(token) < 32:
		slog.Warn("no web interface (PK95_UI_PASSWORD) and no API token of at least 32 characters: only /core/health answers")
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	deps := api.Deps{Version: version, Token: token, Store: st, Demo: env.Demo}
	// Einstellungen → Aktualisierung; under Core, Core updates the app
	if !env.CoreMode {
		deps.Update = update.New(update.Config{Version: version, DataDir: dataDir, Demo: env.Demo, Backup: st.CopyTo})
		go deps.Update.Run(ctx)
	}
	var handler http.Handler
	var apiHandler *api.API
	if uiOn {
		sessions := web.NewSessions(nil)
		// sessions with „Angemeldet bleiben“ outlast a restart
		if !env.Demo {
			if err := sessions.Persist(filepath.Join(dataDir, "ui-sessions.json"), web.LoginCheck(env.UIUser, env.UIPassword, env.UIPasswordHash)); err != nil {
				slog.Warn("web: remembered sessions not loaded", "error", err)
			}
		}
		deps.Session = sessions
		apiHandler = api.New(deps)
		ui, err := web.New(web.Config{Version: version, User: env.UIUser, Password: env.UIPassword,
			PasswordHash: env.UIPasswordHash, URL: env.UIURL, DataDir: dataDir, Demo: env.Demo, TrustedProxies: env.TrustedProxies,
			API: apiHandler, Sessions: sessions})
		if err != nil {
			return err
		}
		handler = ui
		slog.Info("web interface on", "user", env.UIUser)
	} else {
		apiHandler = api.New(deps)
		handler = apiHandler
	}

	// MCP for AI assistants: only with the API token, which its tools also call the API with
	if len(token) >= 32 {
		mux := http.NewServeMux()
		mux.Handle("/mcp", mcpserver.New(mcpserver.Config{Version: version, Token: token, API: apiHandler,
			Auth: apiHandler.ValidBearer}))
		mux.Handle("/", handler)
		handler = mux
		slog.Info("MCP endpoint on", "path", "/mcp")
	}

	srv := &http.Server{
		Addr: env.Listen, Handler: handler,
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second,
		WriteTimeout: 60 * time.Second, IdleTimeout: 120 * time.Second,
	}
	ln, err := net.Listen("tcp", env.Listen)
	if err != nil {
		return err
	}
	// the update helper waits for this to know the new version runs
	if !env.Demo {
		if err := selfupdate.ReportStarted(dataDir, version); err != nil {
			slog.Warn("update: start not reported", "error", err)
		}
	}
	errc := make(chan error, 1)
	go func() {
		slog.Info("listening", "addr", env.Listen, "version", version, "core_mode", env.CoreMode, "demo", env.Demo)
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errc <- err
		}
	}()
	select {
	case <-ctx.Done():
	case err := <-errc:
		return err
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
	_ = st.Checkpoint()
	return nil
}
