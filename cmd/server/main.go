// cac-server: the CodingAgentCenter control plane and dashboard.
//
// Usage:
//
//	cac-server              run the server
//	cac-server reset-2fa    turn off two-factor sign-in and sign out all browsers
//	                        (when the authenticator app is lost; uses CAC_DATA)
//
// Environment:
//
//	CAC_ADDR        listen address (default :8420)
//	CAC_DATA        data directory (default ./data)
//	CAC_USERNAME    dashboard username (default "admin")
//	CAC_PASSWORD    dashboard password; empty disables login (trusted LAN only)
//	CAC_PUBLIC_URL  URL agents use to reach the server (default: request host)
//	CAC_PUBLIC_URLS other addresses it answers on, comma-separated; offered
//	                as choices in install commands
//	CAC_DOWNLOADS   directory with prebuilt cac-agent-<os>-<arch> binaries
package main

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/server"
	"github.com/Zeyad-Azima/CodingAgentCenter/web"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "reset-2fa":
			st, err := server.OpenStore(filepath.Join(env("CAC_DATA", "./data"), "cac.db"))
			if err == nil {
				err = st.ResetTOTP()
			}
			if err != nil {
				log.Error("reset-2fa", "err", err)
				os.Exit(1)
			}
			fmt.Println("Two-factor sign-in is off and every browser was signed out. Sign in with your username and password, then set it up again in Settings.")
			return
		case "-h", "--help", "help":
			fmt.Println("usage: cac-server [reset-2fa]")
			return
		default:
			fmt.Fprintf(os.Stderr, "unknown command %q (try: cac-server help)\n", os.Args[1])
			os.Exit(2)
		}
	}
	webFS, err := fs.Sub(web.Dist, "dist")
	if err != nil {
		log.Error("web assets", "err", err)
		os.Exit(1)
	}
	cfg := server.Config{
		Addr:         env("CAC_ADDR", ":8420"),
		DataDir:      env("CAC_DATA", "./data"),
		Username:     os.Getenv("CAC_USERNAME"),
		Password:     os.Getenv("CAC_PASSWORD"),
		PublicURL:    os.Getenv("CAC_PUBLIC_URL"),
		PublicURLs:   server.ParseURLList(os.Getenv("CAC_PUBLIC_URLS")),
		DownloadsDir: env("CAC_DOWNLOADS", "./downloads"),
		OffsiteRoot:  env("CAC_OFFSITE_ROOT", "/offsite"),
		Web:          webFS,
	}
	if cfg.Password == "" {
		log.Warn("CAC_PASSWORD is empty: the dashboard has no login. Only run like this on a trusted network.")
	}
	s, err := server.New(cfg, log)
	if err != nil {
		log.Error("startup", "err", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := s.Run(ctx); err != nil {
		log.Error("server", "err", err)
		os.Exit(1)
	}
}
