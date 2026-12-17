// Command PikPak is the Wails v3 desktop client. It starts the local server on
// 127.0.0.1, serves the embedded React UI from it, and opens a native window
// pointed at that local URL. The long-lived device token never leaves the Go
// process: the local proxy injects it on every /api request.
package main

import (
	"flag"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"

	"github.com/wailsapp/wails/v3/pkg/application"

	"fnos-pikpak/cscontract"
	"fnos-pikpak/desktop/internal/credentials"
	"fnos-pikpak/desktop/internal/localserver"
	"fnos-pikpak/desktop/internal/version"
	"fnos-pikpak/desktop/internal/webui"
)

func main() {
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(version.Version)
		return
	}

	configDir, err := os.UserConfigDir()
	if err != nil {
		configDir = "."
	}
	configPath := filepath.Join(configDir, "PikPak", "config.json")
	store := credentials.NewStore(
		credentials.NewKeyringStore(cscontract.ServiceName),
		configPath,
		cscontract.ServiceName,
	)

	assets, err := fs.Sub(webui.FS, "dist")
	if err != nil {
		log.Fatalf("embedded ui: %v", err)
	}
	srv, err := localserver.Start(localserver.Options{
		Store:   store,
		Assets:  assets,
		Version: version.Version,
	})
	if err != nil {
		log.Fatalf("start local server: %v", err)
	}

	// Wails v3.1.0 accepts a full http:// URL for a window (verified with
	// `go doc` against v3.1.0), which keeps window.location.pathname at
	// /p/<random>/ so the frontend derives its base path with no injection.
	app := application.New(application.Options{
		Name:        "PikPak",
		Description: "PikPak desktop client",
		Assets:      application.AssetOptions{Handler: srv.Handler()},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: true,
		},
		OnShutdown: func() { _ = srv.Close() },
	})
	app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:      "main",
		Title:     "PikPak",
		Width:     1280,
		Height:    820,
		MinWidth:  960,
		MinHeight: 600,
		URL:       srv.URL(),
	})
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}