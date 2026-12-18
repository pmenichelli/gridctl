package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

var (
	cGreen  = lipgloss.Color("2")
	cYellow = lipgloss.Color("3")
	cRed    = lipgloss.Color("1")
	cGray   = lipgloss.Color("8")
	cCyan   = lipgloss.Color("6")

	sDim    = lipgloss.NewStyle().Foreground(cGray)
	sBold   = lipgloss.NewStyle().Bold(true)
	sGreen  = lipgloss.NewStyle().Foreground(cGreen)
	sYellow = lipgloss.NewStyle().Foreground(cYellow)
	sRed    = lipgloss.NewStyle().Foreground(cRed)
	sSrc    = lipgloss.NewStyle().Foreground(cCyan)
	sBox    = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(cGray).Padding(0, 1)
	sHeader = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("0")).Background(cCyan)
)

func (m *model) View() string {
	if m.w == 0 {
		return ""
	}
	header := m.viewHeader()
	var top string
	if m.w >= 100 {
		lw := m.w / 2
		top = lipgloss.JoinHorizontal(lipgloss.Top, m.viewGrid(lw), m.viewTunnel(m.w-lw))
	} else {
		top = lipgloss.JoinVertical(lipgloss.Left, m.viewGrid(m.w), m.viewTunnel(m.w))
	}
	slots := m.viewSlots(m.w)
	footer := ansi.Truncate(m.viewFooter(), m.w, "…")
	body := lipgloss.JoinVertical(lipgloss.Left, header, top, slots)
	if rest := m.h - lipgloss.Height(body) - lipgloss.Height(footer); rest >= 4 {
		body = lipgloss.JoinVertical(lipgloss.Left, body, m.viewLog(m.w, rest))
	}
	// Too short a terminal: keep the footer and cut what doesn't fit.
	lines := strings.Split(body, "\n")
	if max := m.h - 1; len(lines) > max && max > 0 {
		lines = lines[:max]
	}
	return strings.Join(append(lines, footer), "\n")
}

func (m *model) viewHeader() string {
	left := fmt.Sprintf(" gridctl %s  Selenium Grid :%d ⇄ %s:%d", version, m.cfg.port, m.cfg.host, m.cfg.remotePort)
	right := m.now.Format("15:04:05") + " "
	gap := m.w - ansi.StringWidth(left) - ansi.StringWidth(right)
	if gap < 1 {
		gap = 1
	}
	return sHeader.Render(ansi.Truncate(left+strings.Repeat(" ", gap)+right, m.w, ""))
}

// panel draws a bordered box w columns wide, with a title row and then lines,
// each cut to fit. height, if > 0, is the number of content rows.
func panel(title, note string, w, height int, lines []string) string {
	inner := w - 4 // border and padding
	if inner < 1 {
		inner = 1
	}
	gap := inner - ansi.StringWidth(title) - ansi.StringWidth(note)
	if gap < 1 {
		gap = 1
	}
	rows := []string{ansi.Truncate(sBold.Render(title)+strings.Repeat(" ", gap)+sDim.Render(note), inner, "…")}
	for _, l := range lines {
		rows = append(rows, ansi.Truncate(l, inner, "…"))
	}
	if height > 0 {
		for len(rows) < height {
			rows = append(rows, "")
		}
		rows = rows[:height]
	}
	return sBox.Width(w - 2).Render(strings.Join(rows, "\n"))
}

func dot(style lipgloss.Style) string { return style.Render("●") }

func (m *model) viewGrid(w int) string {
	g := m.grid
	var status string
	switch g.state {
	case "ready":
		status = dot(sGreen) + " ready"
	case "starting":
		status = dot(sYellow) + " starting"
	case "stopping", "not ready":
		status = dot(sYellow) + " " + g.state
	default:
		status = dot(sRed) + " " + g.state
	}

	info := sDim.Render("not running")
	if g.proc.running() {
		info = fmt.Sprintf("pid %d · up %s", g.proc.pid(), fmtDur(m.now.Sub(g.proc.started)))
		if g.version != "" {
			info = "Selenium " + g.version + " · " + info
		}
	}

	sessions := sDim.Render("no status yet")
	if g.ready || len(g.slots) > 0 {
		sessions = fmt.Sprintf("sessions %d/%d · %d slots", g.busy(), g.maxSessions, len(g.slots))
		if g.queue > 0 {
			sessions += " · " + sYellow.Render(fmt.Sprintf("%d queued", g.queue))
		} else if g.queue == 0 {
			sessions += " · 0 queued"
		}
	}
	return panel("Grid", fmt.Sprintf("localhost:%d", m.cfg.port), w, 4, []string{status, info, sessions})
}

func (g gridState) busy() int {
	n := 0
	for _, s := range g.slots {
		if s.session != "" {
			n++
		}
	}
	return n
}

func (m *model) viewTunnel(w int) string {
	t := m.tunnel
	var status string
	switch t.state {
	case "up":
		status = dot(sGreen) + " up · " + fmtDur(m.now.Sub(t.upSince))
	case "connecting":
		status = dot(sYellow) + " connecting"
	case "freeing":
		status = dot(sYellow) + fmt.Sprintf(" port %d taken on %s · freeing it", m.cfg.remotePort, m.cfg.host)
	case "retrying":
		left := t.retryAt.Sub(m.now).Round(time.Second)
		if left < 0 {
			left = 0
		}
		status = dot(sYellow) + fmt.Sprintf(" down · reopening in %s (attempt %d/%d)", left, t.attempts, m.cfg.retries)
	case "failed":
		status = dot(sRed) + fmt.Sprintf(" down · gave up after %d attempts · press t", m.cfg.retries)
	case "stopping":
		status = dot(sYellow) + " stopping"
	default:
		status = sDim.Render("○ waiting for the Grid")
	}

	route := fmt.Sprintf("%s:%d → localhost:%d", m.cfg.host, m.cfg.remotePort, m.cfg.port)
	if t.proc.running() {
		route += fmt.Sprintf(" · pid %d", t.proc.pid())
	}

	var check string
	switch {
	case t.checking:
		check = sDim.Render("checking from " + m.cfg.host + "…")
	case t.lastCheck.IsZero():
		check = sDim.Render("not checked yet")
	case t.checkErr != "":
		check = sRed.Render(fmt.Sprintf("check failed %s ago: %s", fmtDur(m.now.Sub(t.lastCheck)), t.checkErr))
	default:
		check = fmt.Sprintf("checked %s ago · %dms", fmtDur(m.now.Sub(t.lastCheck)), t.checkTook.Milliseconds())
	}
	return panel("Tunnel", "every "+m.cfg.checkEvery.String(), w, 4, []string{status, route, check})
}

func (m *model) viewSlots(w int) string {
	g := m.grid
	if len(g.slots) == 0 {
		return panel("Slots", "", w, 0, []string{sDim.Render("waiting for the Grid…")})
	}
	nameW := 0
	for _, s := range g.slots {
		nameW = max(nameW, len(s.browser))
	}
	lines := make([]string, 0, len(g.slots))
	for _, s := range g.slots {
		name := fmt.Sprintf("%-*s", nameW, s.browser)
		if s.session == "" {
			lines = append(lines, sDim.Render("○ "+name+"  idle"))
			continue
		}
		lines = append(lines, fmt.Sprintf("%s %s  %s  %s", dot(sGreen), name, shortID(s.session), fmtDur(m.now.Sub(s.started))))
	}
	return panel("Slots", "", w, 0, lines)
}

func (m *model) viewLog(w, h int) string {
	rows := max(h-3, 1) // border and title
	var lines []string
	title, note := "Events", "l: raw output"
	if m.showRaw {
		title, note = "Raw output", "l: events"
		start := max(len(m.raw)-rows, 0)
		for _, r := range m.raw[start:] {
			lines = append(lines, sSrc.Render(fmt.Sprintf("%-6s", r.src))+" "+strings.ReplaceAll(r.text, "\t", "    "))
		}
	} else {
		start := max(len(m.events)-rows, 0)
		for _, e := range m.events[start:] {
			text := e.text
			switch e.kind {
			case evOK:
				text = sGreen.Render(text)
			case evWarn:
				text = sYellow.Render(text)
			case evErr:
				text = sRed.Render(text)
			}
			lines = append(lines, sDim.Render(e.at.Format("15:04:05"))+" "+sSrc.Render(fmt.Sprintf("%-6s", e.src))+" "+text)
		}
	}
	return panel(title, note, w, rows+1, lines)
}

func (m *model) viewFooter() string {
	if m.quitting {
		return sYellow.Render(" stopping the tunnel and the Grid… (q again to force)")
	}
	keys := []string{"q quit", "t reconnect tunnel", "g restart Grid", "l toggle raw output"}
	return sDim.Render(" " + strings.Join(keys, " · "))
}

func fmtDur(d time.Duration) string {
	d = d.Round(time.Second)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	default:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	}
}
