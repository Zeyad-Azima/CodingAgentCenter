// cac-agent: the CodingAgentCenter device agent.
//
//	cac-agent enroll --server http://host:8420 --code K7QD-93XM
//	cac-agent run
//	cac-agent install-service | uninstall-service
//	cac-agent status | sessions | check | use-server URL
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/agent"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	switch os.Args[1] {
	case "enroll":
		fs := flag.NewFlagSet("enroll", flag.ExitOnError)
		server := fs.String("server", "", "server URL, e.g. http://192.168.1.10:8420")
		code := fs.String("code", "", "one-time enrollment code from the dashboard")
		name := fs.String("name", "", "device name shown in the dashboard (default: hostname)")
		fs.Parse(os.Args[2:])
		if *server == "" || *code == "" {
			fs.Usage()
			os.Exit(2)
		}
		cfg, err := agent.Enroll(*server, *code, *name)
		if err != nil {
			fail(err)
		}
		fmt.Printf("Enrolled as %s (device %s). Config: %s\nNext: cac-agent install-service\n", cfg.Name, cfg.DeviceID, agent.ConfigPath())
	case "run":
		cfg, err := agent.LoadConfig()
		if err != nil {
			fail(fmt.Errorf("not enrolled (%v); run `cac-agent enroll` first", err))
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if err := agent.New(cfg, log).Run(ctx); err != nil {
			fail(err)
		}
	case "status":
		cfg, err := agent.LoadConfig()
		if err != nil {
			fmt.Println("Not enrolled.")
			return
		}
		fmt.Printf("Server:  %s\nDevice:  %s (%s)\nConfig:  %s\n", cfg.Server, cfg.Name, cfg.DeviceID, agent.ConfigPath())
		sha, _ := agent.SelfSHA()
		fmt.Printf("Agent:   %s (build %.12s), updates %s\n\n", agent.Version, sha, map[bool]string{true: "off", false: "on"}[cfg.NoUpdates])
		for _, ad := range agent.Adapters() {
			t := ad.Detect()
			fmt.Printf("%-12s present=%v version=%s running=%v data=%s\n", t.Name, t.Present, t.Version, t.Running, t.DataDir)
		}
	case "sessions":
		a := agent.New(agent.Config{}, log)
		inv := a.Inventory()
		if len(os.Args) > 2 && os.Args[2] == "--json" {
			json.NewEncoder(os.Stdout).Encode(inv)
			return
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "TOOL\tSESSION\tMSGS\tLAST\tLIVE\tPROJECT")
		for _, s := range inv.Sessions {
			fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%v\t%s\n", s.Tool, s.SessionID, s.MessageCount, time.UnixMilli(s.LastAt).Format("2006-01-02 15:04"), s.Live, s.ProjectPath)
		}
		tw.Flush()
	case "install-service":
		if err := installService(); err != nil {
			fail(err)
		}
	case "uninstall-service":
		if err := uninstallService(); err != nil {
			fail(err)
		}
	case "version":
		fmt.Println(agent.Version)
	case "check":
		// Exit codes: 0 paired, 3 not enrolled, 4 server doesn't know this
		// device, 5 server unreachable. install.sh relies on them.
		fs := flag.NewFlagSet("check", flag.ExitOnError)
		server := fs.String("server", "", "check against this address instead of the enrolled one")
		fs.Parse(os.Args[2:])
		os.Exit(check(*server, false))
	case "use-server":
		if len(os.Args) != 3 {
			fail(fmt.Errorf("usage: cac-agent use-server URL"))
		}
		os.Exit(check(os.Args[2], true))
	case "updates":
		cfg, err := agent.LoadConfig()
		if err != nil {
			fail(fmt.Errorf("not enrolled (%v)", err))
		}
		switch arg := ""; {
		case len(os.Args) > 2:
			arg = os.Args[2]
			if arg != "on" && arg != "off" {
				fail(fmt.Errorf("usage: cac-agent updates [on|off]"))
			}
			cfg.NoUpdates = arg == "off"
			if err := agent.SaveConfig(cfg); err != nil {
				fail(err)
			}
		}
		if cfg.NoUpdates {
			fmt.Println("Updates from the server are off. This agent keeps its current version until you update it by hand.")
		} else {
			fmt.Println("Updates from the server are on. The dashboard can update this agent to the server's build.")
		}
	default:
		usage()
		os.Exit(2)
	}
}

func check(server string, save bool) int {
	cfg, err := agent.LoadConfig()
	if err != nil || cfg.Token == "" {
		fmt.Println("Not paired with a server yet.")
		return 3
	}
	tries := []string{strings.TrimRight(server, "/")}
	if server == "" {
		// The enrolled address, then the server's other addresses.
		tries = append([]string{cfg.Server}, cfg.Servers...)
	}
	var name string
	for _, server = range tries {
		if name, err = agent.Check(cfg, server); err == nil || errors.Is(err, agent.ErrRejected) {
			break
		}
	}
	switch {
	case errors.Is(err, agent.ErrRejected):
		fmt.Printf("%s doesn't know this device (removed from the dashboard, or a different server).\n", server)
		return 4
	case err != nil:
		fmt.Printf("Can't reach %s: %v\n", server, err)
		return 5
	}
	if save && server != cfg.Server {
		cfg.Server = server
		if err := agent.SaveConfig(cfg); err != nil {
			fail(err)
		}
		fmt.Printf("Paired with %s as %s; now using this address. Restart the agent to switch.\n", server, name)
		return 0
	}
	fmt.Printf("Paired with %s as %s.\n", server, name)
	return 0
}

func usage() {
	fmt.Fprintln(os.Stderr, `cac-agent — CodingAgentCenter device agent

Commands:
  enroll --server URL --code CODE [--name NAME]   pair this device with the server
  run                                            run in the foreground
  install-service                                run at login (systemd --user / launchd)
  uninstall-service                              remove the service
  status                                         show enrollment and detected tools
  updates [on|off]                               allow the server to update this agent (default on)
  check [--server URL]                           confirm the server still knows this device
  use-server URL                                 switch to another address of the same server
  sessions [--json]                              list local sessions
  version`)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "error:", err)
	os.Exit(1)
}

const systemdUnit = `[Unit]
Description=CodingAgentCenter agent
After=network-online.target

[Service]
ExecStart=%s run
Restart=always
RestartSec=5

[Install]
WantedBy=default.target
`

const launchdPlist = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>dev.codingagentcenter.agent</string>
  <key>ProgramArguments</key><array><string>%s</string><string>run</string></array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>StandardOutPath</key><string>%s/Library/Logs/cac-agent.log</string>
  <key>StandardErrorPath</key><string>%s/Library/Logs/cac-agent.log</string>
  <key>EnvironmentVariables</key><dict><key>PATH</key><string>/usr/local/bin:/opt/homebrew/bin:/usr/bin:/bin:%s/.local/bin:%s/.opencode/bin</string></dict>
</dict>
</plist>
`

func installService() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe, _ = filepath.EvalSymlinks(exe)
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "linux":
		p := filepath.Join(home, ".config", "systemd", "user", "cac-agent.service")
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(fmt.Sprintf(systemdUnit, exe)), 0o644); err != nil {
			return err
		}
		// restart, not just start: after an update the running agent is the old binary.
		for _, args := range [][]string{{"--user", "daemon-reload"}, {"--user", "enable", "cac-agent.service"}, {"--user", "restart", "cac-agent.service"}} {
			if out, err := exec.Command("systemctl", args...).CombinedOutput(); err != nil {
				return fmt.Errorf("systemctl %v: %v: %s", args, err, out)
			}
		}
		fmt.Println("Installed and started systemd user service cac-agent.service")
		fmt.Println("Tip: `loginctl enable-linger $USER` keeps it running when you are logged out.")
	case "darwin":
		p := filepath.Join(home, "Library", "LaunchAgents", "dev.codingagentcenter.agent.plist")
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(fmt.Sprintf(launchdPlist, exe, home, home, home, home)), 0o644); err != nil {
			return err
		}
		exec.Command("launchctl", "unload", p).Run()
		if out, err := exec.Command("launchctl", "load", "-w", p).CombinedOutput(); err != nil {
			return fmt.Errorf("launchctl load: %v: %s", err, out)
		}
		fmt.Println("Installed and started launchd agent dev.codingagentcenter.agent")
	default:
		return fmt.Errorf("unsupported OS %s", runtime.GOOS)
	}
	return nil
}

func uninstallService() error {
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "linux":
		exec.Command("systemctl", "--user", "disable", "--now", "cac-agent.service").Run()
		os.Remove(filepath.Join(home, ".config", "systemd", "user", "cac-agent.service"))
		exec.Command("systemctl", "--user", "daemon-reload").Run()
	case "darwin":
		p := filepath.Join(home, "Library", "LaunchAgents", "dev.codingagentcenter.agent.plist")
		exec.Command("launchctl", "unload", "-w", p).Run()
		os.Remove(p)
	}
	fmt.Println("Service removed.")
	return nil
}
