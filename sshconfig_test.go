package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckSSHHost(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeFile(t, home, ".ssh/lima/one.config", "Host lima-devbox\n  Hostname 127.0.0.1\n")
	writeFile(t, home, "other.config", "Host from-home\n")
	writeFile(t, home, ".ssh/config", `# relative to ~/.ssh, with a glob
Include lima/*.config
Include ~/other.config ~/missing.config
Host pablo
  User client
Host=Work-* !work-secret
Host "quoted"
Host *
  ServerAliveInterval 20
`)

	for _, tc := range []struct{ name, wantErr string }{
		{"pablo", ""},
		{"PABLO", ""},
		{"lima-devbox", ""},
		{"from-home", ""},
		{"work-api", ""},
		{"quoted", ""},
		{"work-secret", `there's no Host "work-secret"`},
		{"devbox", "did you mean lima-devbox?"},
		{"nothing", `there's no Host "nothing" in ~/.ssh/config or the files it includes`},
	} {
		err := checkSSHHost(sshPath("config"), tc.name)
		switch {
		case tc.wantErr == "" && err != nil:
			t.Errorf("%s: unexpected error: %v", tc.name, err)
		case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
			t.Errorf("%s: error %v, want one containing %q", tc.name, err, tc.wantErr)
		}
	}
}

func writeFile(t *testing.T, home, rel, body string) {
	t.Helper()
	p := filepath.Join(home, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCheckSSHHostWithoutConfig(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := checkSSHHost(sshPath("config"), "pablo"); err == nil || !strings.Contains(err.Error(), "can't read your ssh config") {
		t.Errorf("error %v, want one about reading the config", err)
	}
}

func TestParseFreePort(t *testing.T) {
	msg := parseFreePort("killed 2138602\nother 4242 python3\n")
	if strings.Join(msg.killed, ",") != "2138602" || strings.Join(msg.others, ",") != "python3 (pid 4242)" || msg.noSudo {
		t.Errorf("got %+v", msg)
	}
	if !parseFreePort("nosudo\n").noSudo {
		t.Error("nosudo not detected")
	}
}
