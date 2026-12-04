# boxctl

> [!IMPORTANT]
> **This repository is archived. The boxctl CLI is retired.**
> [onctl](https://github.com/cdalar/onctl) is the command-line tool for
> [boxctl.io](https://boxctl.io) now, with this CLI's terminal commands
> (`login`, `exec`, `cp`, `expose`, `runs`, `claude` and the rest).
> Backups, restore, keep and labels are in the dashboard and the API.
> `curl -fsSL https://boxctl.io/get.sh | bash` installs onctl. Saved
> boxctl logins are not carried over: run `onctl login`. See
> [boxctl.io/docs/cli](https://boxctl.io/docs/cli).

[![Release](https://img.shields.io/github/v/release/boxctl-io/boxctl-cli)](https://github.com/boxctl-io/boxctl-cli/releases)

**Firecracker microVMs ("boxes") from your terminal.** `boxctl` is the
command-line client for [boxctl.io](https://boxctl.io): boot, connect to,
expose and destroy boxes, and run Claude Code on one, without
opening the dashboard.

```bash
curl -fsSL https://boxctl.io/get.sh | bash  # install
boxctl login                                # sign in and click Approve in your browser
boxctl create my-box                        # boot a box
boxctl ssh my-box                           # get a shell
boxctl expose my-box 3000                   # public https URL for port 3000
boxctl rm my-box                            # done
```

## Contents

- [Install](#install) · [Usage](#usage)
- [Concepts](#concepts-tasks-runs-workspaces-boxes) · [Claude Code on a box](#claude-code-on-a-box-boxctl-claude) · [The backlog](#the-backlog-boxctl-backlog)
- [Real ssh](#real-ssh-ssh-proxy) · [Claude Code plugin](#claude-code-plugin)
- [Auth](#how-auth-works) · [Security](#security--credentials)
- [`ssh`](#ssh--terminal-protocol) · [`port-forward`](#port-forward) · [`expose`](#expose)
- [Development](#development)

## Commands at a glance

| Command | What it does |
|---|---|
| `login` / `logout` | Save or forget your personal token |
| `create`, `ls`, `rm`, `pause`, `resume`, `keep` | Box lifecycle (`rm`/`pause`/`resume` also take `all`) |
| `tui` | All of the above in a k9s-style full-screen view: `:boxes`, `:urls`, `:images`, `:sizes`, `:backups` (space marks several, ctrl-d deletes them); `/` to filter. `ctrl-t` switches to the board |
| `dashboard` | The same as `tui`, as a web page served on `127.0.0.1` and opened in your browser, with a terminal on a box in the page |
| `images`, `sizes` | What you can boot, and at what size |
| `ssh`, `ssh-proxy` | Shell or one-off command; real `ssh`/`scp`/`rsync` through a proxy |
| `cp` | Copy a file or directory (`-r`) between a box and this machine, any size |
| `port-forward`, `expose`, `unexpose` | Reach a box port locally, or publish it on the internet |
| `backups` (`backups rm`), `restore` | Saved copies of paused boxes; `backups rm` deletes them |
| `claude` | Run a coding agent on a box with your project |
| `backlog` | Tasks for Claude to turn into pull requests, a few at a time, with CI and conflicts fixed by follow-up runs (`:backlog` in the board) |
| `runs` | Every run -- the backlog's and every other `boxctl claude` run, interactive or unattended -- with its kind, going and ended (`:runs` in the board shows the backlog's) |
| `board` | The tui's other side, the agent work: `:backlog`, `:runs`, `:repos` (your GitHub repos, newest push first; enter starts `claude --repo` on one, `g` a `--task` run, `a` adds one to the backlog). Once shown, the tui runs the backlog until you quit |

Run `boxctl <command> --help` for flags.

It's a client only: all VM lifecycle logic lives in `boxctl-vms` (separate
repo), which the web dashboard (`boxctl-web`) talks to as well.

## Install

Linux and macOS (install script, latest tagged release):

```bash
curl -fsSL https://boxctl.io/get.sh | bash
```

The script verifies the download against the release's checksums, installs
`~/.local/bin/boxctl`, adds that directory to your `PATH` in your shell's rc
file if needed, sets up tab completion, and ends by printing the version it
installed and how old that build is. Run it again to update. Don't run it
with `sudo`: it installs into your home directory, so it refuses to run under
`sudo` from your own account (plain root, as in a container or CI, is fine).
Any other `boxctl` on your `PATH` -- such as the `/usr/local/bin` copy earlier
versions of the script had you `sudo install` -- is named at the end; remove
it, or it may keep running instead. `BOXCTL_INSTALL_DIR` picks another
directory and `BOXCTL_VERSION` a release tag (`BOXCTL_VERSION=v0.5.0`).

It also adds `bx` as a short name, a link beside the binary: `bx ls` is
`boxctl ls`, with the same tab completion. That only happens when the name is
free -- a `bx` anywhere on your `PATH` that is something else (IBM's old cloud
CLI was called that) is left alone, and the script says so. Set
`BOXCTL_NO_BX=1` to skip it. Not on Windows, where Git Bash's `ln` would make
a copy instead of a link.

Windows (x64 and ARM64): the same script works from Git Bash and installs
`boxctl.exe` the same way. Or download `boxctl-windows-amd64.zip` or
`boxctl-windows-arm64.zip` from the [releases
page](https://github.com/boxctl-io/boxctl-cli/releases) and put `boxctl.exe` on your
`PATH`. The `edge` prerelease below has both zips as well.

macOS: the same install script works. The macOS binaries aren't signed or
notarized yet, which doesn't matter when installing with `curl` as above; a
binary downloaded through a browser gets quarantined, so clear it with
`xattr -d com.apple.quarantine boxctl`.

#### Edge build (latest `main`)

To install or update to the `edge` build, an unsigned binary rebuilt from the tip of `main` on every push (Windows: `boxctl-windows-amd64.zip` and `boxctl-windows-arm64.zip` on the [edge release](https://github.com/boxctl-io/boxctl-cli/releases/tag/edge)):

```bash
curl -fsSL https://boxctl.io/get-edge.sh | bash
```

That is `get.sh` with `BOXCTL_VERSION=edge`. The edge assets are replaced a
minute or two after each push, so the build age it prints tells you whether
you caught the newest one; run it again if not.

Or build from source:

```bash
go build -o boxctl .
```

#### Shell completion

`get.sh` (and so `get-edge.sh`) also installs tab completion for your login
shell (bash, zsh or fish) -- subcommands, flags, and your own box names
for `ssh`/`port-forward`/`rm`/`pause`/`resume`/`download`, fetched live from the API
(`boxctl resume mig<TAB>`), and for `bx` too when it added that name. Set
`BOXCTL_NO_COMPLETION=1` to skip that.
To set it up by hand instead, e.g. after building from source:

```bash
echo 'source <(boxctl completion bash)' >> ~/.bashrc   # bash
echo 'source <(boxctl completion zsh)' >> ~/.zshrc     # zsh (after compinit)
boxctl completion fish > ~/.config/fish/completions/boxctl.fish
```

## Usage

```bash
# Opens your browser: sign in, click Approve, and this computer is logged in.
boxctl login
boxctl login --no-browser         # over ssh: open the printed URL on any computer
# Or a token from https://boxctl.io/dashboard/tokens, for scripts:
boxctl login --paste              # at a hidden prompt (or pipe it in: `pbpaste | boxctl login`)
export BOXCTL_TOKEN=...           # or skip login: every command uses this over the saved token

boxctl ls                         # running boxes
boxctl ls -a                      # all of them, paused and stopped too
boxctl ls -p                      # this directory's project's boxes: its own and its runs'
boxctl ls -o json                 # for scripts; images and sizes take -o json too
boxctl                            # on a terminal: the tui, on a split between the boxes and the board
boxctl tui                        # straight to the boxes, k9s-style: :boxes/:urls/:images/:sizes/:backups, / filter, s shell, d describe, ctrl-d delete, ? keys
boxctl board                      # straight to the agent work: :backlog/:runs/:repos (ctrl-t switches sides either way)
boxctl dashboard                  # the tui's boxes as a local web page (127.0.0.1 only, opened in your browser); --port, --no-browser
# on a terminal, ls then fills in each PR's state (open, merged, closed) via `gh pr view` without holding up the list
boxctl images
boxctl create my-box
boxctl create                     # a generated name, like quiet-otter-1a2b
# an account has at most 2 active (running or paused) boxes; over that, create says which ones you have
boxctl sizes                      # vCPU, memory and disk of small (default), ai-sandbox, medium, large
boxctl create big-box --size large
boxctl create long-job --idle-ttl 48h   # pause after 48h unused (default 1h)
boxctl create k3s -a k3s/k3s-server.sh  # run an onctl-templates script on the new box, streaming its log
boxctl ssh my-box
boxctl ssh my-box -- ls -al   # run one command instead of a shell
boxctl cp -r my-box:/root/out ./out   # box -> here; `boxctl cp ./f my-box:/srv/` the other way
boxctl port-forward my-box 3000   # localhost:3000 -> port 3000 inside the box
boxctl expose my-box 3000         # a public https://my-box-xxxxxxxx.boxctl.app -> port 3000
boxctl unexpose my-box 3000       # take it down again
ssh -o ProxyCommand='boxctl ssh-proxy %h' root@my-box   # real ssh (key needed, see below)
boxctl claude                     # Claude Code on a box, with this project (see below)
boxctl pause my-box
boxctl resume my-box
boxctl keep my-box                # don't let the idle reaper delete it for a day (below)
boxctl label my-box team=web old- # show, set or remove a box's labels
boxctl backups                    # saved copies of paused boxes (made by `boxctl download` or the dashboard)
boxctl restore my-box             # newest backup of my-box, back as a paused box
boxctl restore my-box -n big-box --size large   # ...or booted fresh at another size (files kept, running programs not)
boxctl exec 'uname -a'            # one command in a fresh, disposable box; prints JSON (--image, --size, --timeout)
boxctl download my-box            # a paused box's snapshot bundle -> my-box.tar.zst
boxctl import my-box.tar.zst      # ...and back as a new, paused box (-n to name it)
boxctl rm my-box                  # several at once: boxctl rm a b c
boxctl pause all                  # also resume all / rm all: every box it applies to (rm asks first; --force skips)

boxctl logout   # forgets the token locally; revoke it from the dashboard too
```

Every command talks to `https://vms-backend.boxctl.io` by default. To use
another server (an on-prem site, a local `boxctl-vms`), set, highest first:

| What | Flag / env | `~/.boxctl/config.json` | Default |
|---|---|---|---|
| API URL | `--api-url`, `BOXCTL_API_URL` | `api_url` | `https://vms-backend.boxctl.io` |
| Dashboard (token page `/dashboard/tokens`, `/docs/public-urls` in messages; never dialed) | `BOXCTL_DASHBOARD_URL` | `dashboard_url` | `https://boxctl.io` |

`boxctl login --api-url URL` saves the API URL. The browser login's approval
page comes from the server; the public URLs of exposed ports are whatever
the server assigns. The installer (`get.sh`) and the plugin's docs links
are not settings of the CLI.

**Unused boxes are paused, then deleted.** A running box nobody has used
for its idle TTL (1 hour unless you set `--idle-ttl`) is paused, which
loses nothing: `boxctl resume` brings it back exactly as it was. A box
the server paused this way and that stays paused for 24 hours is backed
up and then deleted from the host -- only once the backup is safely
uploaded, and `boxctl restore <box>` brings it back for 30 days, after
which the backup is gone too. `boxctl keep <box>` holds that off for 24 hours from when
you run it (running it again restarts the 24 hours rather than adding to
them), and resuming the box stops it altogether. A box you paused
yourself with `boxctl pause` is never deleted.

## Concepts: tasks, runs, workspaces, boxes

![The backlog queues tasks; a task has one or more runs; an agent carries out each run, in a workspace on a box; a run may open a pull request, whose CI failures and conflicts start follow-up runs, and merging it closes the task](docs/media/concepts.svg)

| Word | Means | Where you meet it |
|---|---|---|
| **Task** | One piece of work that ends in one pull request, in one repository | `boxctl claude --task "..."`, `boxctl backlog add` |
| **Backlog** | Tasks waiting their turn, worked on a few at a time | `boxctl backlog`, `:backlog` in the board |
| **Run** | One agent working once, attached (`interactive`) or not (`code`), or a follow-up on a task's pull request (`ci_fix`, `conflict_fix`, `change`) | `boxctl runs`, `boxctl claude ls`, `:runs` |
| **Agent** | What does the work: Claude Code, with its model, effort and harness | `--model`, `--effort`, `--harness` |
| **Workspace** | Where a run's code is: the project's checkout on a box, or a git worktree beside it | `--workspace <name>` |
| **Box** | A Firecracker microVM; it holds one or more workspaces | `boxctl create`, `ls`, `pause`, `rm` |

A run may open a pull request. If CI fails on it, or it conflicts with its base, a follow-up run fixes it. Nothing merges it but you, and merging it finishes the task.

## Claude Code on a box (`boxctl claude`)

Runs Claude Code itself on a box instead of on your machine, attached to
your terminal -- so its file edits and its shell both happen there, on
the box's copy of the project, and nothing is synced.

A box created for Claude is the `ai-sandbox` size, 2 vCPU / 4 GiB RAM with a 10 GiB disk unless you pass `--size`.

By default every run gets a fresh box (`<directory>-<slug>-<id>`)
that lives only as long as the run. A git repository with an `origin`
isn't copied: the box clones origin's default branch (your GitHub token
lent for it, as below) and Claude works on a new branch,
`boxctl/<slug>-<id>` -- so local uncommitted or unpushed work
isn't there; push it first. Anything else is copied. When the run ends --
Claude exits or you detach -- the box's branches and uncommitted work are
fetched here as `box/*` (what `boxctl claude fetch` does) and the box is
deleted -- or kept, with a message, if that fetch fails. A dropped
connection (a train through a tunnel) doesn't end the run: Claude keeps
going in herdr (or tmux, below) and boxctl reconnects once the box is reachable again;
Ctrl-C while it waits keeps the box, to attach again with `--box`. Ctrl-C during
setup deletes it too. `--keep` uses the project's long-lived box
(`claude-<directory>`) instead, as described below; `--box`, `--detach`
and `--workspace` imply it.

A box you don't name gets a generated one, `<repository>-<slug>-<id>`
(at most 40 characters): the slug is two or three words of `--task` or
`--prompt`, or an adjective-noun pair like `quiet-otter`, the id four
random characters, and the branch Claude works on is `boxctl/<slug>-<id>`,
so you can tell which box a branch came from; `--box` names it yourself.

```bash
cd ~/src/myproject
boxctl claude                           # a new box for this run, deleted afterwards
boxctl claude --keep                    # create or reattach to claude-myproject
boxctl claude --prompt "fix the flaky auth test"
boxctl claude --detach --prompt "..."   # start it without attaching
boxctl claude --model sonnet --effort medium   # which model, how hard it thinks (below)
boxctl claude -- --model opus           # arguments for claude itself
boxctl claude login                     # once: every box's Claude is logged in (below)
boxctl claude --workspace auth          # a second Claude, in parallel, on its own branch
boxctl claude ls                        # this project's workspaces and their runs, and every unattended run
boxctl claude status <box> [--wait]     # how a --task run is going, without connecting to it
boxctl claude --handoff <session-id>    # carry on a local session on the box
boxctl claude fetch                     # the box's branches and uncommitted work, as box/*
boxctl claude push                      # this branch to the box
boxctl claude -R owner/name              # --repo for short: a fresh box with the repo cloned, on a new branch
boxctl claude --repo owner/name --task "bump Go to 1.24 and fix what breaks"
boxctl claude --repo owner/api --repo owner/web --task "rename the /v1 route"   # several repos, a PR in each
boxctl claude logs <box> [-f]           # how a --task run is going
boxctl claude evidence <box> [dir]      # the box's /root/evidence/ -> ./evidence/<box>/, files listed with sizes
boxctl claude --harness pr-only         # extra rules for the box: CLAUDE.md, managed-settings.json (below)
```

**A repository instead of a local copy.** `--repo owner/name` creates a
new box, clones the repository's default branch from GitHub onto a new
branch `boxctl/<slug>-<id>`, and starts Claude there, attached as usual.
When Claude quits, the box is deleted if everything on it is on GitHub:
no uncommitted or stashed changes, and every branch pushed (whether a pull
request was opened doesn't matter). Otherwise it's kept and you're told
what's left on it; it's kept too if you detach with Claude still running,
or pass `--keep` (come back with `boxctl claude --box <box>`). With
`--task "..."` (a description of the task, at least three words) Claude
doesn't wait for you: it runs `claude -p` to the end
in a detached herdr workspace, then opens a pull request with `gh pr create`
whose body has the task and a summary. `boxctl claude` prints the box, the
branch and the `boxctl claude logs <box>` command and returns; closing
the terminal changes nothing. Without `--repo`, `--task` uses the git
repository of the directory you run it in (its GitHub `origin`). The run's
status (`running`, `done` or `failed`, with the PR's URL) is kept on the
box, in `/root/.boxctl/goals/latest/status.json`, and `logs` prints it
before the log. Claude must be logged in without you (`boxctl claude
login`, or `--claude-auth api-key`).

**Several repositories.** Repeat `--repo` (or comma-separate: `--repo a/api,a/web`) to
work across repositories in one box. They are cloned side by side under
`/root/workspace`, each on the same new branch, and Claude starts in that
directory. With `--task`, Claude opens one pull request in each repository
it changed, linking them to each other; `status.json` has the first as
`pr_url` and all of them in `pr_urls`. GitHub only; private repositories
work too, as long as the box's GitHub token covers every one. The
repositories need different names, and `--repo` cannot be combined with
`--project`.

**A harness: rules for Claude on the box.** Your own `~/.claude` is copied
to the box, but it also steers the Claude on this machine. `--harness
<dir>` (or a bare name, looked up in `~/.boxctl/harness/<name>`) adds
rules for box runs only. The directory may hold:

| Entry | Goes to | Effect |
| --- | --- | --- |
| `CLAUDE.md` | `/etc/claude-code/CLAUDE.md` | managed memory, loaded in every session and not excludable |
| `managed-settings.json` | `/etc/claude-code/managed-settings.json` | highest-precedence settings; user and project settings can't undo its permission rules |
| `agents/`, `skills/`, `commands/` | `~/.claude`, on top of yours | e.g. an `/open-pr` command |
| `model.json` | nowhere: boxctl reads it | the run's model and effort, `{"model": "sonnet", "effort": "medium"}` (either key optional; below) |

```json
{"permissions": {"deny": ["Bash(gh pr merge:*)", "Bash(git push --force*)", "Bash(git push*main*)"]},
 "allowManagedPermissionRulesOnly": true}
```

(`pr-only` in [boxctl-io/harnesses](https://github.com/boxctl-io/harnesses)) with a `CLAUDE.md` saying "this is a disposable sandbox: read any
directory, install any tool; work on your branch, open a pull request with
`gh pr create`, never merge it" gives `boxctl claude --harness pr-only` a
"PR, never merge" run. The harness is validated before any box is created
and a harness that fails to arrive stops the run rather than starting
Claude without it. Two limits: Claude runs as root on the box, so
managed settings are a guardrail against mistakes, not against a
determined agent -- the real boundary is the credentials (`--github store`
with a one-repository fine-grained token, and branch protection on
`main` so nothing merges without review). Deny rules do hold under
`--task`'s `--dangerously-skip-permissions`: on a real box (Claude Code
2.1.322, `pr-visual`) `gh pr merge`, `git push --force` and `gh pr review
--approve` were refused while `gh pr view` ran. Only those plain commands
were tried, not ways around them. (The flag itself: Claude Code refuses it
as root unless `IS_SANDBOX=1` is set, which the unattended runner does.)

**Where a named harness comes from.** `--harness <name>` is
`~/.boxctl/harness/<name>` if you have one, else the `<name>` directory of
the public [boxctl-io/harnesses](https://github.com/boxctl-io/harnesses)
repository's `main`; `<name>@<ref>` pins a branch, tag or commit of it
(and skips your own). boxctl asks GitHub which commit that is on every run
and downloads the repository only for a commit it hasn't got, into
`~/.boxctl/harness-cache`; offline, it uses the commit it last fetched and
says so. `BOXCTL_HARNESS_REPO` or `"harness_repo"` in
`~/.boxctl/config.json` points it at another `owner/name` with the same
layout. In the tui, `a` (`:backlog`, `:repos`) and `g` (`:repos`, `:prs`) ask
for the harness before the task; `boxctl backlog add --harness` does the
same from the shell.

**Which harness a run gets.** `--harness none` means none; `--harness
<dir|name[@ref]>` means that one; otherwise `~/.boxctl/harness/default`, if it
exists, applies to every run; otherwise a `--task` run gets
`pr-only` (pull request, never merge) -- it runs unattended with
`--dangerously-skip-permissions`, so it's the run that most needs a
guardrail you didn't have to ask for. A harness that is nothing but a
`model.json` has no rules, so it doesn't stand in for that: a `--task` or
`--issue` run with one (default or `--harness`) gets its model *and* the
`pr-only`, and says so. With no `pr-only` to be had (GitHub unreachable
and nothing cached), an unattended run stops before any box is made. Anything chosen implicitly is
announced on stderr. An attended run with no default directory gets no
harness.

`pr-visual` (in the same repository) is `pr-only` plus rules for runs whose result
someone will check by eye: screenshots, a video or a terminal recording of
what was built, kept on the box in `/root/evidence/`; the checks CI runs,
before the pull request; and two kinds of memory -- notes on the box image
that earlier runs paid for, and a rule to leave repository lessons in that
repository's `AGENTS.md`: `--harness pr-visual`.

**Model and effort.** `--model <name>` and `--effort <level>` choose the
model Claude runs on the box and how hard it thinks, for attached runs
and for `--task`, `--issue` and `--workspace` alike. They reach Claude as its
own `claude --model`/`--effort` flags, which work the same for `claude -p`
and an interactive session and beat the `model`/`effortLevel` of the
copied `settings.json` without rewriting it. The model name is passed
through as given: an alias (`fable`, `sonnet`) is resolved by the Claude
Code on the box. The effort is one of `low`, `medium`, `high`, `xhigh`,
`max`; anything else is refused before a box is created. Where nothing
is chosen, the copied settings decide -- so that every unattended run
doesn't inherit your interactive setting, set a default. First match,
for model and effort separately:

1. `-- --model x` / `-- --effort y` passed through to claude, as before
2. `--model` / `--effort`
3. the harness's `model.json`
4. `BOXCTL_CLAUDE_MODEL` / `BOXCTL_CLAUDE_EFFORT`
5. `claude_model` / `claude_effort` in `~/.boxctl/config.json` (kept by
   `boxctl login`, removed with the file by `boxctl logout`)
6. the harness's `managed-settings.json` (`model`/`effortLevel`), then
   your copied `~/.claude/settings.json`, else Claude Code's default

An empty passed-through value (`-- --model ""`) counts as not given and
isn't passed on. A model or effort with a control character in it is
refused before a box is created. The run prints what a new session will
use, and where that came from, and labels the box `boxctl.model`/`boxctl.effort`:
`boxctl claude ls` shows them in its MODEL column and `boxctl claude
status` on its Model line, `-` for a run that chose nothing. A box keeps
the labels of the last session started on it; attaching to a running
session changes neither, prints no Model line, and warns that `--model`
and `--effort` only apply to a new session.

**`--github` store, off -- and why a task needs store.** `store` (the
default) logs a token into the box's `gh`, where it stays until the box
is destroyed: `BOXCTL_GITHUB_TOKEN` if set -- make it a fine-grained
token for the repositories involved, with Contents and Pull requests
read/write and an expiry -- and otherwise the token `gh` has on this
machine. `off` gives the box nothing. A task runs after you close your
terminal and ends by pushing a branch and opening a PR, which it can't do
without a token; `--task` therefore refuses `--github off`, and stops
before making a box if no token can be found.

**Logging Claude in, once.** `boxctl claude login` runs `claude
setup-token` here (one browser approval; Pro, Max, Team or Enterprise)
and saves the long-lived token it makes -- in the macOS Keychain, or
`~/.boxctl/claude/oauth-token` (0600) elsewhere. Every Claude `boxctl
claude` then starts, on any box or workspace, gets it as
`CLAUDE_CODE_OAUTH_TOKEN`: sent over ssh's stdin into a 0600 file in the
box's `/run` (memory, not disk), which the session reads and deletes as
it starts -- never on a command line, never on the box's disk. The
box's first-run screens (onboarding, trusting the project) are marked
done, with your theme. No `/login` anywhere. The token only makes model
requests, so Remote Control and claude.ai connectors need
`--claude-auth login` (the box's own `/login`) instead; `--claude-auth
api-key` passes `ANTHROPIC_API_KEY` the same way. `boxctl claude logout`
forgets it. Without a saved token, it falls back to `/login` on the box.

**Several things at once.** `--workspace <name>` runs another Claude on the
same box, in a git worktree of its own -- `<dir>@<name>`, on branch
`<name>`, made from what the box's main checkout has -- in its own herdr
workspace (or tmux session), so the two never touch each other's files. Starting one takes
seconds: no copy, no install, no login. `boxctl claude --workspace auth`
again attaches to it; `boxctl claude ls` lists them all, running or
not. They share the box's CPU, memory and ports -- `--workspace <name>
--own-box` gives a workspace a box of its own (`claude-<project>-<name>`)
instead. `fetch` brings each workspace's branch back, and its uncommitted
work as `box/wip-<name>`.

A new box boots the image for the project's language when the server has
one (`claude-agent-go` for a Go project), else `claude-agent`, and says
which and why (`image claude-agent-go (go.mod in boxctl-io/boxctl-cli)`).
`--task`/`--issue`/`--repo` runs read the stack from the current
directory when they have no `--repo`, else from the first `--repo`'s root
files on GitHub (one short API call; any error means `claude-agent`).
`--image` overrides it.

With `--keep`, the first run creates the project's box (`claude-<directory>`, from the
`claude-agent` image, `ai-sandbox` size), puts the project at the **same
absolute path** -- cloned as above, or, without a git origin, copied:
what git counts as the project (`git ls-files --cached --others
--exclude-standard`, so uncommitted changes and untracked files go,
`.gitignore`'d ones don't) plus `.git` -- installs
Claude Code with Anthropic's installer (only if the image lacks it; the
`claude-agent` images have it), copies your `~/.claude/CLAUDE.md` (and the files it imports with
`@path`, if they are under `~/.claude`; others are skipped with a warning),
`agents/`, `skills/`, `commands/` and `settings.json` (minus hooks, the
status line, plugins, `env` and credential helpers, which point at this
machine), and starts `claude` in herdr (below). Log it in once with `/login`: it
prints a URL to open here and a code to paste back, and the login stays
on the box.

**herdr, or tmux.** Claude runs in
[herdr](https://herdr.dev) by default: a terminal workspace manager
made for coding agents, installed on the box the first time (its own
installer, to `/usr/local/bin`). The box runs one herdr server, and each
session -- the main checkout, every `--workspace`, a `--task` run -- is a
workspace of it labeled with the session's name, so an attached herdr
shows every Claude on the box in its sidebar, marked working, blocked or
idle, and `boxctl claude ls` shows that state in its ACTIVE column.
`Ctrl-b q` detaches; `Ctrl-b w` switches workspaces. `--mux tmux` runs
it in tmux instead (`Ctrl-b d` detaches), and `BOXCTL_MUX=tmux` makes
that the default. A
box remembers which one its sessions were started in, so later runs and
`ls` look there without the flag -- and a box from before herdr was the
default, with Claude still running in tmux, is attached in tmux; `--mux`
the other way on such a box is refused only while a session
is running in the first. herdr's Claude Code integration (a session hook)
is installed on the box too, so a restored herdr can resume the session.

**GitHub.** Claude on the box can `git push` and `gh pr create`/`merge`
as you, attached or not: a token is logged in to the box's `gh` when the
box is set up and stays there until the box is destroyed (`--github
store`, the default). It's `BOXCTL_GITHUB_TOKEN` if you set it -- the
place for a fine-grained token for just that repository -- and otherwise
the token `gh` has on this machine (`gh auth token`). With neither, the
run goes on with a warning and the box can't reach GitHub. `--github off`
gives the box nothing. Your git `user.name` and `user.email` are set on
the box either way, so its commits are yours.

**Handing off a session.** `--handoff <session-id>` (what the plugin's
`/boxctl:handoff` runs) moves a local Claude Code session to the box:
its transcript -- `~/.claude/projects/<key>/<id>.jsonl`, plus the
session's directory of subagent transcripts if it has one -- goes into
the box's `~/.claude/projects/<key>/`, and Claude starts there with
`claude --resume <id>`. The project has the same absolute path on the
box, so its key (that path with every non-alphanumeric character turned
into `-`) is the same too. It refuses while another Claude is running
on the box. A box that already had the project keeps its own copy, so
local changes since then aren't on it: commit them and `boxctl claude
push`, or hand off to a fresh `--box`. `--project <dir>` picks the
project when you're not in it.

**Getting work back, and sending it there.** The box is a git remote
named `box` (`root@<box>.box:<project dir>`). `boxctl claude fetch`
brings every branch on the box back as `box/<branch>` -- pushed to GitHub
or not -- plus `box/wip`: a commit of the box's uncommitted work (tracked
changes and untracked files that aren't ignored) on top of what it has
checked out, made with a throwaway index so nothing on the box changes.
Then it's plain git: `git log box/fix-auth`, `git show --stat box/wip`,
`git checkout -b fix-auth box/fix-auth`. `boxctl claude push
[refspec...]` sends local commits the other way; pushing to the branch
the box has checked out updates its files too, unless Claude has
uncommitted changes there, in which case git refuses rather than
overwrite them. Both supply the ssh themselves; with the `Host *.box`
config below, plain `git fetch box` works as well.

With `--keep`, Claude keeps running when you detach (`Ctrl-b d`; `Ctrl-b q` in herdr) or the connection
drops; `boxctl claude --keep` again attaches to it. Boxes it creates pause after
`--idle-ttl` unused (default `1h`, the server's). A detached Claude
working on its own makes no traffic the idle reaper counts, so give a
long unattended run a longer `--idle-ttl`. Pass `--idle-ttl` to change
an existing box's. A box holds one project -- the
directory it was started from -- and `boxctl claude --box` from another
directory is refused rather than copying a second one there. Later runs don't copy the
project again -- the box's copy is the one Claude works on, so get its
work back the git way (Claude commits and pushes from the box). Plan and
what's next (fetching the box's branches, handing off a running
session): boxctl-vms's `docs/plans/claude-on-the-box.md`.

It all runs over real ssh to the box's sshd, as root, with the key in
`~/.boxctl/claude/id_ed25519` (authorized on the box over `boxctl ssh`),
tunneled by `boxctl ssh-proxy`.

## The backlog (`boxctl backlog`)

A backlog of tasks, each ending in one pull request, worked on a few at a
time by unattended `boxctl claude --task` runs, each on a box of its own.
Once a task has its pull request, the backlog watches it until you merge it:

- **CI fails:** the failed GitHub Actions jobs are re-run once (a flake
  costs nothing more). If they fail again on the same commit, a
  follow-up run (`boxctl claude --pr N`, on the pull request's own branch)
  fixes it.
- **It conflicts with its base:** a follow-up run merges the base in
  (`git merge`, never a rebase or force-push) and resolves it.
- **It's behind its base:** GitHub is asked to update the branch, and
  it's ready again only once CI passes on the result.
- **Green and up to date:** "ready to merge". `boxctl backlog merge <id>`
  (or `m` in `:backlog`) merges it at the commit CI passed on
  (`--match-head-commit`). Nothing is merged without you.

```bash
boxctl backlog add --repo owner/name "bump Go to 1.26 and fix what breaks"
boxctl backlog add -p 5 "add --json to ls"     # this directory's repo; higher priority starts first
boxctl backlog                                 # ID, state, run, PR, what it's waiting for
boxctl runs                                    # every run, the backlog's and the rest: item, kind, box, how it's going or ended
boxctl backlog limit --global 4 --per-repo 2   # runs at once (default 2: an account's box limit)
boxctl backlog merge 3 ; boxctl backlog cancel 4 ; boxctl backlog retry 5
boxctl backlog dispatch                        # run the passes here with no screen
```

Each kind of run (`code`, `ci_fix`, `conflict_fix`) gets 2 attempts per
task; after that it's "needs you", and `retry` adds one more of each.
A box that disappears or stops reporting isn't charged, up to 3 in a row.
A task's boxes are deleted when its next run starts, and when it's merged
or cancelled. A refused box (your account's limit, a full fleet) costs
nothing; new runs wait 2 minutes.

In `boxctl board`, `:backlog` is the tasks and `:runs` their runs, going and
ended; enter on a task shows its runs. In `:runs`, `s` and `l` open a
run's shell and log while its box is there, and ctrl-d kills a run
that's going: its box is deleted and the task waits for you (it counts
as one of that kind's attempts), with nothing more started for it until
`r` retries it.

Nothing moves unless something runs the passes, every 30s: the tui does
once it has shown the board (`boxctl board`, or `ctrl-t` to it), until you
quit, whichever side you're on, and `boxctl backlog
dispatch` does with no screen. Only one runs them at a time. Runs
already on boxes carry on while neither is open. The backlog lives in
`~/.boxctl/backlog.json`; each run's `boxctl claude` output is in
`~/.boxctl/backlog/logs/<box>.log`. Run boxes are still named
`q<id>-<kind>-<n>`.

It's the boxctl-orchestrator design (boxctl-orchestrator's
`docs/designs/boxctl_orchestrator.md`), built into the CLI on top of unattended
runs.

## Copying files (`cp`)

`boxctl cp <box>:<path> <local>` and `boxctl cp <local> <box>:<path>` copy
a file, or with `-r` a directory, with the system's `rsync` (when both
this machine and the box have it) or else `scp`, run through
`boxctl ssh-proxy` and the key `boxctl claude` uses -- the same connection
`claude fetch`/`push` use for git. It doesn't touch the one-shot `exec`
path, so there is no timeout and no size limit short of the disk;
a terminal shows progress. A paused box is resumed first. Exactly one
side names a box; a path with a `/` before its first `:` (`./a:b`) is
local. Like `scp -r`, a directory lands inside the target if it exists;
`dir/.` copies its contents. `boxctl claude evidence <box> [dir]` fetches
a run's `/root/evidence/` into `./evidence/<box>/` and lists the files;
a box without that directory says so and exits non-zero.

## Real ssh (`ssh-proxy`)

`boxctl ssh` runs a shell or one command over boxctl's own terminal
protocol. For everything else ssh does -- `scp`, `rsync`, `git` over ssh,
port and socket forwarding, VS Code Remote-SSH -- `boxctl ssh-proxy <box>
[port]` connects its stdin and stdout to the box's sshd (or another port)
through the same tunnel as `port-forward`, for use as ssh's
`ProxyCommand`. A paused box is resumed first.

```
# ~/.ssh/config
Host *.box
  ProxyCommand boxctl ssh-proxy %n
  User root
```

then `ssh my-box.box`, `rsync -a dir/ my-box.box:/srv/`. Boxes accept
key logins for root: add your public key once with
`boxctl ssh my-box -- "mkdir -p ~/.ssh && echo '<your key>' >> ~/.ssh/authorized_keys"`.

## Claude Code plugin

`claude-plugin/` is a Claude Code plugin that runs Claude's Bash commands in
one of your boxes instead of on your machine. Install it from this repo:

```
/plugin marketplace add boxctl-io/boxctl-cli
/plugin install boxctl@boxctl
```

It needs `boxctl` (logged in) and `jq` on your `PATH`. Then:

```
/boxctl:on [--mode session|project|exec] [--workspace sync|copy|git|none] [box-name] [--size medium] [--image name]
/boxctl:status
/boxctl:off
/boxctl:handoff [note]
```

`/boxctl:handoff` is different from the rest: rather than routing this
session's Bash, it moves the whole session to a box. It runs `boxctl claude
--handoff <this session>` (see "Claude Code on a box"): the project goes
to its box as usual, this conversation's transcript goes with it, and
Claude starts there resuming it -- with the note, if you gave one, as its
first message. Attach with `boxctl claude` in a terminal; this local
session should stop there, since the box now has its own copy.

| `--mode` | Box | `/boxctl:off` |
|---|---|---|
| `session` (default) | One box for this Claude Code session, destroyed when the session ends (a `SessionEnd` hook) | destroys it |
| `project` | One box for this project directory, reused by every session there | leaves it running |
| `exec` | A fresh, disposable box for every command (`boxctl exec`); nothing persists | -- |

`--workspace` is how the project gets onto a session or project box,
always at the same absolute path it has locally:

| `--workspace` | The box has |
|---|---|
| `sync` (default) | The project, copied there before every command and back after, so Claude's Read/Edit/Write and the box's Bash always see the same files (about a second per command) |
| `copy` | The project as it was when the box was turned on |
| `git` | A clone of `origin` at the local commit. A GitHub origin clones over https with the local `gh auth token` (passed on stdin, deleted afterwards); anything else clones with the local ssh agent forwarded |
| `none` | An empty directory |

`.gitignore`'d files are never copied in either direction, so
`node_modules`, build output and `.env` stay on whichever side made them.
The copying is `rsync` over `ssh` through a background
`boxctl port-forward <box> :22`, with a key the plugin generates
(`~/.boxctl/claude/id_ed25519`) and authorizes on the box over
`boxctl ssh`; `rsync`/`git` are installed on the box if missing.

Boxes boot the `claude-agent` image unless the **Boot image** option or
`--image` says otherwise: `debian-slim` plus git, openssh-client, rsync,
jq, ripgrep and make, so neither a workspace nor Claude's first command
starts with an `apt-get install`.

To skip `/boxctl:on`, set the plugin's **Auto-on at session start**
option (`autostart` in `/config`, or when the plugin is enabled) to a
mode: every new session then turns remote bash on by itself, using the
plugin's **Workspace**, **Box size** and **Boot image** options (which
`/boxctl:on` uses too, unless its own flags override them),
and tells Claude where its Bash runs. It defaults to `off`. If the box
can't be had (not logged in, API down), the session starts with local
bash and a message saying why. Resumed sessions keep what they have, and
`/boxctl:off` still works for the rest of a session.

A session's own routing wins over its project's, so `/boxctl:on` in one
session doesn't touch others in the same project unless you ask for
`--mode project`.

A `PreToolUse` hook (`claude-plugin/hooks/route-bash`) rewrites each Bash
command to `boxctl-claude run` (or `exec`), which sends it base64-encoded
through `boxctl ssh <box> --` (or `boxctl exec`) and relays stdout, stderr
and the exit code. On a session or project box the working directory
carries over between commands (kept on the box), the box starts in the
same absolute path as the local project, and a box the idle reaper paused
is resumed on the next command. Each command is capped at 5 minutes and has no stdin, like `boxctl ssh --`. Commands that
start with a `# local` line, or with `boxctl `, run locally. Routing is
kept in `~/.boxctl/claude/` (`sessions/<id>`, `projects/<hash>`). If
Claude Code is killed rather than exited, `SessionEnd` never runs and a
session box is left behind; the idle reaper pauses it, and `boxctl ls -a`
shows it as `claude-<session id prefix>`.

## How auth works

`boxctl login` listens on a loopback port, opens the dashboard's approval
page, and when you click Approve the page redirects there and the CLI
collects a freshly minted personal token (labeled `cli: <hostname>` in
the dashboard's token list, where revoking it logs that machine out).
The redirect carries only a nonce; the token itself is fetched with a
key that never leaves the CLI. Where no browser can reach the CLI
(`--no-browser`, an ssh session, a machine with no opener) it prints the
URL and a code to check against the page, and polls for the approval
instead. The design is `docs/plans/browser-login.md`; a server that
predates it makes `login` fall back to the pasted-token prompt.

A personal token is scoped to your own boxes only — `boxctl-vms` resolves
it to your owner prefix and enforces that scoping itself (see its
README's "Personal API tokens (the `boxctl` CLI)"), the same way
`boxctl-web`'s dashboard already scopes itself to your boxes with its own
shared token. Your token lives in `~/.boxctl/config.json` (mode `0600`)
and is never sent anywhere except the configured API URL. A
`BOXCTL_TOKEN` environment variable takes precedence over the saved one,
for scripts and CI where no `boxctl login` has been run.

## Security & credentials

Short version; [SECURITY.md](SECURITY.md) has the details and how to
report a vulnerability (security@boxctl.io).

- **Isolation.** Each box is its own Firecracker microVM with its own
  guest kernel. Inside it you are root, so anything running there can read
  whatever credentials the box holds.
- **Claude.** `boxctl claude login` saves a `claude setup-token` token (macOS
  Keychain, else a `0600` file). It is sent over ssh stdin into a `0600`
  file on the box's `/run` tmpfs, which the session's command sources and
  deletes before Claude starts. It's not in argv, not on the box's disk,
  not in an image, and not logged. Claude's process still holds it in its
  environment while it runs.
- **GitHub (`--github`).** `store` (default) keeps a token on the box
  until it's destroyed -- in backups taken meanwhile too. It's
  `BOXCTL_GITHUB_TOKEN` if set, else your `gh auth token`, which usually
  reaches every repository you can: for anything long-lived, or a task
  box the idle reaper parks rather than deletes, set `BOXCTL_GITHUB_TOKEN`
  to a fine-grained, single-repository token. `off` gives the box nothing.
- **Where things live.** Locally: `~/.boxctl/config.json` (`0600`), the
  Claude token and an ssh key. On the box: the tmpfs file only until
  Claude starts; the stored GitHub token unless you chose `off`. The
  Claude and GitHub tokens are not sent to the boxctl API.
- **Server side.** The control plane stores only a SHA-256 hash of your
  boxctl token. `boxctl rm` stops the microVM and deletes its rootfs from
  the host; earlier backups are separate copies.
- **What to do.** Use fine-grained, least-privilege tokens with an expiry,
  and `boxctl rm` boxes when you're done.
- **One thing to know.** `boxctl claude` skips ssh host-key checking
  (the tunnel is authenticated with your boxctl token instead), so you
  trust boxctl.io to connect you to your own box.

## `ssh` / terminal protocol

`boxctl ssh <name>` mints a short-lived, single-use ticket
(`POST /api/vms/{name}/terminal-ticket`) and opens
`wss://.../ws/terminal/{vm_id}?ticket=...` directly — the same WebSocket
endpoint the browser dashboard's xterm.js terminal uses. Resize events are
sent as a `0x01`-prefixed JSON payload on the same binary stream
(`internal/ptyrelay.ResizeMarker` in `boxctl-vms`); this CLI polls the
local terminal size once a second rather than hooking `SIGWINCH`, since
that signal doesn't exist on Windows.

`boxctl ssh <name> -- command [args...]` skips the WebSocket entirely: the
words after `--` are joined with spaces (like `ssh host -- cmd`) and sent
to `POST /api/vms/{name}/exec`, the same no-pty endpoint `boxctl exec`
uses. The command's stdout and stderr are relayed to yours and the process
exits with the command's own exit code; `-T/--timeout` (default 30s, whole
seconds, max 5m -- the server's limit, so a larger value is refused rather
than silently replaced by its 30s default) bounds how long it may run, and
a timeout message names that limit.

For anything longer, `boxctl ssh <name> --detach -- command` starts the
command on the box (nohup/setsid, under your login shell -- bash, as
`-- command` uses -- falling back to sh; output in
`~/.boxctl/detached/<id>/log`), prints the run's id and returns.
`boxctl ssh <name> --wait [<id>] [--follow]` polls with short exec calls
until it ends and exits with its exit status (`--follow` streams the log
byte for byte; without an id it is the latest run). `-T` doesn't apply to
either and is refused with them. A failed poll (network, 5xx) is retried
with backoff for up to 5 minutes. If the wait itself ends, the exit status
is **250** (box or API unreachable, no such run, box paused) or **251**
(the command is gone and left no exit status: killed, out of memory, box
rebooted), with the reason on stderr. The last 20 runs are kept on the
box; the next `--detach` removes older finished ones.

A detached command does **not** keep the box awake: only API calls count as
use (`--wait`'s polling does), so a box left alone is paused at its idle
TTL (default 1h) and the command with it; `--wait` then says the box is
paused and to `boxctl resume` it. Give `--detach` a longer `--idle-ttl`
(10m to 720h, set first) for a long unattended run. `boxctl exec -T` has the
same 5m cap and is refused above it before a box is created.

## `port-forward`

`boxctl port-forward <name> [LOCAL:]REMOTE [...]` listens on
`127.0.0.1:LOCAL` (`--address` to change; `:REMOTE` picks a free local
port) and, for **each** accepted connection, opens
`wss://.../api/vms/{name}/port/{REMOTE}` with the personal token on the
upgrade request -- no ticket, since a browser page load opens dozens of
connections and a ticket per socket would double the round trips.
`boxctl-vms` has the box's host agent dial the port and relays raw bytes
in binary WebSocket messages both ways. Each new connection pays that
rendezvous (a few round trips to the controller), so it's for your own
traffic, not for serving the public. If nothing in the box is listening,
the far end closes with the dial error as its reason and this prints it
(`my-box:3000: dial tcp ...: connection refused`) -- the connection is
dropped, the forward keeps running. Traffic through a forward counts as
using the box for idle auto-pause.

## `expose`

`boxctl expose <name> <port>` asks `boxctl-vms` to put that port on the
internet (`POST /api/vms/{name}/ingress`) and prints the HTTPS URL it
assigned -- `https://<name>-<8 random characters>.boxctl.app`. The URL
is chosen by the server, stays the same for as long as the port is
exposed (across pause and resume), and is never reused after
`boxctl unexpose`. `boxctl expose <name>` with no port lists a box's
URLs; `-o json` works on both.

Public URLs are free on every plan, up to five per account across all
its boxes; past that the server refuses with "an account can have at
most 5 public URLs" until one is removed. (If the server is ever set to
limit them to some plans, `expose` says so and points at
`port-forward`; listing and `unexpose` keep working either way.)

Where `port-forward` is for your own traffic, this is for everyone
else's: by default anyone with the URL can reach the port, with no login
in front of it. The URL is hard to guess, and that is all the protection
there is -- unless you add basic auth (below).

### Basic auth

```bash
boxctl expose my-box 3000 --basic-auth-user demo      # asks for the password, hidden
echo "$PW" | boxctl expose my-box 3000 --basic-auth-user demo --basic-auth-password-stdin
BOXCTL_EXPOSE_PASSWORD=... boxctl expose my-box 3000 --basic-auth-user demo
boxctl expose my-box 3000 --no-basic-auth             # remove it
```

Visitors then get the browser's username/password prompt. The password
is read from the first line of stdin with `--basic-auth-password-stdin`
(which wins), else `BOXCTL_EXPOSE_PASSWORD`, else a hidden prompt on a
terminal (a bad password is refused right after the first entry); there
is no password flag, so it never reaches shell history or `ps`. The same
command on an already-exposed port changes the credentials and keeps the
URL; with neither option they stay as they are. Username: 1-64 of
`A-Za-z0-9._@+-`; password: 8-128 printable ASCII characters, no spaces,
no `{` or `}` (checked locally, and by the server, whose 400 text is shown). A server without its secret key answers 409 to a password,
which `expose` explains. `expose`, `expose ls` and `-o json` show the
protected URLs in an AUTH column (after AGE, only when some URL is protected) / `basic_auth`, `basic_auth_user` (never
the password), and `expose` prints a `curl -u <user> <url>` hint on stderr.

The command waits up to 30 seconds for the URL to report `active`
(`--no-wait` to skip), then prints it on stdout alone, with a one-line
note on stderr. `active` means the route is in place, not that your app
answered -- the two usual reasons a live URL doesn't load are:

- the app listens on `127.0.0.1`. It has to listen on `0.0.0.0`: the
  request reaches the box from its host, not from inside it.
- the app rejects the hostname. Vite, Rails and Django only answer to
  names they know. Allow the public hostname in the app, or pass
  `--host-header localhost:3000` so requests arrive under that name.

HTTP, WebSocket and server-sent events work; other TCP protocols don't.
Uploads over 100 MB and responses that take more than 100 seconds to
start are cut off before they reach the box. A paused box's URL shows a
"not available" page and comes back when the box resumes; visitors
count as using the box, so it isn't auto-paused while people are on it.

## Development

```bash
go build -o boxctl .
go vet ./...
gofmt -l .
go test ./...
```

See [AGENTS.md](AGENTS.md) for how the code is organised.

### Project layout

```
main.go                 Entry point, delegates to cmd.Execute()
cmd/                     Cobra subcommands (login/logout/ls/images/sizes/create/rm/pause/resume/ssh/port-forward/expose/version),
                         plus box-name tab completion (complete.go)
internal/client/         HTTP client for boxctl-vms's /api/vms* and /api/images routes
internal/config/         ~/.boxctl/config.json read/write
claude-plugin/           Claude Code plugin: route Bash to a box (see "Claude Code plugin")
.claude-plugin/          Marketplace manifest listing that plugin
docs/media/              Screen recordings (terminal-output-preview: spinners and colours, PR #75)
```

### Releasing

Push a `vX.Y.Z` tag and `.github/workflows/release.yml` does the rest on
a GitHub-hosted runner: `scripts/release-build.sh` builds Linux, macOS
(unsigned) and Windows binaries for amd64 and arm64 into archives with
`checksums.txt`, the checksums are GPG-signed, and the GitHub release is
created. Edge builds (`edge.yml`) use the same script.
`make release-snapshot` builds the same artifacts locally (unsigned,
into `dist/`).


## License

The boxctl CLI and its Claude Code plugin are licensed under the
[Apache License 2.0](LICENSE). Copyright 2026 Crash Code B.V.
