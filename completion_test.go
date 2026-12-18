package main

import (
	"bytes"
	"flag"
	"strings"
	"testing"
)

func TestComplete(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeFile(t, home, ".ssh/config", "Host lima-devbox pablo\nHost prod-* !prod-secret\nHost pablo\n")
	testFlags := flag.CommandLine
	t.Cleanup(func() { flag.CommandLine = testFlags })
	flag.CommandLine = flag.NewFlagSet("gridctl", flag.ContinueOnError)
	defineFlags(&config{})

	for _, tc := range []struct {
		words []string
		want  string
	}{
		{nil, "lima-devbox\npablo"},
		{[]string{"lima"}, "lima-devbox"},
		{[]string{"LIMA"}, "lima-devbox"},
		{[]string{"-port", "4446", "pa"}, "pablo"},
		{[]string{"pablo", ""}, ""},
		{[]string{"pablo", "-re"}, "-remote-port\tport on the host the tunnel opens (default: same as -port)\n" +
			"-retries\ttimes to reopen a dropped tunnel before giving up"},
		{[]string{"-port", ""}, ""},
		{[]string{"-config", ""}, ":files"},
		{[]string{"-version", "pa"}, "pablo"},
		{[]string{"comp"}, "completion\tset up shell completion"},
		{[]string{"completion", "i"}, "install\tset up completion for your shell"},
		{[]string{"completion", "install", "z"}, "zsh"},
	} {
		var out bytes.Buffer
		complete(&out, tc.words)
		if got := strings.TrimSpace(out.String()); got != tc.want {
			t.Errorf("complete(%q) =\n%s\nwant\n%s", tc.words, got, tc.want)
		}
	}
}
