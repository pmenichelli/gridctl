// gridctl runs a local Selenium Grid and an SSH reverse tunnel that makes it
// reachable on another host, and shows the state of both full-screen.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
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
	sockDir    string // for the tunnel's ssh control sockets
}

func main() {
	os.Exit(run())
}

// defineFlags registers gridctl's flags, which completion also lists.
func defineFlags(cfg *config) (showVersion *bool) {
	home, _ := os.UserHomeDir()
	flag.StringVar(&cfg.gridConfig, "config", filepath.Join(home, "selenium", "grid.toml"), "Selenium Grid config file")
	flag.IntVar(&cfg.port, "port", 4445, "local port the Grid listens on")
	flag.IntVar(&cfg.remotePort, "remote-port", 0, "port on the host the tunnel opens (default: same as -port)")
	flag.IntVar(&cfg.retries, "retries", 3, "times to reopen a dropped tunnel before giving up")
	flag.DurationVar(&cfg.checkEvery, "check-every", 10*time.Second, "how often to check the Grid from the host")
	flag.StringVar(&cfg.selenium, "selenium", "selenium", "Selenium server command")
	return flag.Bool("version", false, "print the version and exit")
}

func run() int {
	var cfg config
	showVersion := defineFlags(&cfg)
	flag.Usage = func() {
		fmt.Fprint(flag.CommandLine.Output(), "Usage: gridctl [flags] <host>\n"+
			"       gridctl completion install   (tab completion for your shell)\n\n"+
			"Runs a Selenium Grid on this machine and an SSH tunnel that makes it\n"+
			"reachable at localhost:<port> on <host>, a Host from ~/.ssh/config.\n\nFlags:\n")
		flag.PrintDefaults()
	}
	// From the shell's completion script, with what's typed so far, which can
	// be half a flag, so before the flags are parsed.
	if len(os.Args) > 1 && os.Args[1] == "__complete" {
		complete(os.Stdout, os.Args[2:])
		return 0
	}
	flag.Parse()
	// Flags can come after the host too: gridctl devbox -port 4446
	var args []string
	for rest := flag.Args(); len(rest) > 0; rest = flag.Args() {
		args = append(args, rest[0])
		_ = flag.CommandLine.Parse(rest[1:]) // exits on a bad flag
	}

	if *showVersion {
		fmt.Println(version)
		return 0
	}
	if len(args) > 0 && args[0] == "completion" {
		return completionCmd(args[1:])
	}
	switch len(args) {
	case 1:
		cfg.host = args[0]
	case 0:
		fmt.Fprintln(os.Stderr, "gridctl: name the SSH host to open the tunnel into, for example: gridctl devbox")
		flag.Usage()
		return 2
	default:
		fmt.Fprintf(os.Stderr, "gridctl: expected one host, got %d: %s\n", len(args), strings.Join(args, " "))
		flag.Usage()
		return 2
	}
	if cfg.remotePort == 0 {
		cfg.remotePort = cfg.port
	}

	if err := preflight(cfg); err != nil {
		fmt.Fprintln(os.Stderr, "gridctl:", err)
		return 1
	}
	dir, err := os.MkdirTemp("", "gridctl-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "gridctl:", err)
		return 1
	}
	defer os.RemoveAll(dir)
	cfg.sockDir = dir

	var p *tea.Program
	m := newModel(cfg, func(msg tea.Msg) { p.Send(msg) })
	p = tea.NewProgram(m, tea.WithAltScreen(), tea.WithoutSignalHandler())

	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		<-sigs
		p.Quit()
	}()

	_, err = p.Run()
	// Normally the quit sequence already stopped everything; this covers
	// signals and a forced second "q".
	if n := stopAll(); n > 0 {
		fmt.Fprintf(os.Stderr, "gridctl: stopped %d leftover process(es)\n", n)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "gridctl:", err)
		return 1
	}
	return 0
}

// preflight catches the usual reasons the Grid or tunnel would fail to start,
// before the terminal is taken over and the message would be hard to see.
func preflight(cfg config) error {
	for _, bin := range []string{cfg.selenium, "ssh", "lsof"} {
		if _, err := exec.LookPath(bin); err != nil {
			return fmt.Errorf("%s not found in PATH", bin)
		}
	}
	if err := checkSSHHost(sshPath("config"), cfg.host); err != nil {
		return err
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
	// Last, as it's the slow one: through a bastion it can take seconds.
	fmt.Fprintf(os.Stderr, "gridctl: connecting to %s…\n", cfg.host)
	return checkSSH(cfg.host)
}
