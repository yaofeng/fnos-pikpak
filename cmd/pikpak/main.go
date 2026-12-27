package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"fnos-pikpak/internal/applog"
	"fnos-pikpak/internal/fnos"
	"fnos-pikpak/internal/httpapi"
	"fnos-pikpak/internal/pikpak"
	"fnos-pikpak/internal/playtoken"
	"fnos-pikpak/internal/probe"
	"fnos-pikpak/internal/store"
	"fnos-pikpak/internal/transfer"
	"fnos-pikpak/internal/version"
)

func defaultSocket() string {
	if dest := os.Getenv("TRIM_APPDEST"); dest != "" {
		return filepath.Join(dest, "app.sock")
	}
	return "./app.sock"
}

func dataDir() string {
	if v := os.Getenv("TRIM_PKGVAR"); v != "" {
		return v
	}
	return "./.data"
}

// resolveCSListen decides where the desktop (CS) listener binds. Priority:
// explicit --cs-listen, then PIKPAK_CS_LISTEN, then the default ":8788" in
// fnOS socket mode. Development mode (--listen) disables the CS listener
// unless an address is set explicitly. "off" or empty disables it.
func resolveCSListen(csFlag, envVal, devListen string) string {
	if flagVal := strings.TrimSpace(csFlag); flagVal != "" {
		if strings.EqualFold(flagVal, "off") {
			return ""
		}
		return flagVal
	}
	if env := strings.TrimSpace(envVal); env != "" {
		if strings.EqualFold(env, "off") {
			return ""
		}
		return env
	}
	if devListen != "" {
		return ""
	}
	return ":8788"
}

func main() {
	socket := flag.String("socket", defaultSocket(), "unix socket path to listen on")
	listen := flag.String("listen", "", "development only: listen on a TCP address instead of the unix socket")
	csListen := flag.String("cs-listen", "", "desktop (CS) HTTP listen address; default :8788 in fnOS socket mode; 'off' disables")
	devUID := flag.Int("dev-uid", 0, "development only: identity to use when the gateway header is absent")
	debug := flag.Bool("debug", false, "expose the probe/report endpoints and the Debug page")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println(version.Version)
		return
	}
	// One JSON line per request; the launcher appends stderr to app.log.
	baseLogger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	slog.SetDefault(baseLogger)

	dir := dataDir()
	st, err := store.Open(filepath.Join(dir, "pikpak.db"), filepath.Join(dir, "secret.key"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "open store in %s: %v\n", dir, err)
		os.Exit(1)
	}
	defer st.Close()

	// Fan every structured event out to stderr (app.log) and to the redacted,
	// 7-day app_logs table so the Settings → Logs page can show them.
	// The app logger is closed before the store (defer LIFO) so buffered rows
	// still flush on shutdown.
	logHandler := applog.NewHandler(st, baseLogger.Handler())
	defer logHandler.Close()
	logger := slog.New(logHandler)
	slog.SetDefault(logger)

	// The fnOS Open API gateway only exists on the NAS. In TCP development mode
	// there is nothing to talk to, so the fnOS probes skip and the
	// file-authorization card reports the service as unavailable.
	var fnosClient *fnos.Client
	if *listen == "" {
		fnosClient = &fnos.Client{
			SocketPath: "/var/run/trim_open_gateway_apiscope.socket",
			AppName:    os.Getenv("TRIM_APPNAME"),
		}
	}
	probes := probe.NewRegistry()
	fnos.RegisterProbes(probes, fnosClient)

	sessions := pikpak.NewSessionStore(st, pikpak.NewClient(pikpak.ClientOptions{}))
	httpapi.RegisterPikPakProbes(probes, sessions)

	// A job left running at shutdown has no worker; its .part file makes the
	// download resumable, so it goes back to the queue.
	startupCtx := context.Background()
	_ = st.ResetRunningDownloadJobs(startupCtx)
	_ = st.ResetRunningUploadJobs(startupCtx)

	// One guard decides where both the API and the workers may write. In
	// development there is no fnOS gateway to answer the ACL question.
	var dirGuard httpapi.DirGuard
	if *devUID != 0 && fnosClient == nil {
		dirGuard = httpapi.DevDirGuard()
	} else {
		dirGuard = httpapi.FnosDirGuard(fnosClient, httpapi.CachedGrants(st))
	}

	queue := &transfer.Queue{
		Store: st,
		CheckDir: func(ctx context.Context, uid int, dir string) error {
			return dirGuard(ctx, uid, dir, true)
		},
		Clients: func(ctx context.Context, uid int, accountID string) (*pikpak.Client, error) {
			return sessions.ClientForAccount(ctx, uid, accountID)
		},
	}
	// Both caps come from the same number: the setting counts the transfers a
	// person expects to see running, and the global cap already keeps several
	// users from oversubscribing the NAS.
	value, _ := st.GetSetting(startupCtx, "download_concurrency")
	queue.MaxGlobal, queue.PerUser = transfer.Concurrency(value, 2)
	queueCtx, queueCancel := context.WithCancel(context.Background())
	queue.Start(queueCtx)
	defer func() {
		queueCancel()
		done := make(chan struct{})
		go func() { queue.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
		}
	}()

	scheduler := httpapi.NewShareCacheCrawler()
	defer scheduler.Stop()
	deps := httpapi.Deps{
		Version: version.Version,
		// Stream tokens get their own key derived from the master key, so a
		// leaked URL cannot be turned back into the credential key.
		PlaySecret: playtoken.DeriveSecret(st.SecretKey()),
		DevUID:     *devUID,
		Debug:      *debug,
		Probes:     probes,
		Fnos:       fnosClient,
		Store:      st,
		Sessions:   sessions,
		Queue:      queue,
		ShareCache: scheduler,
		Logger:     logger,
	}
	deps.DirGuard = dirGuard
	deps = httpapi.PrepareDeps(deps)
	handler := httpapi.NewMux(deps)

	// The CS listener is fail-soft: a port conflict only logs an error and
	// must never take the gateway Web UI down.
	var csServer *http.Server
	if csAddr := resolveCSListen(*csListen, os.Getenv("PIKPAK_CS_LISTEN"), *listen); csAddr != "" {
		desktopHandler := httpapi.NewDesktopMux(deps)
		ln, err := net.Listen("tcp", csAddr)
		if err != nil {
			slog.Error("cs listen failed", "addr", csAddr, "err", err)
		} else {
			csServer = &http.Server{
				Handler:           desktopHandler,
				ReadHeaderTimeout: 10 * time.Second,
				IdleTimeout:       120 * time.Second,
			}
			go func() { _ = csServer.Serve(ln) }()
			fmt.Printf("cs listening on %s\n", ln.Addr())
		}
	}
	shutdownCS := func() {
		if csServer == nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = csServer.Shutdown(ctx)
		_ = csServer.Close()
	}

	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)

	if *listen != "" {
		ln, err := net.Listen("tcp", *listen)
		if err != nil {
			fmt.Fprintf(os.Stderr, "listen %s: %v\n", *listen, err)
			os.Exit(1)
		}
		srv := &http.Server{Handler: handler}
		go func() { _ = srv.Serve(ln) }()
		fmt.Printf("listening on %s\n", ln.Addr())
		<-signals
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		shutdownCS()
		return
	}

	stop, err := httpapi.Start(*socket, handler)
	if err != nil {
		fmt.Fprintf(os.Stderr, "listen %s: %v\n", *socket, err)
		os.Exit(1)
	}
	fmt.Printf("listening on %s\n", *socket)
	<-signals
	_ = stop()
	shutdownCS()
}
