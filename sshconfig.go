package main

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// checkSSHHost returns an error if no Host entry in the ssh config at
// configPath, or in the files it includes, matches name. A catch-all
// "Host *" doesn't count: it would match a typo too.
func checkSSHHost(configPath, name string) error {
	hosts, err := readSSHHosts(configPath, 0)
	if err != nil {
		return fmt.Errorf("can't read your ssh config: %w", err)
	}
	for _, patterns := range hosts {
		if hostMatches(patterns, name) {
			return nil
		}
	}
	msg := fmt.Sprintf("there's no Host %q in ~/.ssh/config or the files it includes", name)
	if similar := similarHosts(hosts, name); len(similar) > 0 {
		msg += "; did you mean " + strings.Join(similar, " or ") + "?"
	}
	return fmt.Errorf("%s", msg)
}

// sshHostNames lists the host names in the ssh config, leaving out patterns,
// for completion.
func sshHostNames(configPath string) []string {
	hosts, _ := readSSHHosts(configPath, 0)
	var names []string
	for _, patterns := range hosts {
		for _, p := range patterns {
			if !strings.ContainsAny(p, "*?!") && !slices.Contains(names, p) {
				names = append(names, p)
			}
		}
	}
	return names
}

// readSSHHosts returns the patterns of every Host line, following Includes
// the way ssh does: relative paths are in ~/.ssh, and globs are expanded.
func readSSHHosts(configPath string, depth int) ([][]string, error) {
	if depth > 16 {
		return nil, fmt.Errorf("too many nested Includes at %s", configPath)
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		return nil, err
	}
	var hosts [][]string
	for _, line := range strings.Split(string(data), "\n") {
		key, args := splitSSHLine(line)
		switch strings.ToLower(key) {
		case "host":
			hosts = append(hosts, args)
		case "include":
			for _, arg := range args {
				files, _ := filepath.Glob(sshPath(arg))
				for _, f := range files {
					// ssh skips included files it can't read, and so do we.
					if sub, err := readSSHHosts(f, depth+1); err == nil {
						hosts = append(hosts, sub...)
					}
				}
			}
		}
	}
	return hosts, nil
}

// splitSSHLine splits a config line into its keyword and arguments. Keywords
// can be followed by spaces or "=", and arguments can be double-quoted.
func splitSSHLine(line string) (string, []string) {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return "", nil
	}
	end := strings.IndexAny(line, " \t=")
	if end < 0 {
		return line, nil
	}
	key, rest := line[:end], strings.TrimLeft(line[end:], " \t")
	rest = strings.TrimLeft(strings.TrimPrefix(rest, "="), " \t")

	var args []string
	var cur strings.Builder
	quoted := false
	for _, r := range rest {
		switch {
		case r == '"':
			quoted = !quoted
		case (r == ' ' || r == '\t') && !quoted:
			if cur.Len() > 0 {
				args = append(args, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		args = append(args, cur.String())
	}
	return key, args
}

func sshPath(p string) string {
	home, _ := os.UserHomeDir()
	switch {
	case strings.HasPrefix(p, "~/"):
		return filepath.Join(home, p[2:])
	case filepath.IsAbs(p):
		return p
	default:
		return filepath.Join(home, ".ssh", p)
	}
}

// hostMatches applies ssh's rules for a Host line: name must match one of the
// patterns and none of the negated ("!") ones. Matching ignores case.
func hostMatches(patterns []string, name string) bool {
	name = strings.ToLower(name)
	matched := false
	for _, p := range patterns {
		negated := strings.HasPrefix(p, "!")
		p = strings.ToLower(strings.TrimPrefix(p, "!"))
		ok, _ := path.Match(p, name)
		switch {
		case ok && negated:
			return false
		case ok && p != "*":
			matched = true
		}
	}
	return matched
}

// similarHosts suggests defined hosts that contain name, or are contained in
// it, such as lima-devbox for devbox.
func similarHosts(hosts [][]string, name string) []string {
	name = strings.ToLower(name)
	var out []string
	for _, patterns := range hosts {
		for _, p := range patterns {
			lp := strings.ToLower(p)
			if strings.ContainsAny(p, "*?!") || len(out) == 3 || lp == name || slices.Contains(out, p) {
				continue
			}
			if strings.Contains(lp, name) || strings.Contains(name, lp) {
				out = append(out, p)
			}
		}
	}
	return out
}
