package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func gridArgv(cfg config) []string {
	return []string{cfg.selenium, "standalone", "--config", cfg.gridConfig,
		"--host", "localhost", "--port", fmt.Sprint(cfg.port)}
}

type slotInfo struct {
	browser string
	session string // empty when idle
	started time.Time
}

type gridStatusMsg struct {
	gen         int
	err         error
	ready       bool
	nodeID      string
	version     string
	maxSessions int
	slots       []slotInfo
	queue       int // -1 if unknown
}

var httpClient = &http.Client{Timeout: 2 * time.Second}

func pollGridCmd(port, gen int) tea.Cmd {
	return func() tea.Msg {
		msg := gridStatusMsg{gen: gen, queue: -1}
		base := fmt.Sprintf("http://localhost:%d", port)

		var st struct {
			Value struct {
				Ready bool `json:"ready"`
				Nodes []struct {
					ID          string `json:"id"`
					Version     string `json:"version"`
					MaxSessions int    `json:"maxSessions"`
					Slots       []struct {
						Stereotype struct {
							BrowserName string `json:"browserName"`
						} `json:"stereotype"`
						Session *struct {
							SessionID string    `json:"sessionId"`
							Start     time.Time `json:"start"`
						} `json:"session"`
					} `json:"slots"`
				} `json:"nodes"`
			} `json:"value"`
		}
		resp, err := httpClient.Get(base + "/status")
		if err != nil {
			msg.err = err
			return msg
		}
		defer resp.Body.Close()
		if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
			msg.err = err
			return msg
		}
		msg.ready = st.Value.Ready
		for _, n := range st.Value.Nodes {
			msg.nodeID = n.ID
			msg.version, _, _ = strings.Cut(n.Version, " ")
			msg.maxSessions += n.MaxSessions
			for _, s := range n.Slots {
				si := slotInfo{browser: s.Stereotype.BrowserName}
				if s.Session != nil {
					si.session, si.started = s.Session.SessionID, s.Session.Start
				}
				msg.slots = append(msg.slots, si)
			}
		}
		sort.SliceStable(msg.slots, func(i, j int) bool {
			return strings.ToLower(msg.slots[i].browser) < strings.ToLower(msg.slots[j].browser)
		})

		// The queue size is only exposed through GraphQL.
		var gq struct {
			Data struct {
				Grid struct {
					SessionQueueSize int `json:"sessionQueueSize"`
				} `json:"grid"`
			} `json:"data"`
		}
		q := []byte(`{"query": "{ grid { sessionQueueSize } }"}`)
		if resp, err := httpClient.Post(base+"/graphql", "application/json", bytes.NewReader(q)); err == nil {
			if json.NewDecoder(resp.Body).Decode(&gq) == nil {
				msg.queue = gq.Data.Grid.SessionQueueSize
			}
			resp.Body.Close()
		}
		return msg
	}
}

type evKind int

const (
	evInfo evKind = iota
	evOK
	evWarn
	evErr
)

type event struct {
	at   time.Time
	src  string
	kind evKind
	text string
}

// digester turns the Grid's log into a few events worth seeing. A log entry
// can span several lines (capabilities, stack traces), so an entry is only
// complete once the next one starts, or once it has been quiet for a moment.
type digester struct {
	cur      []string
	curAt    time.Time
	lastWarn string
}

var (
	headRe    = regexp.MustCompile(`^\d{2}:\d{2}:\d{2}\.\d{3} (\w+) \[([^\]]+)\] - (.*)$`)
	browserRe = regexp.MustCompile(`browserName[:=] ?([^,}\]]+)`)
	versionRe = regexp.MustCompile(`browserVersion[:=] ?(\d+)`)
	idRe      = regexp.MustCompile(`Id: ([0-9a-f]+)`)
	reasonRe  = regexp.MustCompile(`Reason: (.+)$`)
	excRe     = regexp.MustCompile(`^[\w.$]+(Exception|Error): `)
)

const maxEntryLines = 50

func (d *digester) feed(line string, now time.Time) []event {
	if headRe.MatchString(line) {
		evs := d.flush()
		d.cur, d.curAt = []string{line}, now
		return evs
	}
	if d.cur != nil {
		if len(d.cur) < maxEntryLines {
			d.cur = append(d.cur, line)
		}
		return nil
	}
	// Output from before logging is set up, like Java failing to start.
	if s := strings.TrimSpace(line); s != "" {
		return []event{{at: now, src: "grid", kind: evWarn, text: s}}
	}
	return nil
}

// flushIfQuiet completes the pending entry once no more lines came for a bit.
func (d *digester) flushIfQuiet(now time.Time) []event {
	if d.cur != nil && now.Sub(d.curAt) > 300*time.Millisecond {
		return d.flush()
	}
	return nil
}

func (d *digester) flush() []event {
	if d.cur == nil {
		return nil
	}
	lines, at := d.cur, d.curAt
	d.cur = nil
	text, kind, ok := d.digest(lines)
	if !ok {
		return nil
	}
	return []event{{at: at, src: "grid", kind: kind, text: text}}
}

func (d *digester) digest(lines []string) (string, evKind, bool) {
	m := headRe.FindStringSubmatch(lines[0])
	level, msg := m[1], m[3]
	full := strings.Join(lines, "\n")
	switch {
	case strings.HasPrefix(msg, "Started Selenium Standalone"):
		ver, _, _ := strings.Cut(strings.TrimPrefix(msg, "Started Selenium Standalone "), " ")
		return "Grid ready · Selenium " + ver, evOK, true
	case strings.HasPrefix(msg, "Session request received by the Distributor"):
		return "requested " + firstMatch(browserRe, full, "a browser"), evInfo, true
	case strings.HasPrefix(msg, "Session created by the Distributor"):
		text := "▶ " + firstMatch(browserRe, full, "browser")
		if v := firstMatch(versionRe, full, ""); v != "" {
			text += " " + v
		}
		return text + " started · " + shortID(firstMatch(idRe, msg, "?")), evOK, true
	case strings.HasPrefix(msg, "Deleted session from local Session Map"):
		return "■ " + shortID(firstMatch(idRe, msg, "?")) + " ended · " + firstMatch(reasonRe, msg, "closed"), evInfo, true
	case strings.HasPrefix(msg, "Trying to stop all running sessions"):
		return "Grid shutting down", evInfo, true
	case strings.Contains(msg, "from UP to DOWN"):
		return "Grid node went DOWN", evErr, true
	case level == "WARN" || level == "SEVERE" || level == "ERROR":
		text := strings.TrimSpace(msg)
		if strings.HasPrefix(text, "{") {
			return "", 0, false // OpenTelemetry span dumps
		}
		if text == "" && len(lines) > 1 {
			text = strings.TrimSpace(lines[1])
		}
		// Selenium often logs the same failure twice, once with the
		// exception class in front.
		text = excRe.ReplaceAllString(text, "")
		if d.lastWarn != "" && (strings.Contains(d.lastWarn, text) || strings.Contains(text, d.lastWarn)) {
			return "", 0, false
		}
		d.lastWarn = text
		if level == "WARN" {
			return text, evWarn, true
		}
		return text, evErr, true
	}
	return "", 0, false
}

func firstMatch(re *regexp.Regexp, s, fallback string) string {
	if m := re.FindStringSubmatch(s); m != nil {
		return strings.TrimSpace(m[1])
	}
	return fallback
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}
