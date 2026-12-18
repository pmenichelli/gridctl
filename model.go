package main

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

const (
	maxEvents = 500
	maxRaw    = 2000
	// A gap this long between one-second ticks means the computer slept.
	wakeGap = 30 * time.Second
)

type gridState struct {
	proc        *proc
	gen         int
	state       string // starting, ready, stopping, exited, port busy, failed
	ready       bool
	nodeID      string
	version     string
	maxSessions int
	slots       []slotInfo
	queue       int
	polling     bool
	digest      digester
	lastLine    string
}

type tunnelState struct {
	proc       *proc
	gen        int
	state      string // waiting, connecting, up, freeing, retrying, failed, stopping
	attempts   int    // reopen attempts since the tunnel was last seen working
	retryAt    time.Time
	upSince    time.Time
	checking   bool
	nextCheck  time.Time
	lastCheck  time.Time
	checkTook  time.Duration
	checkErr   string
	failStreak int
	lastLine   string
	sock       string // the tunnel's ssh control socket
}

type model struct {
	cfg      config
	send     func(tea.Msg)
	w, h     int
	now      time.Time
	grid     gridState
	tunnel   tunnelState
	events   []event
	raw      []rawLine
	showRaw  bool
	quitting bool
}

type rawLine struct {
	src  string
	text string
}

type (
	tickMsg     time.Time
	gridPortMsg struct {
		gen   int
		free  bool
		owner string
	}
	tunnelStoppedMsg struct{ gen int }
	tunnelRetryMsg   struct{ gen int }
	quitReadyMsg     struct{}
)

func newModel(cfg config, send func(tea.Msg)) *model {
	return &model{
		cfg:    cfg,
		send:   send,
		now:    time.Now().Round(0),
		grid:   gridState{queue: -1},
		tunnel: tunnelState{state: "waiting"},
	}
}

func tick() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m *model) Init() tea.Cmd {
	return tea.Batch(m.restartGrid(), tick())
}

func (m *model) addEvent(src string, kind evKind, text string) {
	m.pushEvents(event{at: time.Now(), src: src, kind: kind, text: text})
}

// pushEvents keeps events in time order: a Grid log entry is only digested
// once it's complete, which can be after newer events were added.
func (m *model) pushEvents(evs ...event) {
	for _, ev := range evs {
		i := len(m.events)
		for i > 0 && m.events[i-1].at.After(ev.at) {
			i--
		}
		m.events = slices.Insert(m.events, i, ev)
	}
	if len(m.events) > maxEvents {
		m.events = m.events[len(m.events)-maxEvents:]
	}
}

func (m *model) addRaw(src, text string) {
	m.raw = append(m.raw, rawLine{src, text})
	if len(m.raw) > maxRaw {
		m.raw = m.raw[len(m.raw)-maxRaw:]
	}
}

// detachTunnel forgets the current tunnel so its exit isn't treated as a
// drop, and returns it for the caller to stop.
func (m *model) detachTunnel(state string) *proc {
	p := m.tunnel.proc
	m.tunnel.gen++
	m.tunnel.proc = nil
	m.tunnel.state = state
	m.tunnel.checking = false
	m.tunnel.failStreak = 0
	return p
}

// restartGrid stops the tunnel and Grid, waits for the port to be released,
// and then (on gridPortMsg) starts the Grid again.
func (m *model) restartGrid() tea.Cmd {
	oldTunnel := m.detachTunnel("waiting")
	oldGrid := m.grid.proc
	m.grid = gridState{gen: m.grid.gen + 1, state: "starting", queue: -1}
	gen, port := m.grid.gen, m.cfg.port
	return func() tea.Msg {
		oldTunnel.stop()
		oldGrid.stop()
		// Lima can hold the port for a moment after a tunnel closes.
		if waitPortFree(port, 10*time.Second) {
			return gridPortMsg{gen: gen, free: true}
		}
		return gridPortMsg{gen: gen, owner: portOwner(port)}
	}
}

func (m *model) startTunnel() {
	m.tunnel.gen++
	// A socket per tunnel, so one can't pick up a previous tunnel's leftovers.
	m.tunnel.sock = filepath.Join(m.cfg.sockDir, fmt.Sprintf("%d.sock", m.tunnel.gen))
	p, err := startProc("tunnel", m.tunnel.gen, m.send, tunnelArgv(m.cfg, m.tunnel.sock)...)
	if err != nil {
		m.tunnel.state = "failed"
		m.addEvent("tunnel", evErr, "can't start ssh: "+err.Error())
		return
	}
	m.tunnel.proc = p
	m.tunnel.state = "connecting"
	m.tunnel.failStreak = 0
	m.tunnel.lastLine = ""
	m.tunnel.checking = false
	m.tunnel.nextCheck = time.Now().Add(2 * time.Second)
	m.addEvent("tunnel", evInfo, fmt.Sprintf("opening %s:%d → localhost:%d", m.cfg.host, m.cfg.remotePort, m.cfg.port))
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height

	case tea.KeyMsg:
		if msg.Type != tea.KeyRunes {
			return m, m.handleKey(msg.String())
		}
		// Keys typed in quick succession arrive together, as "lq".
		var cmds []tea.Cmd
		for _, r := range msg.Runes {
			cmds = append(cmds, m.handleKey(string(r)))
		}
		return m, tea.Batch(cmds...)

	case tickMsg:
		return m, m.handleTick(time.Time(msg))

	case gridPortMsg:
		if msg.gen != m.grid.gen || m.quitting {
			break
		}
		if !msg.free {
			owner := msg.owner
			if owner == "" {
				owner = "another process"
			}
			m.grid.state = "port busy"
			m.addEvent("grid", evErr, fmt.Sprintf("port %d is in use by %s; press g to try again", m.cfg.port, owner))
			break
		}
		p, err := startProc("grid", msg.gen, m.send, gridArgv(m.cfg)...)
		if err != nil {
			m.grid.state = "failed"
			m.addEvent("grid", evErr, "can't start Selenium: "+err.Error())
			break
		}
		m.grid.proc = p
		m.addEvent("grid", evInfo, fmt.Sprintf("starting Grid on localhost:%d", m.cfg.port))

	case lineMsg:
		m.addRaw(msg.name, msg.text)
		if msg.name == "grid" && msg.gen == m.grid.gen {
			if msg.text != "" {
				m.grid.lastLine = msg.text
			}
			m.pushEvents(m.grid.digest.feed(msg.text, time.Now())...)
		}
		if msg.name == "tunnel" && msg.gen == m.tunnel.gen && msg.text != "" && !proxyNoise.MatchString(msg.text) {
			m.tunnel.lastLine = msg.text
			m.addEvent("tunnel", evWarn, msg.text)
		}

	case exitMsg:
		if msg.name == "grid" && msg.gen == m.grid.gen {
			return m, m.gridExited(msg.err)
		}
		if msg.name == "tunnel" && msg.gen == m.tunnel.gen {
			return m, m.tunnelExited(msg.err)
		}

	case gridStatusMsg:
		if msg.gen != m.grid.gen {
			break
		}
		m.grid.polling = false
		if msg.err != nil || !m.grid.proc.running() {
			break // expected while the Grid starts up
		}
		m.grid.nodeID, m.grid.version, m.grid.maxSessions = msg.nodeID, msg.version, msg.maxSessions
		m.grid.slots, m.grid.queue = msg.slots, msg.queue
		wasReady := m.grid.ready
		m.grid.ready = msg.ready
		if msg.ready {
			m.grid.state = "ready"
		} else if wasReady {
			m.grid.state = "not ready"
		}
		if msg.ready && !wasReady && m.tunnel.proc == nil && m.tunnel.state == "waiting" {
			m.startTunnel()
		}

	case healthMsg:
		if msg.gen != m.tunnel.gen {
			break
		}
		return m, m.handleHealth(msg)

	case tunnelRetryMsg:
		if msg.gen == m.tunnel.gen && m.tunnel.state == "retrying" {
			m.startTunnel()
		}

	case freePortMsg:
		if msg.gen == m.tunnel.gen && m.tunnel.state == "freeing" {
			return m, m.portFreed(msg)
		}

	case tunnelStoppedMsg:
		if msg.gen != m.tunnel.gen || m.quitting {
			break
		}
		if m.grid.ready {
			m.startTunnel()
		} else {
			m.tunnel.state = "waiting"
		}

	case quitReadyMsg:
		return m, tea.Quit
	}
	return m, nil
}

func (m *model) handleKey(key string) tea.Cmd {
	switch key {
	case "q", "ctrl+c":
		if m.quitting {
			return tea.Quit // don't wait; main stops what's left
		}
		m.quitting = true
		t := m.detachTunnel("stopping")
		g := m.grid.proc
		m.grid.gen++
		m.grid.proc = nil
		m.grid.state = "stopping"
		return func() tea.Msg {
			t.stop()
			g.stop()
			return quitReadyMsg{}
		}
	case "t":
		if m.quitting || !m.grid.ready {
			return nil
		}
		m.tunnel.attempts = 0
		old := m.detachTunnel("connecting")
		gen := m.tunnel.gen
		m.addEvent("tunnel", evInfo, "reconnecting (requested)")
		return func() tea.Msg {
			old.stop()
			return tunnelStoppedMsg{gen}
		}
	case "g":
		if m.quitting {
			return nil
		}
		m.addEvent("grid", evInfo, "restarting Grid (requested)")
		return m.restartGrid()
	case "l":
		m.showRaw = !m.showRaw
	}
	return nil
}

func (m *model) handleTick(now time.Time) tea.Cmd {
	// Wall clock only: Go's monotonic clock stops while macOS sleeps, so it
	// can't tell that we slept, and durations measured with it leave it out.
	wall := now.Round(0)
	if slept := wall.Sub(m.now); slept > wakeGap {
		m.handleWake(slept)
	}
	m.now = wall
	cmds := []tea.Cmd{tick()}
	m.pushEvents(m.grid.digest.flushIfQuiet(now)...)
	if m.grid.proc.running() && !m.grid.polling {
		m.grid.polling = true
		cmds = append(cmds, pollGridCmd(m.cfg.port, m.grid.gen))
	}
	if m.tunnel.proc.running() && m.grid.ready && !m.tunnel.checking && !now.Before(m.tunnel.nextCheck) {
		m.tunnel.checking = true
		cmds = append(cmds, checkTunnelCmd(m.cfg, m.tunnel.gen, m.grid.nodeID, m.tunnel.sock))
	}
	return tea.Batch(cmds...)
}

// handleWake runs after the computer slept. The tunnel may have died while
// nothing was watching, and the network may still be coming back, so check
// it right away with the full number of reopen attempts.
func (m *model) handleWake(slept time.Duration) {
	m.addEvent("host", evInfo, "woke up after "+fmtDur(slept))
	m.tunnel.attempts = 0
	m.tunnel.failStreak = 0
	m.tunnel.nextCheck = time.Time{}
	if m.tunnel.state == "failed" && m.grid.ready && !m.quitting {
		m.startTunnel()
	}
}

func (m *model) handleHealth(msg healthMsg) tea.Cmd {
	now := time.Now()
	m.tunnel.checking = false
	m.tunnel.lastCheck = now
	m.tunnel.checkTook = msg.took
	m.tunnel.nextCheck = now.Add(m.cfg.checkEvery)
	if msg.ok {
		if m.tunnel.state != "up" {
			m.tunnel.upSince = now
			m.addEvent("tunnel", evOK, fmt.Sprintf("up · %s reaches the Grid at localhost:%d", m.cfg.host, m.cfg.remotePort))
		}
		m.tunnel.state = "up"
		m.tunnel.attempts = 0
		m.tunnel.failStreak = 0
		m.tunnel.checkErr = ""
		return nil
	}
	m.tunnel.checkErr = msg.detail
	m.tunnel.failStreak++
	if m.tunnel.failStreak < 2 {
		// Could be a blip: look again soon before reconnecting.
		m.tunnel.nextCheck = now.Add(2 * time.Second)
		if m.tunnel.state == "up" {
			m.addEvent("tunnel", evWarn, "check failed: "+msg.detail)
		}
		return nil
	}
	m.addEvent("tunnel", evWarn, m.cfg.host+" can't reach the Grid ("+msg.detail+"); reconnecting")
	p := m.tunnel.proc
	return func() tea.Msg {
		p.stop() // its exitMsg takes the usual reopen path
		return nil
	}
}

func (m *model) gridExited(err error) tea.Cmd {
	m.grid.proc = nil
	m.grid.ready = false
	m.grid.slots = nil
	m.grid.state = "exited"
	m.pushEvents(m.grid.digest.flush()...)
	text := "Grid exited (" + exitText(err) + ")"
	if m.grid.lastLine != "" {
		text += ": " + m.grid.lastLine
	}
	m.addEvent("grid", evErr, text+"; press g to restart")
	old := m.detachTunnel("waiting")
	return func() tea.Msg {
		old.stop()
		return nil
	}
}

func (m *model) tunnelExited(err error) tea.Cmd {
	m.tunnel.proc = nil
	m.tunnel.checking = false
	if !m.grid.ready {
		m.tunnel.state = "waiting"
		return nil
	}
	if strings.Contains(m.tunnel.lastLine, "remote port forwarding failed") {
		// Usually an earlier connection that dropped without the host
		// noticing: its session keeps the port for minutes.
		m.tunnel.state = "freeing"
		m.addEvent("tunnel", evWarn, fmt.Sprintf("port %d on %s is taken, probably by an old SSH session that never closed", m.cfg.remotePort, m.cfg.host))
		m.addEvent("tunnel", evInfo, fmt.Sprintf("trying to free it: looking on %s for what holds the port…", m.cfg.host))
		return freePortCmd(m.cfg, m.tunnel.gen)
	}
	text := "closed (" + exitText(err) + ")"
	if hint := tunnelHint(m.tunnel.lastLine, m.cfg); hint != "" {
		text += ": " + hint
	}
	m.addEvent("tunnel", evWarn, text)
	return m.retryTunnel()
}

// retryTunnel schedules the next attempt to open the tunnel, or gives up.
func (m *model) retryTunnel() tea.Cmd {
	if m.tunnel.attempts >= m.cfg.retries {
		m.tunnel.state = "failed"
		m.addEvent("tunnel", evErr, fmt.Sprintf("gave up after %d attempts; press t to try again", m.cfg.retries))
		return nil
	}
	m.tunnel.attempts++
	delay := time.Duration(1<<(m.tunnel.attempts-1)) * 2 * time.Second
	m.tunnel.state = "retrying"
	m.tunnel.retryAt = time.Now().Add(delay)
	m.addEvent("tunnel", evInfo, fmt.Sprintf("reopening in %s (attempt %d/%d)", delay, m.tunnel.attempts, m.cfg.retries))
	gen := m.tunnel.gen
	return tea.Tick(delay, func(time.Time) tea.Msg { return tunnelRetryMsg{gen} })
}

// portFreed reports what freePortCmd found, and goes on retrying unless the
// port is held by something gridctl won't stop.
func (m *model) portFreed(msg freePortMsg) tea.Cmd {
	port, host := m.cfg.remotePort, m.cfg.host
	otherPort := fmt.Sprintf("use another port: gridctl %s -remote-port %d, and point your tests at it", host, port+1)
	switch {
	case msg.err != "":
		m.addEvent("tunnel", evWarn, fmt.Sprintf("couldn't look on %s: %s", host, msg.err))
	case msg.noSudo:
		m.addEvent("tunnel", evErr, fmt.Sprintf("can't see what holds port %d on %s: sudo there asks for a password", port, host))
		m.addEvent("tunnel", evInfo, "the port frees itself once the old session times out, after a few minutes; or "+otherPort)
	case len(msg.others) > 0:
		m.tunnel.state = "failed"
		m.addEvent("tunnel", evErr, fmt.Sprintf("found port %d on %s used by %s, not an SSH session; leaving it alone", port, host, strings.Join(msg.others, ", ")))
		m.addEvent("tunnel", evInfo, otherPort)
		return nil
	case len(msg.killed) > 0:
		m.addEvent("tunnel", evInfo, fmt.Sprintf("found an old SSH session holding port %d on %s (pid %s)", port, host, strings.Join(msg.killed, ", ")))
		m.addEvent("tunnel", evOK, fmt.Sprintf("ended it; port %d on %s is free", port, host))
	default:
		m.addEvent("tunnel", evInfo, fmt.Sprintf("nothing holds port %d on %s any more", port, host))
	}
	return m.retryTunnel()
}
