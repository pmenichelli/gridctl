package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Shell completion: each shell's script is a thin adapter that runs
// "gridctl __complete <words typed so far>" and shows what it prints, one
// suggestion per line, as "value" or "value<TAB>description". A first line of
// ":files" means "complete file names". The logic lives here, once.

const zshCompletion = `#compdef gridctl
# zsh completion for gridctl. gridctl itself works out the suggestions.
_gridctl() {
  local -a out items
  local line
  out=("${(@f)$(gridctl __complete "${(@)words[2,CURRENT]}" 2>/dev/null)}")
  if [[ ${out[1]} == ":files" ]]; then
    _files
    return
  fi
  for line in "${out[@]}"; do
    [[ -n $line ]] || continue
    if [[ $line == *$'\t'* ]]; then
      items+=("${${line%%$'\t'*}//:/\\:}:${line#*$'\t'}")
    else
      items+=("${line//:/\\:}")
    fi
  done
  _describe gridctl items
}
if [[ $funcstack[1] == _gridctl ]]; then
  _gridctl "$@"
else
  compdef _gridctl gridctl
fi
`

const bashCompletion = `# bash completion for gridctl. gridctl itself works out the suggestions.
_gridctl() {
  local tab=$'\t' line
  COMPREPLY=()
  # Line by line rather than with IFS=newline, which makes bash 3.2 (macOS)
  # join "${array[@]...}" expansions into a single word.
  while IFS= read -r line; do
    # For ":files", no matches lets bash complete file names (-o default).
    [[ $line == ":files" ]] && return
    # Values only, as bash can't show descriptions.
    [[ -n $line ]] && COMPREPLY+=("${line%%$tab*}")
  done < <(gridctl __complete "${COMP_WORDS[@]:1:COMP_CWORD}" 2>/dev/null)
}
complete -o default -F _gridctl gridctl
`

const fishCompletion = `# fish completion for gridctl. gridctl itself works out the suggestions.
function __gridctl_complete
    set -l tokens (commandline -opc)
    set -e tokens[1]
    set -l out (gridctl __complete $tokens (commandline -ct) 2>/dev/null)
    if test "$out[1]" = ":files"
        __fish_complete_path (commandline -ct)
        return
    end
    printf '%s\n' $out
end
complete -c gridctl -f -a '(__gridctl_complete)'
`

var completionScripts = map[string]string{"zsh": zshCompletion, "bash": bashCompletion, "fish": fishCompletion}

// complete prints the suggestions for words, the arguments typed after
// "gridctl", the last one being the word under the cursor (maybe empty).
func complete(w io.Writer, words []string) {
	if len(words) == 0 {
		words = []string{""}
	}
	cur, prev := words[len(words)-1], words[:len(words)-1]
	suggest := func(value, desc string) {
		if !strings.HasPrefix(strings.ToLower(value), strings.ToLower(cur)) {
			return
		}
		if desc == "" {
			fmt.Fprintln(w, value)
		} else {
			fmt.Fprintf(w, "%s\t%s\n", value, desc)
		}
	}

	if len(prev) > 0 && prev[0] == "completion" {
		switch {
		case len(prev) == 1:
			suggest("install", "set up completion for your shell")
			for _, sh := range []string{"zsh", "bash", "fish"} {
				suggest(sh, "print the "+sh+" completion script")
			}
		case len(prev) == 2 && prev[1] == "install":
			for _, sh := range []string{"zsh", "bash", "fish"} {
				suggest(sh, "")
			}
		}
		return
	}
	if len(prev) > 0 {
		if f := flagWantingValue(prev[len(prev)-1]); f != nil {
			if f.Name == "config" {
				fmt.Fprintln(w, ":files")
			}
			return
		}
	}
	if strings.HasPrefix(cur, "-") {
		flag.VisitAll(func(f *flag.Flag) { suggest("-"+f.Name, f.Usage) })
		return
	}
	if countArgs(prev) > 0 {
		return // the host is already there
	}
	for _, h := range sshHostNames(sshPath("config")) {
		suggest(h, "")
	}
	if cur != "" {
		suggest("completion", "set up shell completion")
	}
}

// flagWantingValue returns the flag word names if it takes a value from the
// next word, as -port does in "-port 4446".
func flagWantingValue(word string) *flag.Flag {
	if !strings.HasPrefix(word, "-") || strings.Contains(word, "=") {
		return nil
	}
	f := flag.Lookup(strings.TrimLeft(word, "-"))
	if f == nil {
		return nil
	}
	if b, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && b.IsBoolFlag() {
		return nil
	}
	return f
}

// countArgs counts the arguments in words that aren't flags or flag values.
func countArgs(words []string) int {
	n := 0
	for i := 0; i < len(words); i++ {
		switch {
		case flagWantingValue(words[i]) != nil:
			i++
		case !strings.HasPrefix(words[i], "-"):
			n++
		}
	}
	return n
}

// completionCmd runs "gridctl completion <shell>" and "gridctl completion
// install [shell]".
func completionCmd(args []string) int {
	switch {
	case len(args) == 1 && completionScripts[args[0]] != "":
		fmt.Print(completionScripts[args[0]])
		return 0
	case len(args) >= 1 && len(args) <= 2 && args[0] == "install":
		shell := filepath.Base(os.Getenv("SHELL"))
		if len(args) == 2 {
			shell = args[1]
		}
		msg, err := installCompletion(shell)
		if err != nil {
			fmt.Fprintln(os.Stderr, "gridctl:", err)
			return 1
		}
		fmt.Println(msg)
		return 0
	}
	fmt.Fprint(os.Stderr, "Usage:\n"+
		"  gridctl completion install [zsh|bash|fish]   set up completion for your shell\n"+
		"  gridctl completion zsh|bash|fish             print the script, to set it up yourself\n")
	return 2
}

// installCompletion writes the completion script where the shell already
// looks for one, so no shell config needs changing, and says where.
func installCompletion(shell string) (string, error) {
	script := completionScripts[shell]
	if script == "" {
		return "", fmt.Errorf("can't set up completion for %q; gridctl supports zsh, bash and fish", shell)
	}
	home, _ := os.UserHomeDir()
	var dirs []string
	var name, manual string
	switch shell {
	case "zsh":
		name, manual = "_gridctl", `eval "$(gridctl completion zsh)"`+" to ~/.zshrc"
		dirs = zshCompletionDirs()
	case "bash":
		name, manual = "gridctl", `eval "$(gridctl completion bash)"`+" to ~/.bashrc"
		// Loaded on demand by bash-completion 2, which most Linux systems
		// have. Without it, bash doesn't look anywhere by itself.
		if hasBashCompletion() {
			dirs = []string{filepath.Join(xdgDir("XDG_DATA_HOME", home, ".local/share"), "bash-completion", "completions")}
		}
	case "fish":
		name, manual = "gridctl.fish", "the output of gridctl completion fish to ~/.config/fish/completions/gridctl.fish"
		dirs = []string{filepath.Join(xdgDir("XDG_CONFIG_HOME", home, ".config"), "fish", "completions")}
	}
	for _, dir := range dirs {
		path := filepath.Join(dir, name)
		if os.MkdirAll(dir, 0o755) != nil || os.WriteFile(path, []byte(script), 0o644) != nil {
			continue
		}
		return fmt.Sprintf("Installed %s completion: %s\nOpen a new terminal to use it.", shell, path), nil
	}
	return "", fmt.Errorf("found no folder where %s loads completions by itself; add %s", shell, manual)
}

// zshCompletionDirs returns the folders in zsh's fpath that are meant for
// added completions: oh-my-zsh's custom one first, then site-functions.
func zshCompletionDirs() []string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// Interactive, so it's the fpath your terminal has after ~/.zshrc.
	out, err := exec.CommandContext(ctx, "zsh", "-ic", "print -rl -- $fpath").Output()
	if err != nil && !errors.As(err, new(*exec.ExitError)) {
		return nil
	}
	var custom, site []string
	for _, d := range strings.Split(string(out), "\n") {
		switch {
		case strings.HasSuffix(d, "/custom/completions"):
			custom = append(custom, d)
		case strings.HasSuffix(d, "/site-functions"):
			site = append(site, d)
		}
	}
	return append(custom, site...)
}

func hasBashCompletion() bool {
	for _, f := range []string{
		"/usr/share/bash-completion/bash_completion",
		"/opt/homebrew/etc/profile.d/bash_completion.sh",
		"/usr/local/etc/profile.d/bash_completion.sh",
	} {
		if _, err := os.Stat(f); err == nil {
			return true
		}
	}
	return false
}

func xdgDir(env, home, fallback string) string {
	if d := os.Getenv(env); d != "" {
		return d
	}
	return filepath.Join(home, fallback)
}
