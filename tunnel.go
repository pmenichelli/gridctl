package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// sshArgs adds what every ssh here needs: fail rather than ask for a
// password, and say why even if the config quiets ssh (Vagrant's sets
// LogLevel FATAL).
func sshArgs(args ...string) []string {
	return append([]string{"-o", "BatchMode=yes", "-o", "LogLevel=ERROR"}, args...)
}

// tunnelArgv opens the reverse tunnel. Its connection is also the master the
// health checks run over (see checkTunnelCmd), so they test this connection
// and don't log in again each time. Unlike a long-lived shared master, which
// can go stale after a sleep, it never outlives the tunnel.
func tunnelArgv(cfg config, sock string) []string {
	return append([]string{"ssh"}, sshArgs(
		"-o", "ControlMaster=yes", "-o", "ControlPath="+sock,
		// Overrides e.g. Lima's ControlPersist=yes, which would put ssh in
		// the background and look like the tunnel exiting.
		"-o", "ControlPersist=no",
		"-o", "ExitOnForwardFailure=yes",
		// Notice a dead connection within ~30s; ssh then exits and we reopen.
		"-o", "ServerAliveInterval=10", "-o", "ServerAliveCountMax=3",
		"-o", "ConnectTimeout=10",
		"-N", "-R", fmt.Sprintf("%d:localhost:%d", cfg.remotePort, cfg.port),
		cfg.host)...)
}

// checkSSH connects to the host once, before the screen is taken over, so a
// missing key or an unreachable host gets a readable error. It also checks
// that curl, which the health checks use, is installed there.
func checkSSH(host string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh", sshArgs(
		// Its own connection: a shared master started here (Lima's config
		// asks for one) would keep running in the background.
		"-o", "ControlMaster=no", "-o", "ControlPath=none",
		"-o", "ConnectTimeout=10", host, "command -v curl >/dev/null")...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	var ee *exec.ExitError
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return fmt.Errorf("ssh %s didn't connect within 30s", host)
	case errors.As(err, &ee) && ee.ExitCode() != 255:
		return fmt.Errorf("curl isn't installed on %s; gridctl needs it there to check the tunnel", host)
	}
	detail := lastLine(stderr.String())
	if detail == "" {
		detail = exitText(err)
	}
	msg := fmt.Sprintf("can't connect to %s: %s", host, detail)
	switch {
	case strings.Contains(detail, "Permission denied"):
		msg += fmt.Sprintf("\ngridctl needs \"ssh %s\" to work without asking for a password or passphrase; is your key loaded? ssh-add -l", host)
	case strings.Contains(detail, "Host key verification failed"):
		msg += fmt.Sprintf("\nconnect once with \"ssh %s\" to accept its host key", host)
	}
	return errors.New(msg)
}

type healthMsg struct {
	gen    int
	ok     bool
	detail string
	took   time.Duration
}

// checkTunnelCmd asks for the Grid's status from the host, the same way the
// app there reaches it, so it tests the whole path. The answer has to carry
// our Grid's node ID: anything else on that port doesn't count.
func checkTunnelCmd(cfg config, gen int, nodeID, sock string) tea.Cmd {
	return func() tea.Msg {
		msg := healthMsg{gen: gen}
		if _, err := os.Stat(sock); err != nil {
			msg.detail = "the tunnel isn't connected"
			return msg
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "ssh", sshArgs(
			"-o", "ControlMaster=no", "-o", "ControlPath="+sock,
			// Fail rather than log in again if the tunnel's connection is gone.
			"-o", "ProxyCommand=false",
			cfg.host, "curl", "-sS", "--max-time", "3", fmt.Sprintf("http://localhost:%d/status", cfg.remotePort))...)
		start := time.Now()
		out, err := cmd.Output()
		msg.took = time.Since(start)
		var ee *exec.ExitError
		switch {
		case ctx.Err() != nil:
			msg.detail = "no answer within 10s"
		case err != nil:
			if errors.As(err, &ee) {
				msg.detail = lastLine(string(ee.Stderr))
			}
			if msg.detail == "" {
				msg.detail = exitText(err)
			}
		case nodeID != "" && !strings.Contains(string(out), nodeID):
			msg.detail = fmt.Sprintf("something other than this Grid answers on port %d on %s", cfg.remotePort, cfg.host)
		default:
			msg.ok = true
		}
		return msg
	}
}

// proxyNoise matches what an "openssl s_client" ProxyCommand, a common way to
// reach ssh behind a TLS proxy, prints on every connection. It stays in the
// raw output but isn't worth an event.
var proxyNoise = regexp.MustCompile(`^(Connecting to |depth=\d|verify (error|return):|DONE$|read:errno=)`)

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

type freePortMsg struct {
	gen    int
	killed []string // pids of the sessions ended
	others []string // what else holds the port, as "name (pid N)"
	noSudo bool
	err    string
}

// freePortScript ends the SSH sessions of the logged-in user that listen on
// a port. Seeing which process holds a port takes root, as sshd keeps its
// sessions out of reach of the user they run as.
const freePortScript = `port=%d
sudo -n true 2>/dev/null || { echo nosudo; exit 0; }
me=$(id -u)
for pid in $(sudo -n ss -Hltnp "sport = :$port" | grep -o 'pid=[0-9]*' | cut -d= -f2 | sort -u); do
  name=$(ps -o comm= -p "$pid"); uid=$(ps -o uid= -p "$pid" | tr -d ' ')
  case "$name" in
    sshd*) if [ "$uid" = "$me" ]; then sudo -n kill "$pid" && echo "killed $pid"; else echo "other $pid sshd-of-uid-$uid"; fi ;;
    *) echo "other $pid $name" ;;
  esac
done`

// freePortCmd frees the tunnel's port on the host from SSH sessions whose
// connection is gone but which the host hasn't closed yet. Through a proxy
// that ignores the client going away, like openssl s_client -quiet, that can
// take minutes, and until then no new tunnel can open the port.
func freePortCmd(cfg config, gen int) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, "ssh", sshArgs(
			"-o", "ControlMaster=no", "-o", "ControlPath=none", "-o", "ConnectTimeout=10",
			cfg.host, fmt.Sprintf(freePortScript, cfg.remotePort))...).Output()
		msg := parseFreePort(string(out))
		msg.gen = gen
		var ee *exec.ExitError
		switch {
		case ctx.Err() != nil:
			msg.err = "no answer within 30s"
		case errors.As(err, &ee):
			msg.err = lastLine(string(ee.Stderr))
		case err != nil:
			msg.err = err.Error()
		}
		return msg
	}
}

func parseFreePort(out string) freePortMsg {
	var msg freePortMsg
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		switch {
		case len(f) == 1 && f[0] == "nosudo":
			msg.noSudo = true
		case len(f) == 2 && f[0] == "killed":
			msg.killed = append(msg.killed, f[1])
		case len(f) >= 3 && f[0] == "other":
			msg.others = append(msg.others, fmt.Sprintf("%s (pid %s)", f[2], f[1]))
		}
	}
	return msg
}

// tunnelHint explains the ssh errors that have a known cause.
func tunnelHint(line string, cfg config) string {
	switch {
	case strings.Contains(line, "Connection refused"), strings.Contains(line, "Operation timed out"):
		if strings.HasPrefix(cfg.host, "lima-") {
			return "is the VM running? limactl list"
		}
		return "is " + cfg.host + " reachable?"
	}
	return ""
}
