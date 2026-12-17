package main

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// proc is a child process whose output is sent to the UI line by line.
// gen tells messages from a process apart from those of the one replacing it.
type proc struct {
	name    string
	gen     int
	cmd     *exec.Cmd
	started time.Time
	done    chan struct{}
}

type lineMsg struct {
	name string
	gen  int
	text string
}

type exitMsg struct {
	name string
	gen  int
	err  error
}

var (
	liveMu sync.Mutex
	live   = map[*proc]struct{}{}
)

func startProc(name string, gen int, send func(tea.Msg), argv ...string) (*proc, error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdout, cmd.Stderr = w, w
	// Own process group: stopping the Grid also stops the drivers and
	// browsers it started, and the terminal's Ctrl-C doesn't reach them.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		r.Close()
		w.Close()
		return nil, err
	}
	w.Close()

	p := &proc{name: name, gen: gen, cmd: cmd, started: time.Now(), done: make(chan struct{})}
	liveMu.Lock()
	live[p] = struct{}{}
	liveMu.Unlock()

	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		defer r.Close()
		br := bufio.NewReaderSize(r, 64*1024)
		for {
			line, err := br.ReadString('\n')
			if line != "" {
				send(lineMsg{name, gen, strings.TrimRight(line, "\r\n")})
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		err := cmd.Wait()
		// Let the last lines (usually why it exited) arrive first, without
		// waiting on grandchildren that might still hold the pipe open.
		select {
		case <-readDone:
		case <-time.After(500 * time.Millisecond):
		}
		close(p.done)
		liveMu.Lock()
		delete(live, p)
		liveMu.Unlock()
		send(exitMsg{name, gen, err})
	}()
	return p, nil
}

func (p *proc) running() bool {
	if p == nil {
		return false
	}
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

func (p *proc) pid() int { return p.cmd.Process.Pid }

// stop asks the process group to exit and kills it if it takes too long.
// It returns once the process is gone; safe to call on nil or a dead proc.
func (p *proc) stop() {
	if !p.running() {
		return
	}
	pgid := p.pid()
	_ = syscall.Kill(-pgid, syscall.SIGTERM)
	select {
	case <-p.done:
	case <-time.After(10 * time.Second):
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
		<-p.done
	}
}

// stopAll stops every process still running and returns how many there were.
func stopAll() int {
	liveMu.Lock()
	ps := make([]*proc, 0, len(live))
	for p := range live {
		ps = append(ps, p)
	}
	liveMu.Unlock()
	// Tunnel first: if it outlives the Grid, Lima forwards the port back to
	// the Mac and the next Grid can't bind it.
	sort.Slice(ps, func(i, j int) bool { return ps[i].name == "tunnel" && ps[j].name != "tunnel" })
	for _, p := range ps {
		p.stop()
	}
	return len(ps)
}

func exitText(err error) string {
	if err == nil {
		return "exit 0"
	}
	if ee, ok := err.(*exec.ExitError); ok {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return "killed by " + ws.Signal().String()
		}
		return fmt.Sprintf("exit %d", ee.ExitCode())
	}
	return err.Error()
}

// portFree reports whether nothing listens on localhost:port.
func portFree(port int) bool {
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	if c, err := net.DialTimeout("tcp", addr, 300*time.Millisecond); err == nil {
		c.Close()
		return false
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return false
	}
	l.Close()
	return true
}

func waitPortFree(port int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for !portFree(port) {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(250 * time.Millisecond)
	}
	return true
}

// portOwner names the process listening on port, such as "java (pid 96849)".
func portOwner(port int) string {
	out, err := exec.Command("lsof", "-nP", fmt.Sprintf("-iTCP:%d", port), "-sTCP:LISTEN", "-Fpc").Output()
	if err != nil {
		return ""
	}
	var pid, name string
	for _, l := range strings.Split(string(out), "\n") {
		switch {
		case strings.HasPrefix(l, "p") && pid == "":
			pid = l[1:]
		case strings.HasPrefix(l, "c") && name == "":
			name = l[1:]
		}
	}
	if pid == "" {
		return ""
	}
	return fmt.Sprintf("%s (pid %s)", name, pid)
}

// findTunnel returns the pid of an ssh process already forwarding port.
func findTunnel(port int) (int, bool) {
	out, err := exec.Command("ps", "-axo", "pid=,command=").Output()
	if err != nil {
		return 0, false
	}
	needles := []string{fmt.Sprintf("-R %d:", port), fmt.Sprintf("-R%d:", port)}
	for _, l := range strings.Split(string(out), "\n") {
		pidStr, cmd, ok := strings.Cut(strings.TrimSpace(l), " ")
		if !ok || !strings.HasPrefix(cmd, "ssh ") {
			continue
		}
		for _, n := range needles {
			if strings.Contains(cmd, n) {
				pid, _ := strconv.Atoi(pidStr)
				return pid, true
			}
		}
	}
	return 0, false
}
