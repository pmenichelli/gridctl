// gridctl runs a local Selenium Grid and an SSH reverse tunnel that makes it
// reachable from the dev VM, and shows the state of both full-screen.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// version is set at build time: make build VERSION=v1.2.3
var version = "dev"

type config struct {
	selenium   string
	gridConfig string
	port       int
	remotePort int
	host       string
	retries    int
	checkEvery time.Duration
}

func main() {
	home, _ := os.UserHomeDir()
	var cfg config
	flag.StringVar(&cfg.gridConfig, "config", filepath.Join(home, "selenium", "grid.toml"), "Selenium Grid config file")
	flag.IntVar(&cfg.port, "port", 4445, "local port the Grid listens on")
	flag.IntVar(&cfg.remotePort, "remote-port", 0, "port the tunnel opens in the VM (default: same as -port)")
	flag.StringVar(&cfg.host, "host", "lima-devbox", "SSH host to open the tunnel into")
	flag.IntVar(&cfg.retries, "retries", 3, "times to reopen a dropped tunnel before giving up")
	flag.DurationVar(&cfg.checkEvery, "check-every", 10*time.Second, "how often to check the Grid from inside the VM")
	flag.StringVar(&cfg.selenium, "selenium", "selenium", "Selenium server command")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return
	}
	if cfg.remotePort == 0 {
		cfg.remotePort = cfg.port
	}

	if err := preflight(cfg); err != nil {
		fmt.Fprintln(os.Stderr, "gridctl:", err)
		os.Exit(1)
	}

	var p *tea.Program
	m := newModel(cfg, func(msg tea.Msg) { p.Send(msg) })
	p = tea.NewProgram(m, tea.WithAltScreen(), tea.WithoutSignalHandler())

	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		<-sigs
		p.Quit()
	}()

	_, err := p.Run()
	// Normally the quit sequence already stopped everything; this covers
	// signals and a forced second "q".
	if n := stopAll(); n > 0 {
		fmt.Fprintf(os.Stderr, "gridctl: stopped %d leftover process(es)\n", n)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "gridctl:", err)
		os.Exit(1)
	}
}

// preflight catches the usual reasons the Grid or tunnel would fail to start,
// before the terminal is taken over and the message would be hard to see.
func preflight(cfg config) error {
	for _, bin := range []string{cfg.selenium, "ssh", "lsof"} {
		if _, err := exec.LookPath(bin); err != nil {
			return fmt.Errorf("%s not found in PATH", bin)
		}
	}
	if _, err := os.Stat(cfg.gridConfig); err != nil {
		return fmt.Errorf("Grid config: %w", err)
	}
	if !portFree(cfg.port) {
		owner := portOwner(cfg.port)
		if owner == "" {
			owner = "another process"
		}
		return fmt.Errorf("port %d is already in use by %s; is another Grid running?", cfg.port, owner)
	}
	if pid, ok := findTunnel(cfg.remotePort); ok {
		return fmt.Errorf("an SSH tunnel for port %d is already running (pid %d); stop it first", cfg.remotePort, pid)
	}
	if cfg.retries < 0 {
		return errors.New("-retries can't be negative")
	}
	return nil
}
