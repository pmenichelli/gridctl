package main

import (
	"os"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func digestFile(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var d digester
	var got []string
	now := time.Now()
	for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		for _, ev := range d.feed(line, now) {
			got = append(got, ev.text)
		}
	}
	for _, ev := range d.flush() {
		got = append(got, ev.text)
	}
	return got
}

func TestDigestSession(t *testing.T) {
	got := digestFile(t, "testdata/session.log")
	want := []string{
		"Grid ready · Selenium 4.51.0",
		"requested chrome",
		"▶ chrome 159 started · 3c2c7ba8",
		"■ 3c2c7ba8 ended · session closed normally (QUIT command)",
		"Grid shutting down",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestDigestWarningsOnceWithoutSpans(t *testing.T) {
	got := digestFile(t, "testdata/warn.log")
	want := []string{
		"Unable to execute request for an existing session: Unable to find session with ID:",
		"Grid shutting down",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestWakeChecksTunnelAtOnce(t *testing.T) {
	for _, tc := range []struct {
		name      string
		lastTick  time.Duration
		wantWake  bool
		wantCheck bool
	}{
		{"normal tick", time.Second, false, false},
		{"after a night", 9 * time.Hour, true, true},
	} {
		m := newModel(config{port: 4445, remotePort: 4445, host: "lima-devbox", retries: 3, checkEvery: 10 * time.Second}, func(tea.Msg) {})
		m.now = time.Now().Add(-tc.lastTick).Round(0)
		m.grid.ready = true
		m.tunnel.proc = &proc{done: make(chan struct{})} // counts as running
		m.tunnel.state, m.tunnel.attempts = "up", 2
		m.tunnel.nextCheck = time.Now().Add(8 * time.Second)

		m.handleTick(time.Now())

		woke := len(m.events) > 0 && m.events[len(m.events)-1].text == "woke up after 9h00m"
		if woke != tc.wantWake {
			t.Errorf("%s: wake event = %v, want %v (events: %v)", tc.name, woke, tc.wantWake, m.events)
		}
		if m.tunnel.checking != tc.wantCheck {
			t.Errorf("%s: checking = %v, want %v", tc.name, m.tunnel.checking, tc.wantCheck)
		}
		if tc.wantWake && m.tunnel.attempts != 0 {
			t.Errorf("%s: attempts = %d, want 0", tc.name, m.tunnel.attempts)
		}
	}
}

func TestViewFitsTerminal(t *testing.T) {
	for _, size := range [][2]int{{140, 40}, {90, 30}, {60, 24}} {
		m := newModel(config{port: 4445, remotePort: 4445, host: "lima-devbox", retries: 3, checkEvery: 10 * time.Second}, func(tea.Msg) {})
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		m.grid.state, m.grid.ready, m.grid.version, m.grid.maxSessions, m.grid.queue = "ready", true, "4.51.0", 3, 0
		m.grid.slots = []slotInfo{
			{browser: "chrome", session: "3c2c7ba881bc37eecb0b1d76671297a3", started: time.Now().Add(-75 * time.Second)},
			{browser: "chrome"}, {browser: "firefox"}, {browser: "firefox"}, {browser: "safari"},
			{browser: "Safari Technology Preview"},
		}
		m.tunnel.state, m.tunnel.upSince, m.tunnel.lastCheck = "up", time.Now().Add(-time.Minute), time.Now()
		for i := 0; i < 50; i++ {
			m.addEvent("grid", evWarn, strings.Repeat("a very long warning ", 20))
		}
		out := m.View()
		lines := strings.Split(out, "\n")
		// Short terminals get the events panel dropped, so may not be full.
		if len(lines) > size[1] || (size[1] >= 30 && len(lines) != size[1]) {
			t.Errorf("%dx%d: view is %d lines high", size[0], size[1], len(lines))
		}
		for i, l := range lines {
			if w := ansi.StringWidth(l); w > size[0] {
				t.Errorf("%dx%d: line %d is %d wide: %q", size[0], size[1], i, w, ansi.Strip(l))
			}
		}
		if testing.Verbose() && size[0] == 140 {
			t.Log("\n" + ansi.Strip(out))
		}
	}
}
