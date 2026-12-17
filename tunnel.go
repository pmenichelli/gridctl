package main

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// sshOpts gives each ssh its own connection instead of Lima's shared master,
// which could otherwise be stale after a sleep, or keep our pipes open.
var sshOpts = []string{"-o", "ControlMaster=no", "-o", "ControlPath=none", "-o", "BatchMode=yes"}

func tunnelArgv(cfg config) []string {
	argv := append([]string{"ssh"}, sshOpts...)
	return append(argv,
		"-o", "ExitOnForwardFailure=yes",
		// Notice a dead connection within ~30s; ssh then exits and we reopen.
		"-o", "ServerAliveInterval=10", "-o", "ServerAliveCountMax=3",
		"-o", "ConnectTimeout=10",
		"-N", "-R", fmt.Sprintf("%d:localhost:%d", cfg.remotePort, cfg.port),
		cfg.host)
}

type healthMsg struct {
	gen    int
	ok     bool
	detail string
	took   time.Duration
}

// checkTunnelCmd asks for the Grid's status from inside the VM, the same way
// the app there reaches it, so it tests the whole path. The answer has to
// carry our Grid's node ID: anything else on that port doesn't count.
func checkTunnelCmd(cfg config, gen int, nodeID string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		argv := append(append([]string{}, sshOpts...), "-o", "ConnectTimeout=5", cfg.host,
			"curl", "-sS", "--max-time", "3", fmt.Sprintf("http://localhost:%d/status", cfg.remotePort))
		start := time.Now()
		out, err := exec.CommandContext(ctx, "ssh", argv...).Output()
		msg := healthMsg{gen: gen, took: time.Since(start)}
		switch {
		case err != nil:
			if ee, ok := err.(*exec.ExitError); ok {
				msg.detail = lastLine(string(ee.Stderr))
			}
			if msg.detail == "" {
				msg.detail = exitText(err)
			}
		case nodeID != "" && !strings.Contains(string(out), nodeID):
			msg.detail = fmt.Sprintf("something other than this Grid answers on port %d in the VM", cfg.remotePort)
		default:
			msg.ok = true
		}
		return msg
	}
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// tunnelHint explains the ssh errors that have a known cause.
func tunnelHint(line string, cfg config) string {
	switch {
	case strings.Contains(line, "remote port forwarding failed"):
		return fmt.Sprintf("port %d is taken in the VM (another tunnel?)", cfg.remotePort)
	case strings.Contains(line, "Connection refused"), strings.Contains(line, "Operation timed out"):
		return "is the VM running? limactl list"
	}
	return ""
}
