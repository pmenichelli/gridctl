# gridctl

A terminal dashboard that runs a Selenium Grid on your machine and the SSH
reverse tunnel that lets a dev VM (or any remote box) use it, keeps the tunnel
alive, and shows what the Grid is doing.

```
 gridctl v0.2.0  Selenium Grid :4445 ⇄ lima-devbox:4445                                    17:28:32
╭────────────────────────────────────────────────╮╭────────────────────────────────────────────────╮
│ Grid                            localhost:4445 ││ Tunnel                               every 10s │
│ ● ready                                        ││ ● up · 10s                                     │
│ Selenium 4.51.0 · pid 49103 · up 14s           ││ lima-devbox:4445 → localhost:4445 · pid 49…    │
│ sessions 1/3 · 6 slots · 0 queued              ││ checked 10s ago · 179ms                        │
╰────────────────────────────────────────────────╯╰────────────────────────────────────────────────╯
╭──────────────────────────────────────────────────────────────────────────────────────────────────╮
│ Slots                                                                                            │
│ ○ chrome                     idle                                                                │
│ ○ chrome                     idle                                                                │
│ ○ firefox                    idle                                                                │
│ ● firefox                    f9375313  6s                                                        │
│ ○ safari                     idle                                                                │
│ ○ Safari Technology Preview  idle                                                                │
╰──────────────────────────────────────────────────────────────────────────────────────────────────╯
╭──────────────────────────────────────────────────────────────────────────────────────────────────╮
│ Events                                                                             l: raw output │
│ 17:28:18 grid   starting Grid on localhost:4445                                                  │
│ 17:28:18 grid   Grid ready · Selenium 4.51.0                                                     │
│ 17:28:19 tunnel opening lima-devbox:4445 → localhost:4445                                        │
│ 17:28:22 tunnel up · lima-devbox reaches the Grid at localhost:4445                              │
│ 17:28:22 grid   requested firefox                                                                │
│ 17:28:23 grid   requested chrome                                                                 │
│ 17:28:25 grid   ▶ chrome 159 started · c627a454                                                  │
│ 17:28:26 grid   ▶ firefox 162 started · f9375313                                                 │
│ 17:28:28 grid   ■ c627a454 ended · session closed normally (QUIT command)                        │
╰──────────────────────────────────────────────────────────────────────────────────────────────────╯
 q quit · t reconnect tunnel · g restart Grid · l toggle raw output
```

## Why

When your code and test runner live in a Linux VM but you want the browsers on
your Mac (to watch them, open DevTools, or run Safari), you need two
long-running commands in two terminals:

```bash
selenium standalone --config ~/selenium/grid.toml --host localhost --port 4445
ssh -N -R 4445:localhost:4445 lima-devbox
```

The order matters, the tunnel dies when the laptop sleeps or the network
changes, and the Grid's log is mostly stack traces and telemetry. gridctl runs
both, starts them in the right order, notices when the tunnel stops working,
reopens it, and boils the Grid's log down to the events you care about.

## Features

- **One command, one screen.** Starts the Grid, waits until it's ready, then
  opens the tunnel. `q` stops both, tunnel first.
- **Any SSH host.** A local VM, a remote dev box behind a bastion: anything
  with a `Host` entry in `~/.ssh/config`.
- **End-to-end tunnel check.** Every 10 seconds it fetches the Grid's
  `/status` from the host, the same way your tests reach it, and checks the
  answer comes from *this* Grid, not something else on that port.
- **Automatic reconnects.** A dropped tunnel is reopened up to 3 times in a
  row, 2s, 4s and 8s apart, with ssh's error and a hint for the usual causes.
  After that it waits for you to press `t`.
- **Frees stuck ports.** When an old SSH session on the host still holds the
  tunnel's port, gridctl finds it, ends it, and says so step by step.
- **Survives a closed lid.** When the laptop wakes up, it checks the tunnel
  straight away with a fresh set of reopen attempts, even if it had given up
  before the laptop went to sleep.
- **Live slots.** Every browser slot, idle or busy, with its session ID and
  how long it's been running, plus sessions in use and queued requests.
- **A readable log.** Session requests, starts and ends, and warnings, each
  on one line. Stack traces and OpenTelemetry dumps are dropped, and warnings
  Selenium logs twice are shown once. Press `l` for the raw output.

## Install

gridctl needs `ssh`, and the Selenium server as a `selenium` command, which
needs Java.

With [grm](https://github.com/jsnjack/grm), which installs it to
`/usr/local/bin` and updates it with `grm update`:

```bash
grm install pmenichelli/gridctl
grm install SeleniumHQ/selenium -f jar   # the Selenium server, if you don't have it
```

Or with Go 1.26 or later:

```bash
go install github.com/pmenichelli/gridctl@latest
```

`gridctl -version` prints the installed version. Releases are built for macOS
(Apple Silicon and Intel), where it's tested with Lima. It should work with
any SSH host.

## Tab completion

Run this once, after installing:

```bash
gridctl completion install
```

It writes gridctl's completion for your shell (zsh, bash or fish, going by
`$SHELL`) to a folder that shell already loads completions from, so your shell
config stays as it is, and tells you where. Open a new terminal, and:

- `gridctl lima-su<Tab>` completes the host from `~/.ssh/config`
- `gridctl -<Tab>` lists the flags, with what they do in zsh and fish
- `gridctl -config <Tab>` completes file names

If your shell has no such folder (bash without the bash-completion package,
as on a stock Mac), it tells you the line to add instead:

| Shell | Manual setup |
| --- | --- |
| zsh | `eval "$(gridctl completion zsh)"` in `~/.zshrc` |
| bash | `eval "$(gridctl completion bash)"` in `~/.bashrc` |
| fish | `gridctl completion fish > ~/.config/fish/completions/gridctl.fish` |

If zsh doesn't pick it up in a new terminal, clear its completion cache with
`rm -f ~/.zcompdump*` and open another one.

## Grid config

gridctl passes `-config` to `selenium standalone`. One config can offer every
browser you have. For example `~/selenium/grid.toml`:

```toml
[node]
detect-drivers = false
selenium-manager = true   # downloads the matching chromedriver and geckodriver
max-sessions = 3          # total across all browsers below

[[node.driver-configuration]]
display-name = "Chrome"
stereotype = '{"browserName": "chrome"}'
max-sessions = 2          # two-browser tests open a second one

[[node.driver-configuration]]
display-name = "Firefox"
stereotype = '{"browserName": "firefox"}'
max-sessions = 2

[[node.driver-configuration]]
display-name = "Safari"
stereotype = '{"browserName": "safari", "platformName": "mac"}'
max-sessions = 1          # safaridriver runs one session per Safari app

[[node.driver-configuration]]
display-name = "Safari Technology Preview"
stereotype = '{"browserName": "Safari Technology Preview", "platformName": "mac"}'
max-sessions = 1
```

For Safari, enable **Develop → Allow Remote Automation** in each Safari app.

## Usage

```bash
gridctl lima-devbox                      # Grid on :4445, tunnel into a Lima VM
gridctl devbox                           # any Host from ~/.ssh/config
gridctl devbox -remote-port 5555         # another port on the host
```

On the host, point your test runner at `localhost:4445` as the Selenium hub.

The host must be a `Host` entry in `~/.ssh/config`, or in a file it includes,
and `ssh <host>` must work without asking for a password or passphrase.
gridctl checks both before it starts, and suggests close names for a typo:

```
$ gridctl devbox
gridctl: there's no Host "devbox" in ~/.ssh/config or the files it includes; did you mean lima-devbox?
```

It also refuses to start if the local port is taken or a tunnel for it is
already running, and tells you which process holds it.

| Key | Action |
| --- | --- |
| `q` | Stop the tunnel, then the Grid, and exit. Press again to exit without waiting. |
| `t` | Reconnect the tunnel and reset the retry count. |
| `g` | Restart the Grid (and the tunnel after it). |
| `l` | Switch between events and the raw output. |

| Flag | Default | Description |
| --- | --- | --- |
| `-config` | `~/selenium/grid.toml` | Selenium Grid config file. |
| `-port` | `4445` | Local port the Grid listens on. |
| `-remote-port` | same as `-port` | Port the tunnel opens on the host. |
| `-retries` | `3` | Times to reopen a dropped tunnel before giving up. |
| `-check-every` | `10s` | How often to check the Grid from the host. |
| `-selenium` | `selenium` | Selenium server command. |

## How it works

**Start-up order.** Lima forwards every port that opens in the VM back to
your Mac's `localhost`. If the tunnel opens port 4445 in the VM before the
Grid has bound it on the Mac, Lima takes it, and the Grid fails with
`Address already in use`. So gridctl starts the Grid, waits until `/status`
says it's ready, and only then opens the tunnel. Restarts follow the same
order, and shutdown is the reverse.

**The tunnel.** It's an `ssh -N -R` with its own connection, never one shared
with other ssh commands, which can be stale after a sleep. With
`ExitOnForwardFailure`, ssh exits if it can't open the port on the host. With
`ServerAliveInterval=10` and `ServerAliveCountMax=3`, it exits within about
30 seconds of the connection going dead. Either way, gridctl sees the exit
and reopens it.

**The health check.** It runs `curl localhost:<port>/status` on the host and
looks for the Grid's node ID in the answer. It runs over the tunnel's own
connection (the tunnel is an ssh `ControlMaster`), so it tests that very
connection, takes milliseconds, and doesn't log in again through a bastion
every 10 seconds. One failure triggers a quick second check; two in a row
restart the tunnel. A passing check resets the retry count, so the limit is
on consecutive failures.

**Stuck ports.** When a connection goes away without the host noticing, its
SSH session keeps listening on the tunnel's port, and no new tunnel can open
it. Through a proxy that ignores the client leaving, like
`ProxyCommand … openssl s_client -quiet`, that lasts minutes, and happens on
every reconnect. So when ssh reports `remote port forwarding failed`, gridctl
logs in, uses `sudo ss` to find what holds the port, and ends it if it's an
SSH session of the same user. Anything else it leaves alone and suggests
`-remote-port`. Without passwordless `sudo` on the host it can't see the
holder, and the port frees itself once the session times out.

**Sleep.** Closing the lid freezes everything: gridctl, the Grid, ssh and the
VM. With a local VM both ends of the tunnel resume together, so it usually
keeps working. With a remote box the server has long dropped the connection.
gridctl ticks every second, so a jump of more than 30 seconds on the wall
clock means the laptop slept. It then logs how long, resets the retry count,
checks the tunnel at once instead of waiting for the next check, and reopens
it if it had given up. Uptimes are measured on the wall clock, because Go's
monotonic clock on macOS stops during sleep.

**Processes.** The Grid and the tunnel run in their own process groups, so
stopping the Grid also stops the drivers and browsers it started. They get
`SIGTERM`, then `SIGKILL` after 10 seconds. Closing the terminal or sending
`SIGTERM` to gridctl goes through the same shutdown.

## Development

```bash
make test                     # go vet and go test
make build VERSION=v0.1.0     # binaries in bin/<os>_<arch>/
```

The tests run the log digest against real Grid output in `testdata/`, and
check the layout fits the terminal at several sizes.

To release, commit and push to `main`, then:

```bash
GITHUB_TOKEN=$(gh auth token) make release VERSION=v0.2.0
```

This runs the tests, builds the binaries, packs each one as
`gridctl_<os>_<arch>.tar.gz`, and publishes them with `grm release` to a new
GitHub release, tagged from `main`. It stops first if there are uncommitted
changes, `main` isn't pushed, or the version is already released.

The code is small: `proc.go` runs and stops child processes,
`grid.go` polls the Grid and digests its log, `tunnel.go` builds the ssh
commands, the health check and the stuck-port cleanup, `sshconfig.go` reads
`~/.ssh/config`, `completion.go` does tab completion, `model.go` decides what
happens next, and `view.go` draws the screen. The UI uses
[Bubble Tea](https://github.com/charmbracelet/bubbletea) and
[Lip Gloss](https://github.com/charmbracelet/lipgloss).

## Limitations

- If the Grid itself exits, gridctl shows why and closes the tunnel, but
  doesn't restart the Grid on its own; press `g`.
- The events panel shows the latest lines that fit; there's no scrollback.
- It runs one standalone Grid, not a hub with separate nodes.
