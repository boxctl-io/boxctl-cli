# AGENTS.md

> **Archived.** The boxctl CLI is retired and this repository is read-only.
> Work on the command-line tool for boxctl.io happens in
> [cdalar/onctl](https://github.com/cdalar/onctl).

Guidance for coding agents (and humans) working in this repository.

## What this is

`boxctl` (repo name matches the binary, same convention as `onctl`) is
the command-line client for boxctl.io — a Cobra CLI that lets a user
manage their own Firecracker microVMs ("boxes") without the browser
dashboard. It's a thin HTTP client: all real logic (dispatching `onctl`,
tracking VM state, the terminal tunnel) lives in `boxctl-vms` (separate
repo, sibling directory `~/cdalar/boxctl-vms`, **not** part of this git
repository).

Structurally it mirrors the `onctl` CLI (sibling directory
`~/cdalar/onctl`, also not part of this repository) — same
Cobra-subcommands-in-`cmd/` shape — but where `onctl` drives cloud
provider SDKs directly, this drives `boxctl-vms`'s hosted REST API over
HTTPS instead.

## Companion repos

- `boxctl-vms` (Go, sibling repo) — the control plane this talks to via
  `internal/client`. Its README's "Personal API tokens (the `boxctl`
  CLI)" section is the authoritative description of the auth model this
  CLI relies on: a personal token (`boxctl login`) is resolved
  server-side to an owner prefix, and every `/api/vms*` request this CLI
  makes is scoped to that prefix by the server itself — this repo never
  computes or sees the prefix.
- `boxctl-web` (Next.js, sibling repo) — where a user creates/revokes
  their own personal tokens (`app/dashboard/tokens/`), and the browser
  dashboard equivalent of every command here.

A change to `boxctl-vms`'s `/api/vms*` request/response shape, or to its
terminal-ticket/WebSocket protocol, needs a matching change in
`internal/client/client.go` and/or `cmd/ssh.go` here.

## Build & run

```bash
go build -o boxctl .
go vet ./...
gofmt -l .
```

**What CI runs on every pull request** (`.github/workflows/`), all of
which must pass before a merge -- run them before you push:

```bash
gofmt -s -l .                           # build.yml fails on any diff from gofmt -s
go mod tidy && git diff --exit-code     # go.mod/go.sum must already be tidy
go vet ./...
go test -count=1 -race -shuffle=on ./...
golangci-lint run ./...                 # lint.yml: default linters -- errcheck, staticcheck, ...
govulncheck -test ./...                 # vuln.yml: go install golang.org/x/vuln/cmd/govulncheck@latest
```

`golangci-lint` is the one that catches people: an unchecked
`fmt.Fprintf` to a writer is an errcheck finding (write `_, _ =
fmt.Fprintf(...)` when there's nothing to do about the error), and a
deprecated API is a staticcheck one. `govulncheck` also fails on a
standard-library advisory, which no change here caused: the fix is a
`go` bump in `go.mod`, in a pull request of its own.

`make release-snapshot` runs `scripts/release-build.sh edge` locally
(unsigned, nothing published) to check every release target still
builds; the Build check runs it on every pull request too.

Tests are few -- this is a thin, mostly-I/O client -- and cover the
pure parts (`go test ./...`: `boxctl claude`'s file selection, tar
stream, settings filtering and shell quoting, reconnecting after a dropped connection (a fake
`ssh` on PATH), the herdr start script (a fake `herdr` on PATH),
`internal/client`'s messages for boxctl-vms's
409 `box_limit` / 503 `capacity` refusals). Otherwise rely on `go
vet`, `gofmt`, and manual verification (`go build -o boxctl . && ./boxctl
...`) for changes.

## Code layout

- `main.go` — entry point, just calls `cmd.Execute()`.
- `cmd/root.go` — the root Cobra command, `~/.boxctl/config.json`
  loading (`BOXCTL_TOKEN`, when set, replaces the saved token), and the
  "must be logged in" gate every command but
  `login`/`logout`/`version`/`help`/`completion` goes through.
- `cmd/login.go`/`loginbrowser.go`/`logout.go` — get/forget the personal
  token. On a terminal `login` is the browser flow of
  `docs/plans/browser-login.md` (`browserLogin`, tested against a fake
  server): `Client.StartLogin` with a loopback `redirect_uri` and
  `state`, the OS opener on the approval page, a `net/http` listener
  that accepts only the right `state` and redirects the browser to
  `<dashboard>/cli/login/done`, and `Client.PollLogin` to collect the
  token (also polled as a backstop). `--no-browser`, `SSH_CONNECTION`
  or no opener means no listener: the URL and code are printed and
  polling alone finishes it. A pasted token still works: `BOXCTL_TOKEN`
  when set, else piped stdin, else `--paste`'s hidden prompt
  (`readToken`, tested), and a server answering 404 on
  `/api/cli-login` (`client.ErrNoBrowserLogin`) falls back to that
  prompt. `root.go`'s `PersistentPreRunE` also lets `BOXCTL_TOKEN`
  override the saved token for every command, so with it set no login
  is needed; `login` then only saves it. The server side of the flow
  (boxctl-vms's `/api/cli-login*`, boxctl-web's `/cli/login` pages) is
  not built yet as of this entry.
- `cmd/ls.go`/`create.go`/`rm.go`/`pause.go`/`resume.go`/`keep.go`/`label.go` — thin wrappers
  around `internal/client`'s matching methods.
  `ls` lists only live boxes (`stateRank` 0: provisioning, running,
  stopping) unless `-a`, in JSON too, and says on stderr how many it
  left out. The filter is this CLI's -- the server always returns every
  box -- so anything that must find a paused box by name
  (`claude-plugin/bin/boxctl-claude`'s `box_state`) calls `ls -a`.
  Its RUN, PROJECT and PR columns (`runText`, `cmd/lsproject.go`'s
  `projectText`/`prText`) come from a box's labels and `run_status`
  alone: `ls` never connects to a box. Nor does it wait for GitHub:
  on a terminal, once the table is out, `cmd/lspr.go`'s `fillPRStates`
  runs `gh pr view --json state` per PR (4 at a time, 10s cap) and
  rewrites each PR cell in place -- "#96 merged" -- by cursor movement
  over the lines just printed (`prCellOf` records each cell's line and
  column from the plain, pre-colour row; the stderr note about hidden
  boxes is counted as a line). It stays as printed on a pipe, in JSON,
  for rows that scrolled off, or if the table would wrap. `-p` keeps this directory's
  project's boxes (`inProject`: labeled with its directory or GitHub
  repository; unlabeled, named `<agent>-<dir>[-<workspace>]`), `-l` filters
  by label on the server, and `-o wide` adds IP, PROVIDER, READY and
  BRANCH. `printBoxes` is the listing itself, shared with `claude ls`.
- `cmd/tui.go`, `tuiapp.go`, `tuiviews.go`, `tuiactions.go`, `tuirender.go`,
  `tuicreate.go`, `tuirepos.go`, `tuihome.go` — `tui` and `board`: two
  apps the way k9s shows a cluster (Bubble
  Tea, with Lip Gloss and Bubbles' textinput, textarea and spinner --
  the one place those are used). One tui, two sides: `tuiapp.go`'s
  `tuiApp` is all that differs between them: `boxesApp` (`boxctl tui`:
  `:boxes`, `:urls`, `:images`, `:sizes`, `:backups`, `c` on its home) and
  `boardApp` (`boxctl board`: `:backlog`, `:runs`, `:repos`) -- each its
  views (`findView`), home tiles, one-key `screens` and `listings`.
  `tuitop.go` is the split above both (`atTop`; bare `boxctl` starts
  there, `:home` and esc on a side's home go there) and `enter`, the one
  way to change sides: it keeps the side left in `stacks`, so ctrl-t (from
  anywhere) finds each as it was, and `openView` calls it, so a view of
  the other side at the `:` prompt just switches. The backlog's passes
  run once the board has been shown (`backlogOn`) until quit, whichever
  side; the boxes' header then says so on its last line. A session that
  never shows the board never runs them. Both sides list the boxes, so
  `:runs`' box keys work on the board. A new view goes into one side's
  lists. A goal prompt (`g`, `a`) is
  `promptText`, a textarea sized to the dialog so a long goal wraps
  onto the next line; enter submits it. Other prompts are one-line
  `prompt`s. `tuiviews.go` defines the resource views, each
  a table over one listing (`:boxes`, `:urls` from the boxes' `ingress`,
  `:images`, `:sizes`, `:backups`) with its columns, hotkeys and
  shift+letter sort keys; rows are recomputed from the model's data at
  every render, so a refresh never patches a table. `tuirepos.go` is
  `:repos`, the one view that isn't a boxctl-vms listing: the GitHub
  repositories gh's account can reach (`gh api user/repos`, newest
  push first, up to 5 pages of 100), enter running `boxctl claude
  --repo owner/name` as a child process the way `s` runs `boxctl ssh`
  (its stderr teed into a tail buffer so the flash can say why it
  failed), and `g` asking for a goal and running the same with
  `--task` -- that returns once Claude is started, so its stdout is
  teed too and `goalBoxName` reads the box off the `Box:` line for the
  flash. In that view `g` isn't "top" (home still is). The list is cached in `~/.boxctl/repos.json`: opening the
  view shows the cache at once and asks GitHub in the background only
  when it's over an hour old (`repoCacheMaxAge`), R always asks, and
  the view is `onDemand` so the 5s tick never does (`listRepos`, not
  `list`, is where that lives). `cmd/tuiprs.go` is `:prs`, a board view of one repository's open
  pull requests (`gh pr list`, on demand like `:repos`): the cwd's GitHub origin,
  `:prs owner/name`, or `p` on a repo in `:repos`; `g` runs `boxctl claude
  --repo R --pr N --task ...` on the PR's branch, `o` opens it. It has no
  one-key screen (`p` is pause in `:runs`). `tuihome.go` is the page the tui starts
  on (`pageHome`, always the bottom of the stack: `openView` puts a view
  on top of it, so esc from a view goes home, as does `:home`): a tile
  per view (the app's `tiles`: blurb, one-key switch, a live count from
  listings already loaded -- `Init` also lists the app's `listings` for it,
  never `:repos`, which asks GitHub), arrows/j/k/tab between tiles,
  enter to open. Tests that start on `:boxes` use `boxesTUI`, on
  `:backlog` `boardTUI`. `tui.go` is the
  model: a navigation stack of pages (a table, or a text page -- describe,
  json, logs, help), the listings (boxes every 5s plus the top view's
  resource), flashes. `tuiactions.go` is the keys: the `:` prompt
  (`findView`, `:q`, `:help`, `:create`, `:ssh`), `/` filter, modal
  dialogs (ctrl-d delete with rm's unfinished-goal warning from the list
  already loaded; `e` expose asks for a port; ctrl-d in `:urls`
  unexposes; `r` in `:backups` asks for a name, the backed-up box's by
  default, with an optional size after it, and runs `Client.Restore` --
  which polls with a spinner on stderr, so `tui`'s `RunE` first calls
  `client.QuietProgress`, the one thing in `internal/client` that exists
  for the tui), `0/1/2` for all/running/paused (k9s's namespace keys), the
  app's `screens` jumping straight to a view from any table (`b`/`u` for
  `:boxes`/`:urls` in the tui, `t`/`u`/`h` for `:backlog`/`:runs`/`:repos`
  on the board; each must stay free in every view of its app), and
  the box actions (`s` shell, `p`/`r`/`K`, `l` logs: `logsScript` over
  `Client.Exec` through `logFormatter`, so it needs no ssh key). Every
  action is the matching `Client` call the subcommand makes, and the
  boxes columns, order and the live/paused split are `ls`'s (`runText`,
  `projectText`, `prText`, `sizeLabel`, `age`, `stateRank`).
  `tuirender.go` draws it: header (info block, the view's hotkeys, the
  logo; hidden under 18 lines), the prompt line, one bordered box with a
  `Title(filter)[count]`, the crumbs line with the flash at its right;
  `k9s` holds the colours. A text page's lines are wrapped to the
  width at render time (`textLines`/`wrapLines`: continuations under a
  `Key:   value` line's value), and scrolling counts the wrapped lines,
  so a long backlog goal or note reads in full. A terminal is `boxctl ssh <name>` run as a
  child process through `tea.ExecProcess` -- in-process `runSSH` would
  leave its uncancellable stdin reader behind to eat the next keypress
  -- with `--api-url` passed on and its stderr captured for the flash.
  `a` (boxes, describe, `:runs`) opens the box's Claude session the same
  way: `boxctl claude --box <name>` as a child process
  (`claudeSessionArgs`), with `--project <boxctl.project label>` when the
  box holds a local directory -- so it works from any cwd -- and `--
  --continue` for a goal box, whose `claude -p` conversation that resumes
  once the run is over (while it runs, the runner's session is attached).
  A box without a `boxctl.run` label is refused: `claude --box` would copy
  the cwd onto it.
  Bare `boxctl` is the tui too (`runBareRoot`, as onctl does): on a
  terminal with a token; otherwise the help, so a pipe or a fresh
  install sees what it always did.
  `tui_test.go` drives the model with messages and keys against an
  `httptest` server (`tuiFlashFor` is a variable so the flash timers it
  runs don't wait). The plain, pre-k9s version is tagged `tui-plain`.
- `cmd/dashboard.go`, `dashboard.html` — `boxctl dashboard`: the tui's
  boxes app (boxes, URLs, images, sizes, backups; create, pause, resume,
  keep, expose/unexpose, delete with rm's unfinished-goal warning,
  restore, a goal run's log) as a web page. `dashboard.html` is embedded
  (`go:embed`), vanilla JS, no build step; xterm.js and its fit addon come
  from jsdelivr, pinned with SRI hashes. The page calls a small JSON API
  on the same server, which makes the `Client` calls the tui makes with
  the saved token -- the token never reaches the browser -- and computes
  `ls`'s columns (`runText`, `projectText`, `prText`, `describeBox`) so
  the page doesn't know label conventions (`dashboardBox`). A terminal is
  `/ws/terminal/{name}[?session=N]` proxied message for message
  (`relayWS`) to the box's, the ticket minted here; the page speaks
  ssh.go's resize protocol itself. The gate (`ServeHTTP`): 127.0.0.1
  only, a random secret in the opened link (`?k=`) traded for a
  SameSite=Strict HttpOnly cookie, Host must be the loopback address
  (DNS rebinding) and any Origin the page's own. Keep every route behind
  it. `claude --box` sessions and the board's views aren't in it.
- `cmd/create.go` — `create -a <script>` blocks until the server's
  `onctl create -a` finishes, so meanwhile `applyLogTail` polls the
  script's log (`~/.onctl/applyNN/output-<script>.log`, where onctl's
  `CopyAndRunRemoteFile` redirects it) over `Client.Exec` every 2s and
  prints the new bytes. If onctl ever moves that log, update the path here.
- `cmd/all.go` — `forEachBox`, behind `rm all`/`pause all`/`resume all`
  (like `onctl destroy all`): lists the caller's boxes, filters by state
  (`pause` → running, `resume` → paused, `rm` → every box, after one
  confirmation unless `--force`), runs the action concurrently, prints a
  ✔/✘ line per box, and fails if any box failed.
- `cmd/rm.go` — besides its own confirmation, `rm` (and `rm all`) asks a
  second one (`confirmUnfinished`) for a `--task` run that isn't done:
  `boxctl.run=<an unattended kind>` (`unattendedBox`) and a `run_status`
  that isn't `done` -- running,
  failed, never reported (`?`) or unparseable all count, since the box may
  hold work nobody has fetched (`filterUnfinished` is the tested
  selection). It reads the one `List` call's `run_status`, never the box.
  Done runs and boxes that aren't unattended runs (no status to check) go
  through on the usual single confirmation; `--force` skips both, and a
  failed `List` only warns.
- `cmd/ssh.go` — the one non-trivial command: mints a terminal ticket,
  dials the same `/ws/terminal/{id}` WebSocket the browser's xterm.js
  terminal uses, puts the local tty in raw mode
  (`golang.org/x/term`), and relays bytes both ways. Resize is a
  `0x01`-prefixed JSON message on the same stream (mirrors
  `boxctl-vms`'s `internal/ptyrelay.ResizeMarker` exactly) — sent once at
  connect and again whenever a 1s poll of the local terminal size
  changes. Polling instead of a `SIGWINCH` handler is deliberate: that
  signal doesn't exist on Windows, and the release
  (`scripts/release-build.sh`) builds for it. `--session N` (1-5) adds `persist=1&session=N` to the
  WebSocket URL (`terminalWSURL`): boxctl-vms then attaches to (or
  starts) that persistent tmux shell on the box, which shell 1 the
  dashboard's terminal also uses, instead of a shell of its own. The box's
  tmux has no detach key, so `sshEscape` gives every terminal ssh's
  `Enter ~ .` disconnect (tested). `ssh <name> -- command [args...]`
  bypasses all of that: it joins the words after `--` and runs them via
  `Client.Exec` (the same no-pty endpoint `exec` uses), relaying
  stdout/stderr and exiting with the remote exit code. `-T` is checked by
  `client.ValidateExecTimeout` (whole seconds, 1s..5m: boxctl-vms silently
  swaps a larger value for its 30s default), for `exec` before it creates a
  box; `Client.Exec` passes the server's timeout message through (adding what
  was asked for if the limits differ).
  `cmd/sshdetach.go`: `--detach -- cmd` starts `run.sh` under nohup/setsid in
  `~/.boxctl/detached/<id>/` (log, `pid` = pid + start time + boot id,
  `status` = exit code; the command runs under the login shell, else sh;
  fails if no pid appears; keeps the last 20 runs) and `--wait [id]
  [--follow]` polls that run (`latest` by default) with short `Exec` calls.
  A wrapper gone without a `status` is `lost` (exit 251); the wait itself
  failing is 250; a failed poll is retried (`client.IsTransient`) with
  backoff for 5m. The followed log travels base64 so it is byte-exact.
  `--detach --idle-ttl` exists because a detached command isn't "use" for
  the idle reaper. Tested by running the scripts for real behind a fake exec
  endpoint.
- `cmd/cp.go` — `cp` and `claude evidence`. `cp` is scp only (sftp
  protocol; no rsync: macOS's openrsync rejects `-s`/`--info`), run with
  `boxSSH`'s options (`sshOpts`) -- never over `Client.Exec`, which has a
  timeout and truncates. `scpArgs` builds the vector: `--` before the
  paths, and `localArg` puts `./` before a local path starting with `-` or
  with a colon before any `/`. `parseCp`/`splitBoxPath` pick the `box:path`
  side (a `/` or `\` before the first `:`, or a Windows drive, is local).
  `connectCpBox` wraps `connectClaudeBox` with cp's own error wording
  (it installs boxctl's key on the box). `evidence` tars
  `/root/evidence` over ssh (no symlink following) into `extractTar`, a
  fresh dir beside the destination, then renames it into place; symlinks
  are skipped. Tests: `scpArgs`/parser/`fetchEvidence` with a fake `ssh`,
  and `cp_sshd_test.go` against a throwaway localhost `sshd` (skipped
  without it).
- `cmd/tuimarkdown.go` — `markdownLines`: a small Markdown renderer (headings, bullets, code, inline spans, links) used for `:prs`' describe page's PR body.
- `cmd/portforward.go` — `port-forward`: a local listener per port spec,
  one `Client.DialPort` WebSocket (`GET /api/vms/{id}/port/{port}`,
  bearer token on the upgrade) per accepted TCP connection, raw bytes
  in binary messages. A far-end close reason (the agent's dial error) is
  printed per connection; the forward itself keeps running.
- `cmd/expose.go` — `expose <name> [port]` / `unexpose <name>
  <port|all>`: public HTTPS URLs for a box's ports, over
  `Client.Expose`/`ListIngress`/`Unexpose` (`/api/vms/{id}/ingress`).
  Unlike `port-forward` no traffic passes through this CLI -- it only
  asks the server and prints the URL the server assigned. The URL line
  goes to stdout by itself and the explanatory note to stderr, so the
  command stays usable in `$(...)`; keep it that way. The server's
  `status` (`pending`/`active`/`paused`) drives the note, and an unknown
  status is treated as "not yet" rather than an error, so a newer server
  doesn't break an older CLI. `expose ls` lists every box's URLs from the
  `ingress` field of the one `List` call (what the dashboard's Public
  URLs tab does), not a request per box. A box named `ls` is shadowed by
  that subcommand. `--basic-auth-user` sets/changes a URL's credentials
  (password from `BOXCTL_EXPOSE_PASSWORD`, `--basic-auth-password-stdin`,
  else a hidden prompt -- never a flag value), `--no-basic-auth` removes
  them, neither leaves them (`ExposeOptions.BasicAuthUser` nil/""/set).
- `cmd/sshproxy.go` — `ssh-proxy <name> [port]`: stdin/stdout relayed
  to a box port (22 by default) over the same `Client.DialPort` tunnel as
  `port-forward`, for ssh's `ProxyCommand` -- real ssh to a box with
  nothing listening locally. Resumes a paused box first.
- `claude`'s progress output looks like `create`'s -- a spinner and ✔ lines --
  through `cmd/ui.go`'s `say`/`sayDone`/`sayNote`/`sayWarn`, which print above the
  live spinner (or on stderr without one); uploads feed the spinner's text
  instead of drawing a bar. New steps use those, not bare `Fprintf(os.Stderr, ...)`.
- `cmd/claude.go`, `cmd/claudecopy.go` — `claude`: Claude Code run *on* a
  box (boxctl-vms's `docs/plans/claude-on-the-box.md`). By default a run
  is ephemeral (`cmd/claudeephemeral.go`): a new `<dir>-<slug>-<id>`
  box (`cmd/boxname.go`'s `boxName`, also behind `--repo` and a nameless
  `create`: the slug from `--prompt`/`--task` or an adjective-noun pair
  -- the dashboard's word lists, `boxctl-web`'s `lib/nameGenerator.ts` --
  a fresh id while the name is taken, branch `boxctl/<slug>-<id>`), and `claudeTarget.end` fetches its work as `box/*` (`fetchBox`)
  and deletes it -- keeping it if that fetch fails. In either mode a
  git repository with an origin is cloned on the box (`cloneProject`:
  default branch, then the generated name's branch, or `boxctl/<box name
  less the agent's>` for `--keep`), not
  copied; the tar copy below is for everything else.
  `checkCopy` vets that copy before a box is made (or, for `--keep`,
  before an existing box gets it): over 1 GB is refused, and a
  directory that isn't a git repository at all is refused at once,
  before it's walked, unless `--force` -- run from a folder of
  repositories, it would otherwise upload all of them, and just sizing
  one takes long enough to look hung. `--keep` (implied by
  `--box`/`--detach`/`--workspace`, see `ephemeralRun`) creates or
  resumes `claude-<dir>`, authorizes `~/.boxctl/claude/id_ed25519` (the
  plugin's key) over `Exec`, then does everything else over real ssh via
  `ssh-proxy` with a ControlMaster: a one-time gzipped tar of the project
  to the same absolute path (`git ls-files --cached --others
  --exclude-standard` plus `.git`, so git's own ignore rules -- never
  translate them), the user-level Claude config (settings.json minus
  keys that point at this machine), the Claude Code install, and `tmux
  new-session -A` (or herdr, below) running `claude`. It never syncs: once the project is
  on the box, the box's copy is the one Claude works on.
  `cmd/claudeimports.go`: `copyClaudeConfig` also sends the files `~/.claude/CLAUDE.md`
  imports with `@path` (`importedConfigFiles`: relative to the importing file,
  `~/`, 5 levels, loops ignored, code spans/blocks skipped), only regular files
  under `~/.claude` and never an excluded path; others warn.
  `cmd/claudegithub.go` is its GitHub side: `--github store` (the
  default) logs a token into the box's gh (`gh auth login --with-token`,
  then `gh auth setup-git`) before the project goes there, so a private
  clone works -- `BOXCTL_GITHUB_TOKEN` if set, else `gh auth token`
  here. A session run only warns when neither is there; goal mode reads
  the token before it makes a box and fails. `--github off` stores
  nothing. The earlier `forward` mode (a token server on a local Unix
  socket, forwarded by the attach's ssh, answered per request) is gone;
  the claude-agent image's `git-credential-boxctl` helper and `gh`
  wrapper in boxctl-vms only served it and can go too. The attach still
  uses a connection of its own (`ControlPath=none`, which must come before
  the shared ControlPath since ssh takes an option's first value) so its
  shorter keepalive applies to it.
  `cmd/claudegit.go` is `claude fetch`/`push`: the box as a git remote
  named `box` (`root@<box>.box:<dir>`, so the README's `Host *.box`
  ssh config reaches it too) with `GIT_SSH_COMMAND` set to boxctl's ssh.
  `fetch` first runs `wipSnapshotScript` on the box -- `git add -A` into a
  throwaway index, `commit-tree` onto HEAD, `refs/boxctl/wip` -- then one
  `fetch --prune` with the heads and wip refspecs together (separately,
  prune would delete `box/wip` every time). `push` relies on
  `receive.denyCurrentBranch=updateInstead` on the box. `openClaudeBox`
  is the shared start of all three: box, TTL, key, ssh, and the project
  check -- `/root/.boxctl/project` on the box records which directory it
  holds, so `--box` from another project is refused.
  `--handoff <session-id>` (the plugin's `/boxctl:handoff`, which must
  start its command with `boxctl` so `route-bash` keeps it local -- hence
  `--project`) copies `~/.claude/projects/<key>/<id>.jsonl` (and the
  session's directory, if any) into the box's same key and starts
  `claude --resume <id>`. The key is Claude Code's: the project path with
  every non-alphanumeric character turned into `-` (`claudeProjectKey`);
  it only matches because the project has the same absolute path on the
  box. The transcript is found before any box is touched.
  `cmd/claudesession.go`: a `workspace` is the main checkout or a
  `--workspace` worktree (`<dir>@<name>`, session `claude-<name>`). Claude's
  credentials (`cmd/claudeauth.go`: a `claude setup-token` token in the
  Keychain) go to the box over ssh stdin into `/run/boxctl/<session>.env`
  (tmpfs), which the session's command sources and deletes -- never
  argv, never disk.
  `cmd/mux.go` is what keeps that session alive on the box between
  attaches: the `multiplexer` interface (start-or-attach, detached
  start, running check, listing for `claude ls`, install), `herdrMux`
  and `tmuxMux` (`--mux`, `BOXCTL_MUX`, else `boxAgent.mux`: herdr), read from
  the `mux` global that `boxAgent.runs` sets. tmux: one session per
  `workspace`, always `tmux ... -t =<name>` -- a bare `-t claude`
  prefix-matches `claude-auth`. herdr (verified against 0.9.5, which
  `go test` drives with a fake `herdr` on PATH): one headless server per
  box (its default session), one workspace per `workspace` labeled
  with its name, the command typed into the workspace's shell from a
  file in `/run/boxctl` (a typed line is capped by the tty); "running" is
  "a workspace with that label exists", since a pane's exit closes its
  workspace; `herdr status` exits 0 without a server, so `workspace
  list` is the probe. `herdrMux.setup` puts `onboarding = false` at the top of the
  box's `~/.config/herdr/config.toml` (unless it already sets
  `onboarding`): otherwise every attach opens on herdr's welcome and
  integrations picker. `boxAgent.setupScript` also adds the agent's
  directory to `~/.bashrc`'s PATH, so `claude` works in a pane's shell. A server started afresh restores its last layout
  as plain shells, so the start closes those before making the
  session's workspace. An attached client doesn't end when its workspace
  does -- it opens a plain shell one -- so an ephemeral run's pane runs
  `herdr server stop` after the agent, which is what makes the attach
  return. `mux.start` records the choice in `/root/.boxctl/mux`, which
  `projectCheckScript` reports with the project status, and `useBoxMux`
  takes it unless `--mux` was given (then a session running in the other
  one is refused). A box with no record defaulting to herdr is probed
  for a running tmux session first (boxes from before herdr was
  `claude`'s default), and attached in tmux if there is one. `runRepo` with an existing `--box` doesn't read it:
  the flag or its default decides there. Adding a multiplexer is another
  `multiplexer` in `mux.go` plus `muxNamed`.
  A box that outlives the run (`--keep`/`--box`/`--detach`/`--workspace`,
  i.e. `!claudeTarget.ephemeral`) sets `workspace.shellAfter`: the
  session's command runs the agent without `exec` and ends in `exec
  bash`, so quitting the agent (Ctrl+D twice) leaves a shell in the
  session to run `claude --continue` in, not an ended session. Ephemeral
  runs keep `exec`: `claudeTarget.end` fetches and deletes on the session
  ending.
- `cmd/claudegoal.go` — `claude --repo owner/name [--task "..."]` and
  `claude logs <box>`: a new box, the repo cloned (default branch) onto
  `boxctl/<slug>-<id>`, no local copy. Without `--task` (and without
  `--keep`/`--box`/`--detach`) the box is ephemeral, but with no checkout
  here to fetch into, `claudeTarget.end` deletes it only when
  `repoWorkPushed` finds Claude quit and nothing only on the box:
  `unpushedScript` checks for uncommitted or stashed changes and commits
  not on a `refs/remotes/origin/*` ref, without asking GitHub (no
  credentials once you've detached). That's why `cloneScript` maps every
  branch in `remote.origin.fetch` -- a `--single-branch` clone's push of
  a new branch leaves no remote-tracking ref otherwise. A PR is not
  required: a pushed branch is enough. With `--task`, a detached
  session (`mux.start`) runs a generated `run.sh` (`claude -p`, stream-json, in
  `/root/.boxctl/goals/<id>/`, `latest` symlinked) that records
  `status.json` (running/done/failed, pr_url) -- on the box, because
  boxctl-vms has no per-box metadata API; move it there if one appears.
  The runner's `status()` also hands `status.json` to the image's
  `boxctl-status`, which sends it over the box's vsock device to the
  control plane (boxctl-vms's `docs/plans/run-status.md`), where it's
  the box's `run_status`: `claude ls`, `claude status [--wait]` and
  `boxctl ls` read that, running or paused, and never the file
  (`cmd/claudegoalstatus.go`); `claude logs` reads the file. A box from
  an image without `boxctl-status` shows its status as `?`. Every box
  `claude` creates is labeled (`runLabels` for `--repo`/`--task`:
  `boxctl.run=repo` for an attended run, else the run's kind --
  `code`, or `change` with `--pr`; a backlog run's box gets its own kind
  (`ci_fix`, `conflict_fix`, ...) and `boxctl.backlog` from
  `backlog.StartOptions` -- with `.repo`, `.branch`, `.issue`, `.agent`;
  `sessionLabels` for the rest: `boxctl.run=session` for an ephemeral
  run's, `box` for the project's own, with `boxctl.project`, the local
  directory it holds), and `boxctl label` labels one from before.
  `runs.go`'s `runKind` reads a box's run kind back: the label itself
  for an unattended run, `interactive` for `session`/`box`/`repo`. `claude
  ls` is the WORKSPACE rows of the project's box (the one box it connects
  to, and only running) above `printBoxes` of the project's boxes
  (`inProject`) plus every unattended run's, whatever the cwd -- a task needs
  no local checkout to start from. Neither `ls` nor `logs` pauses or
  deletes a box: an unattended run's box's `boxctl.pause-when-done=10m` label
  (`goalPauseWhenDone`) has boxctl-vms's idle reaper pause it once its
  `run_status` is done/failed and it's gone 10 minutes unused.
  Only an `https://github.com/` `pr_url` is shown: the box wrote it.
  `--issue N` (`issueGoal`) is a task that only names the repository's
  issue number: Claude reads it itself with `gh issue view` on the box
  (so it needs the stored token), and the PR body must say `Closes #N`.
  One repository; `--task` text is appended as extra instructions; the
  box/branch slug is `issue-N`.
  `--task "..."` must be at least three words (`checkTaskText`, skipped
  for the backlog's runs): `--task` named a worktree before `--workspace`
  did, and an old-habit `--task auth` mustn't start an unattended run.
  An unattended run refuses `--github off` (it has to push and open a PR without
  you) and checks everything, token included, before creating a box. What
  can only fail after that -- the clone of a mistyped `--repo`, the harness,
  the install -- deletes a box this run created (`connectClaudeBox`'s
  `created`), since nothing of the user's is on it yet and a box with no
  run never reports the `run_status` the reaper waits for; a `--box` that
  already existed is only closed. `--task`
  without `--repo` takes the cwd's GitHub origin. The runner's `IS_SANDBOX=1`
  is verified against Claude Code 2.1.303: as root it refuses
  `--dangerously-skip-permissions` unless that variable is exactly the
  string `1` (not `true`/`yes`), so keep it that way. Whether the
  harness's deny rules still hold under the flag is not verified.
- `cmd/claudepr.go` — `claude --repo R --pr N [--task ...]`: a run on
  an open pull request's branch instead of a new one (the follow-up
  `:backlog` starts for a CI or conflict fix). `prBranch` asks GitHub for
  the head branch before any box and refuses a closed PR or a fork's
  branch; `cloneBranchScript` clones it and fetches every branch (so
  `origin/<default>` is there to merge); `prGoalPrompt` says push to it,
  never force-push, open no new PR. The runner is unchanged: its `gh pr
  list --head` finds the existing PR, so a task still ends `done`.
- `internal/backlog/`, `cmd/backlog.go`, `cmd/backlogdispatch.go`,
  `cmd/tuibacklog.go`, `cmd/runs.go`, `cmd/tuiruns.go` — `boxctl backlog`
  and `boxctl board`'s `:backlog` (the tasks), `:runs` (every run of every
  backlog task, going and ended) and `boxctl runs` (those, plus every
  other run -- unattended or interactive -- from its box's labels and
  `run_status`, `allRuns`): the boxctl-orchestrator design
  (boxctl-orchestrator's `docs/designs/boxctl_orchestrator.md`) built into
  the CLI on top of unattended runs, instead of its own runner, SQLite and
  harness. It was `boxctl queue`/`:queue` until the split; there is no
  alias. `internal/backlog` is the state (`~/.boxctl/backlog.json`, one item per line
  (`encode`), written only through `Update`, which holds `backlog.json.lock`; its `version` is `backlog.Version`, which a new field of `Backlog`/`Item`/`Run` must bump -- `TestVersionPinsFields` fails until it does -- since a boxctl finding a newer version refuses the file instead of saving it without the fields it doesn't know) and `Decide`, the
  pure engine: one pass's observations (every box's `run_status` from one
  `List`, each PR from one GraphQL query) in, state changes made and
  actions out -- tested as tables, keep it free of I/O. The
  `queued` item state and the `q<id>-` box names kept their old words.
  `backlogdispatch.go` is
  the I/O: a run is started in-process, as onctl's is
  (`backlog.StartOptions`, `run.StartUnattended` on box
  `q<id>-<kind>-<n>`), with boxctl's part in `backlogStart`: the item's
  harness (`pickHarness`) and model (`resolveModel`), never `boxctl
  claude`'s flag globals, since two runs can start at once. What it says
  goes to `~/.boxctl/backlog/logs/`, and `launching` is what
  keeps a pass from calling a run still being set up lost. A refusal
  (`isRefusal` matches `internal/client`'s `refusalMessage` text) drops
  the run uncharged and backs off. The passes run in `boxctl board` every
  `backlogPassEvery` (once the board has been shown) or in `boxctl backlog dispatch`;
  `Backlog.Claim` keeps it to one loop. A merge here (`backlog merge`,
  the board's `m`) marks the item done itself (`markBacklogMerged`) instead
  of waiting for a pass to see the PR merged, and a tui key's pass asked
  for while one is running follows it at once (`backlogPassAgain`), not
  30s later. Follow-up prompts are `backlog.GoalFor`. A kill (ctrl-d in
  `:runs`) is `backlog.Kill` under `Update` first -- outcome `killed`,
  charged like a failure, the item needs-you, any pull request the box
  reported linked as a pass would -- and only then
  `Client.Destroy`: the other order lets a pass see the box gone while
  the run is current, call it lost and relaunch it. `Decide` deletes a
  killed run's box on every pass while it's listed, so a failed delete
  is retried. `runs.go`'s `backlogRuns` are the rows of both `boxctl runs`
  and `:runs` (going first, then newest; a run going with no box is
  `starting` before `Launched`, `gone` after); `page.item` scopes `:runs`
  to one item (enter on it in `:backlog`). In `:runs`, `s`/`a`/`l` and `p`/`r`
  (pause/resume, `pauseBox`/`resumeBox`, as in `:boxes`) work on any
  run whose box is listed, ended ones included. `:backlog`'s
  `a` asks for the repository from a list (`backlogRepoChoices`: the current
  item's, the queued ones, then `:repos`' cache, loaded through
  `listRepos`): a prompt with `tuiDialog.choices` shows the matches under
  its input (`matches`: prefix, then name-after-owner prefix, then
  substring), up/down selects, tab completes, and enter takes the
  selection unless an owner/name was typed (`tuiDialog.value`).
  `:backlog`'s and `:runs`' `L` sets the slot limit (`backlog limit`'s
  `setBacklogLimits`): `3` for runs at once in all, `3 2` for per
  repository too (`parseBacklogLimit`).
  `:backlog`'s `c` (also `:runs`', on the run's item, box or not; and
  `backlog change`) is `backlog.RequestChange`:
  your text goes in `Item.Change`, and `react` turns it into a `change`
  run on the PR's branch ahead of any CI or conflict fix. The launch moves
  it to that run's `Ask`; a failed or lost run puts it back. A request gets
  `Budget` failed runs (counted from `Item.Asked`, so asking again starts
  afresh); `retry` adds one.
  `:backlog` lists items newest first (creation time) so a row never
  moves when its state changes; `1`/`2`/`3` there pick newest/oldest/
  dispatch order (`backlogOrdered`). Dispatch itself always uses
  `Backlog.Sorted`.
  `:backlog`'s `o` is `cmd/prtab.go`'s `openPR`: on a Mac with Chrome
  running, an AppleScript loads the PR into the one tab it used last
  (its Chrome id in `~/.boxctl/pr-tab`, reused only while still on
  github.com) instead of a new tab; otherwise `gh pr view --web`.
- `cmd/imagepick.go` — the image of a new agent box: `--image`, else the
  stack (`stacks`, `stackOfFiles`) matched against `/api/images`
  (`pickImage`), else `claude-agent`; `sayNote` prints which and why.
  `runRepo` (every `--repo`/`--task`/`--issue` run) passes no local
  directory to `connectClaudeBox`, so it picks through `runImage` and
  hands the result over in `newBoxImage`: the cwd's project when there is
  no `--repo`, else the first repository's root files from GitHub's
  contents API (`repoRootFiles`, 5s, the run's token; errors mean the
  default).
- `cmd/claudeharness.go` — `claude --harness <dir|name>`: rules for the
  box's Claude that don't touch the local `~/.claude`. `CLAUDE.md` and
  `managed-settings.json` go to `/etc/claude-code/` (managed memory and
  managed settings, which user/project settings can't override);
  `agents/skills/commands` overlay `~/.claude`. Loaded and validated in
  `prepareHarness` before any box exists; applied by `applyHarness` in
  both the normal and `--repo/--task` paths, and a failure there aborts
  (unlike the plain config copy, which only warns). It runs right after
  `copyClaudeConfig`, never in parallel with it: both untar into
  `~/.claude`, and the harness's `commands/` etc. must win. Claude is root
  on the box, so this is a guardrail, not a boundary. Which harness:
  `--harness none`, an explicit one, `~/.boxctl/harness/default`, or for
  an unattended run (`--task`/`--issue`) `pr-only`, by name. A name
  (`resolveHarness`) is a path if one exists, else `name[@ref]`: without a
  ref yours under `~/.boxctl/harness` wins, else it's that top-level
  directory of the public harness repository (`cmd/harnessremote.go`:
  `boxctl-io/harnesses`, or `BOXCTL_HARNESS_REPO`/`harness_repo`). There is
  no copy in the binary. `fetchHarnessRepo` asks GitHub which commit the
  ref (`main`) is at and downloads the tarball only for a commit not in
  `~/.boxctl/harness-cache/<owner>/<repo>/<sha>`; when GitHub can't be
  asked it uses the commit the ref was last at (`refs/<ref>`), with a
  warning, and with nothing cached an unattended run fails rather than run
  without pr-only. `harness.label` names the commit. Tests point
  `githubAPIBase`/`githubCodeloadBase` at `newFakeGitHub`; none may reach
  GitHub. A harness with only a `model.json` (`!harness.rules()`) never
  replaces an unattended run's rules: `withRules` loads pr-only in its place
  with its model (`harness.modelFrom` names where that came from).
  `cmd/tuiharness.go` is the tui's picker (`askHarness`), asked before the
  goal in `:backlog`'s and `:repos`' `a` and `:repos`' and `:prs`' `g`: choices from
  `harnessChoices` (yours, then the repository's main), the default first
  so enter keeps it and passes no `--harness`; a typed `name@ref` is taken
  as typed (`tuiDialog.typed`). A backlog item keeps it in `Item.Harness`
  and every run of it gets `--harness` (`backlog add --harness` too).
- `cmd/harnesses.go` — the harness catalog: `boxctl harness ls` and the
  board's `:harnesses` list every directory under `~/.boxctl/harness` (yours),
  then the harness repository's main (`harnessesIn`; a name of yours
  shadows it; an unreachable repository leaves only its own out), derived from disk the way boxctl-images derives its
  catalog from each `images/<name>/image.json`. A harness describes itself
  in an optional `harness.json` (`label`, `description`; never copied to
  the box), else the description is its CLAUDE.md's first line; a directory
  `loadHarness` rejects lists as unusable. The tui's view is the `harnesscat`
  resource (`m.catalog`); `harnesses`/`m.harnesses` are the picker's names. `harness` is in
  `commandsWithoutLogin`: it only reads local files.
- `cmd/claudemodel.go` — `claude --model/--effort`: passed to claude on
  the box as its own `--model`/`--effort` flags (`modelChoice.args`,
  prepended to the passthrough args: the goal runner's `claude -p` line
  and an attached session's `commandLine` alike; Claude Code 2.1.322's
  `--effort` takes low/medium/high/xhigh/max). `resolveModel`'s order: a
  `-- --model`/`--effort` passthrough, the flags, the harness's
  `model.json` (`loadHarnessModel`, never copied to the box),
  `BOXCTL_CLAUDE_MODEL`/`_EFFORT`, `config.Config`'s
  `claude_model`/`claude_effort`; nothing passed leaves the box's
  settings in charge (`boxModelSettings`: the harness's
  managed-settings.json, then the copied settings.json -- what
  `describe` names). `chooseModel` runs before any box (bad effort or a
  control character refused, an empty passthrough value dropped) and
  sets `runModel`; `announceModel` prints the choice only once a new
  session is known to start (`startSession`'s reattach warning names
  `--model`/`--effort` instead). `withModelLabels` adds it to a new
  box's labels and `relabelModel` to an existing one's when a new
  session starts there -- not to a box this run created
  (`claudeTarget.created`) -- (`boxctl.model`, `boxctl.effort`); `modelText` reads them for `claude ls`'s MODEL
  column (`printBoxes`'s `model` argument; `boxctl ls` has none) and
  `claude status`'s Model line. `boxAgent.runs` resets `runModel`.
- `cmd/agent.go` — a `boxAgent` is what is Claude's own in a run (name
  -- also the box prefix and the session's name -- binary, install dir,
  installer, how a first prompt is passed); everything else in
  `claude*.go` reads the running command's agent from the `agent`
  global, which the command's `RunE` sets through `boxAgent.runs`.
  `openSession` and `startSession` are the start and end of a run. A
  second agent would be another `boxAgent` and a command binding the
  same flags (`boxAgent.addFlags`, `lsCmd`/`fetchCmd`/`pushCmd`).
- `cmd/backups.go`/`restore.go` — `backups` (GET /api/backups), `backups rm <backup>...` (DELETE /api/backups/{id}; also ctrl-d in the tui's `:backups`) and
  `restore <backup> [--name] [--size]` (POST
  /api/backups/{id}/restore, then the same import poll as `import`).
  `<backup>` is a backup id or a box name, meaning that box's newest
  backup (`findBackup`). The paused-vs-fresh-boot difference `--size`
  makes is the server's (`boxctl-vms`'s `handleRestoreBackup`).
- `cmd/sizes.go` — `sizes` (GET /api/sizes), plus `sizeLabel` for
  `ls`'s SIZE column and `completeSize` for `create`/`exec`'s
  `--size`. The size names are the server's; this CLI never hard-codes
  them, so a new preset needs no CLI change.
- `examples/openai-agents/` — its own Go module (so the OpenAI SDK
  never becomes a CLI dependency; it imports `internal/client` through
  a `replace` to the repo root): an OpenAI Agents API session whose
  self-hosted environment is a box running `codex exec-server`. The
  environment key goes in over the terminal, never a command line, and
  the executor runs as a transient systemd unit -- a backgrounded shell
  job held `exec`'s SSH channel open until it timed out.
- `cmd/complete.go` — `completeBoxName`, the `ValidArgsFunction` behind
  box-name tab completion on every `<name>` command (`ssh`/`rm`/`pause`/
  `resume`/`download`; `completeBoxNameOrAll` also offers `all` for
  `rm`/`pause`/`resume`): a `List` call with a short timeout, failing
  silently to no suggestions. Cobra's hidden `__complete` commands are in
  `commandsWithoutLogin`, and that gate checks the whole command path so
  `completion bash` works before login -- `boxctl-web`'s `get.sh`
  (`get-edge.sh` runs it with `BOXCTL_VERSION=edge`) runs it on the
  freshly installed binary to install
  completion for the user's shell, and register the same completion for
  `bx`, the short-name link it adds beside the binary (`BOXCTL_NO_BX=1`
  skips it). The binary never looks at the name it was run as, so keep
  it that way or `bx` breaks.
- `internal/client/client.go` — the HTTP client: `List`/`Create`/
  `Destroy`/`Pause`/`Resume`/`MintTerminalTicket`, all bearer-token
  authenticated with the personal token from config.
- `internal/config/config.go` — `~/.boxctl/config.json` (mode `0600`)
  read/write/clear.

## Releases

- `scripts/release-build.sh vX.Y.Z | edge` — builds every target
  (linux, darwin, windows; amd64, arm64) into `dist/`:
  `boxctl-<os>-<arch>.tar.gz` (zip for Windows) with LICENSE, README.md
  and the binary, and `checksums.txt`; the version is `v<tag>-<commit>`,
  or for edge the next patch after the latest tag, plus `-edge`. The
  install script depends on those names; the same script as onctl's.
- `.github/workflows/release.yml` — tagged (`v*`) releases: the script,
  then `checksums.txt` GPG-signed (`GPG_PRIVATE_KEY`, the only secret)
  and the release created with generated notes, on a GitHub-hosted
  runner. macOS ships unsigned; there's no Homebrew cask.
- `.github/workflows/edge.yml` — unsigned rolling `edge` prerelease from
  every push to `main`, built by the same script on a GitHub-hosted
  runner and updated in place; its upload globs list the archive types,
  so a new archive format there needs a new glob.

- `.github/dependabot.yml` + `.github/workflows/dependabot-automerge.yml`
  — daily Go-module and Actions bumps; patch/minor ones get GitHub
  auto-merge (merge commit), which waits for `main`'s required checks
  (Build (stable), Lint, Vuln — a repo branch-protection setting, not in
  this repo's files). Majors stay open for review.

## Conventions

- Standard library plus `spf13/cobra`, `gorilla/websocket`, and
  `golang.org/x/term` — this is a CLI with real terminal/websocket needs,
  unlike `boxctl-vms`'s server-side "don't add dependencies" stance;
  still, don't add a new one without a clear reason.
- Every subcommand's `RunE` should return an error (not `log.Fatal`/
  `os.Exit`) so `main.go`'s single error-printing path stays the only
  place that decides the process exit code.
- `dashboardURL` (`cmd/root.go`) is the one hardcoded reference to
  boxctl.io's own domain; if that ever moves, it's the only place to
  change (besides `config.DefaultAPIURL`, which points at the API host,
  not the dashboard).

## Workflow

- Don't ask whether to open a pull request. When you consider a task
  finished, branch off `main` (if needed), commit, push, and open the PR
  yourself.
- Once the PR's checks are green, merge it yourself -- unless it's a
  design or documentation change, which the maintainer needs to review
  first. Leave those open.

## Claude Code plugin (`claude-plugin/`)

Bash + `jq`, no Go: a `PreToolUse` hook (`hooks/route-bash`) rewrites
Bash commands into `bin/boxctl-claude run` (shells out to
`boxctl ssh <box> -- ...`) or, in exec mode, `bin/boxctl-claude exec`
(`boxctl exec`, unpacking its JSON). A `SessionEnd` hook destroys
session-mode boxes, and a `SessionStart` hook implements the `autostart`
option (`userConfig` in `plugin.json`, read as
`CLAUDE_PLUGIN_OPTION_AUTOSTART`/`_SIZE`/`_IMAGE`) -- it must never fail
a session, only fall back to local bash and say so.
Workspaces (`sync`/`copy`/`git`) move files with `rsync` over `ssh`
through a background `boxctl port-forward <box> :22`; the exec endpoint
has no stdin or upload to carry them. Two traps, both hit while building
it: macOS's `rsync` is openrsync, which ignores `--filter=':- .gitignore'`
for `--delete` -- a sync back deleted the local `node_modules` -- so
`ignore_rules` translates `.gitignore` files into explicit rules instead
(test any change with openrsync, not Homebrew's rsync); and the plugin's
`ssh` runs with `-F /dev/null`, since macOS's default config sends `LC_*`
and the box has no locales for it. It depends only on those commands' documented
behavior (no stdin, 5-minute cap, exit code passthrough, and the
"must be running and ready" error it resumes on) -- changing any of
those in `cmd/ssh.go` or boxctl-vms's exec endpoint needs a matching
change here. `CLAUDE_PROJECT_DIR` isn't set in the Bash tool's
environment, and neither is `CLAUDE_SESSION_ID`, which is why
`commands/*.md` pass both explicitly (both are substituted into command
markdown); the hooks read `session_id` from their stdin. Check it
with `shellcheck claude-plugin/bin/* claude-plugin/hooks/route-bash` and
`claude plugin validate .`.

## Lessons

Things someone learned the hard way about this repository, one line
each. An agent that loses time to something this file didn't say adds it
here, in the same pull request; settled ones move up into the sections
above.

- CI runs `golangci-lint` and `govulncheck`, not only `gofmt`: see "What
  CI runs on every pull request" under Build & run.
- Hosted names are settings: API URL (`--api-url`/`BOXCTL_API_URL`/`api_url`), dashboard origin (`BOXCTL_DASHBOARD_URL`/`dashboard_url`, `dashboardBase` in `cmd/root.go`); `newBoxSSH`'s ProxyCommand carries `--api-url`. Don't hard-code a boxctl.io name in user-facing text.
- `cp_sshd_test.go` needs `sshd`, `scp` and `ssh-keygen` (apt `openssh-server`); without them it skips, so CI passing doesn't prove a real copy works.
- A process left running on a box by a command over ssh must have the whole backgrounded subshell's stdio redirected -- `(cd / && exec setsid x) >/dev/null 2>&1 </dev/null &` -- not only its own: `(setsid x >/dev/null &)` leaves a subshell waiting on it with the session's output open, and the ssh (a goal's launch) never returns. `TestHerdrStartDetached` checks it.
