package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/cdalar/onctl/pkg/backlog"
	client "github.com/cdalar/onctl/pkg/boxesapi"
	"github.com/spf13/cobra"

	boxrun "github.com/cdalar/onctl/pkg/run"
)

// boxctl claude --repo owner/name [--task "..."]: no local copy. A new box,
// the repository's default branch cloned from GitHub onto a branch of its
// own (boxctl/<slug>-<id>), and Claude started in it -- attached, or with
// --task unattended: `claude -p` in a detached session (tmux or herdr, mux.start), whose runner
// script opens nothing itself but records how the run ended
// (<goalDir>/status.json: running, done or failed, and the PR's URL) beside
// the log. Claude opens the pull request with gh.
//
// --repo can be given more than once (or comma-separated). The clones then
// sit side by side under boxWorkspace, Claude starts in that parent
// directory, every repository gets the same new branch, and a task ends in
// one pull request per repository Claude changed.
//
// The box also reports that status to the server over vsock
// (boxctl-status), which keeps it as the box's run_status: `boxctl claude
// status`, `claude ls` and `boxctl ls` read it from there, never from the
// box (claudegoalstatus.go). `boxctl claude logs` reads the file.
//
// The run outlives the terminal and ends in a pull request, so it needs
// the GitHub token stored on the box: an unattended run refuses --github off.

const boxGoalsDir = "/root/.boxctl/goals"

// boxWorkspace is the parent directory of the clones when there is more than
// one repository; a single one is cloned straight to /root/<name>.
const boxWorkspace = "/root/workspace"

var repoPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// parseRepo splits owner/name, accepting a trailing .git.
func parseRepo(s string) (owner, name string, err error) {
	s = strings.TrimSuffix(strings.TrimSpace(s), ".git")
	if !repoPattern.MatchString(s) {
		return "", "", fmt.Errorf("--repo %q: use owner/name", s)
	}
	owner, name, _ = strings.Cut(s, "/")
	return owner, name, nil
}

// parseRepos parses every --repo value, dropping repeats. Two repositories
// with the same name (a/x, b/x) would be cloned to the same directory, so
// that is refused up front rather than halfway through cloning.
func parseRepos(specs []string) ([]string, error) {
	var repos []string
	owners := map[string]string{} // name -> owner
	for _, spec := range specs {
		owner, name, err := parseRepo(spec)
		if err != nil {
			return nil, err
		}
		if prev, ok := owners[name]; ok {
			if prev == owner {
				continue
			}
			return nil, fmt.Errorf("--repo: %s/%s and %s/%s would both be cloned to a directory called %s", prev, name, owner, name, name)
		}
		owners[name] = owner
		repos = append(repos, owner+"/"+name)
	}
	return repos, nil
}

// repoDirs is where each repository is cloned on the box, and the directory
// Claude starts in: the one clone itself, or the workspace holding them all.
func repoDirs(repos []string) (dirs []string, workDir string) {
	for _, r := range repos {
		_, name, _ := strings.Cut(r, "/")
		if len(repos) == 1 {
			dirs = append(dirs, path.Join("/root", name))
		} else {
			dirs = append(dirs, path.Join(boxWorkspace, name))
		}
	}
	if len(repos) == 1 {
		return dirs, dirs[0]
	}
	return dirs, boxWorkspace
}

var branchUnsafe = regexp.MustCompile(`[^a-z0-9]+`)

// checkRepoFlags checks what --repo/--task can't be combined with, before
// anything is done. conflicts names the other flags that were given.
func checkRepoFlags(task, github string, conflicts []string) error {
	if len(conflicts) > 0 {
		return fmt.Errorf("--repo/--task can't be combined with %s", strings.Join(conflicts, ", "))
	}
	if task != "" && github != githubStore {
		return fmt.Errorf(`--task needs a GitHub token on the box to push its branch and open the pull request, so it can't run with --github %s.
Leave --github at store: the box gets BOXCTL_GITHUB_TOKEN -- ideally a fine-grained token for just the repository (or repositories) involved, with Contents and Pull requests read/write and an expiry (https://github.com/settings/personal-access-tokens/new) -- or else the token gh has on this machine`, github)
	}
	return nil
}

// taskMinWords is how many words --task needs at least. --task used to name
// a worktree (now --workspace), so `--task auth` from that habit would
// start an unattended run told only "auth"; a real task description is
// longer than that.
const taskMinWords = 3

// checkTaskText refuses a --task too short to be a task description.
// Only a --task typed on the command line is checked: the backlog's runs
// (--backlog-item) pass the backlog's text (or a follow-up's own prompt),
// and the tui (--task-typed=false) asks for a task, so whatever is typed
// there is meant as one -- an old --task habit can't reach it.
func checkTaskText(task string) error {
	if task == "" || claudeBacklogItem != 0 || !claudeTaskTyped {
		return nil
	}
	if n := len(strings.Fields(task)); n < taskMinWords {
		return fmt.Errorf("--task %q: describe the task for Claude in at least %d words (it runs unattended and ends in a pull request); for a worktree of its own, use --workspace %s", task, taskMinWords, task)
	}
	return nil
}

// issueGoal is the task for resolving issue number of repo, plus any extra
// instructions. Claude reads the issue itself, with the token the box has.
func issueGoal(repo string, number int, extra string) string {
	g := fmt.Sprintf("Resolve GitHub issue #%d of %s. Read it, and its comments, with gh issue view %d --repo %s --comments; implement what it asks for, and put \"Closes #%d\" in the pull request's body.", number, repo, number, repo, number)
	if extra = strings.TrimSpace(extra); extra != "" {
		g += "\n\n" + extra
	}
	return g
}

// goalPrompt is what Claude is told: the goal, then how the run ends. dirs
// are the clones of repos (parallel slices); with more than one, Claude is in
// the directory above them. Claude pushes and writes each pull request to
// a file (prFiles) and the runner opens it, so the agent's instructions
// don't depend on the forge or its CLI.
func goalPrompt(goal string, repos, dirs []string, branch, goalDir string) string {
	files := prFiles(goalDir, dirs)
	if len(repos) == 1 {
		return goal + `

---
You're running unattended on a box, in a clone of ` + repos[0] + ` on the new branch ` + branch + `; nobody can answer questions, so make reasonable decisions and say what you assumed. When the task is done: commit your work, push the branch (git push -u origin ` + branch + `), and write the pull request to ` + files[0] + `: its title on the first line, a blank line, then its body. The body must contain the task above, word for word, under "## Task", and a summary of what you changed and anything left undone under "## Summary". Don't open the pull request yourself: it's opened from that file once you finish. If you can't get anywhere, don't push or write the file: say why in your final answer.`
	}
	var list []string
	for i, r := range repos {
		list = append(list, "- "+r+", in "+dirs[i]+"; its pull request goes in "+files[i])
	}
	return goal + `

---
You're running unattended on a box, in a directory that holds a clone of each of these repositories, every one on the new branch ` + branch + `:
` + strings.Join(list, "\n") + `

Nobody can answer questions, so make reasonable decisions and say what you assumed. Change only the repositories the task needs. When the task is done, for each repository you changed: commit your work, push the branch (git -C <its directory> push -u origin ` + branch + `), and write its pull request to the file listed with it: the title on the first line, a blank line, then the body. Each body must contain the task above, word for word, under "## Task", and under "## Summary" what you changed in that repository and anything left undone; when the change spans repositories, also say which others it changes. Don't open the pull requests yourself: they're opened from those files once you finish. Leave a repository you didn't change alone: no commit, no push, no file. If you can't get anywhere, don't push or write any file: say why in your final answer.`
}

// prFiles is where Claude writes the pull request for each of dirs: pr.md
// in goalDir for one repository, pr-<its directory's name>.md for several.
func prFiles(goalDir string, dirs []string) []string {
	if len(dirs) <= 1 {
		return []string{goalDir + "/pr.md"}
	}
	files := make([]string, len(dirs))
	for i, d := range dirs {
		files[i] = goalDir + "/pr-" + path.Base(d) + ".md"
	}
	return files
}

// goalRun is one unattended run.
type goalRun struct {
	dir, branch string
	repoDirs    []string // the clones to look for pull requests in; dir itself if empty
	goalDir     string   // where its prompt, log and status live
	envFile     string   // secrets to source and delete first
	args        []string // extra arguments for claude
	gh          string   // gh to ask about the pull request; "" for the box's
}

// runnerScript is the shell script the session runs: pick up the credentials, run
// claude -p to the end, then find the pull request on the branch in each
// repository -- opening it from the file Claude wrote (prFiles) if Claude
// pushed the branch and there's none yet -- and write down how it went.
// status.json's pr_url is the first pull request, pr_urls all of them.
func (g goalRun) runnerScript() string {
	gh := `gh=/usr/bin/gh; [ -x "$gh" ] || gh=gh`
	if g.gh != "" {
		gh = "gh=" + shellQuote(g.gh)
	}
	repoDirs := g.repoDirs
	if len(repoDirs) == 0 {
		repoDirs = []string{g.dir}
	}
	var prFor []string
	for i, f := range prFiles(g.goalDir, repoDirs) {
		prFor = append(prFor, "pr_for "+shellQuote(repoDirs[i])+" "+shellQuote(f))
	}
	var extra []string
	for _, a := range g.args {
		extra = append(extra, shellQuote(a))
	}
	return `#!/bin/sh
f=` + shellQuote(g.envFile) + `
if [ -f "$f" ]; then . "$f"; rm -f "$f"; fi
PATH="$HOME/.local/bin:$PATH"; export PATH
# Claude refuses --dangerously-skip-permissions as root unless it's told it's in a sandbox -- which a box is.
IS_SANDBOX=1; export IS_SANDBOX
d=` + shellQuote(g.goalDir) + `
` + gh + `
first=""; urls=""
status() { # status error
  printf '{"status":"%s","branch":"%s","pr_url":"%s","pr_urls":[%s],"error":"%s","updated":"%s"}\n' "$1" ` + shellQuote(g.branch) + ` "$first" "$urls" "$2" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" >"$d/status.json.tmp" && mv "$d/status.json.tmp" "$d/status.json"
  # And to the control plane, over the box's vsock device, if the image
  # can (boxctl-vms's images/claude-agent/boxctl-status): best effort, in
  # the background, waited for at the end. It re-reads the file under a
  # lock, so the last report through is the newest.
  if command -v boxctl-status >/dev/null; then setsid boxctl-status "$d/status.json" >>"$d/status-report.log" 2>&1 </dev/null & fi
}
cd ` + shellQuote(g.dir) + ` || { status failed "no project directory"; exit 1; }
status running ""
claude -p "$(cat "$d/prompt.txt")" --dangerously-skip-permissions --output-format stream-json --verbose ` + strings.Join(extra, " ") + ` >>"$d/claude.log" 2>&1
rc=$?
# pr_for dir file: the pull request on the branch in dir, opened from file
# (or from the commits, with no file) when the run went well, the branch
# is pushed and it has none yet. A follow-up's is there already.
pr_for() {
  u=$(cd "$1" 2>/dev/null && "$gh" pr list --head ` + shellQuote(g.branch) + ` --state all --json url --jq '.[0].url' 2>/dev/null)
  if [ -z "$u" ] && [ "$rc" -eq 0 ] && git -C "$1" ls-remote --exit-code --heads origin ` + shellQuote(g.branch) + ` >/dev/null 2>&1; then
    if [ -s "$2" ]; then
      tail -n +3 "$2" >"$2.body"
      u=$(cd "$1" && "$gh" pr create --head ` + shellQuote(g.branch) + ` --title "$(head -n 1 "$2")" --body-file "$2.body" 2>>"$d/pr.log" | tail -n 1)
    else
      u=$(cd "$1" && "$gh" pr create --head ` + shellQuote(g.branch) + ` --fill 2>>"$d/pr.log" | tail -n 1)
    fi
  fi
  if [ -n "$u" ]; then [ -n "$first" ] || first=$u; urls="$urls${urls:+,}\"$u\""; fi
}
` + strings.Join(prFor, "\n") + `
if [ "$rc" -ne 0 ]; then status failed "claude exited with status $rc"
elif [ -z "$first" ]; then status failed "claude finished without a pull request: it pushed nothing, or opening one failed ($d/pr.log)"
else status done ""
fi
# Let the reports finish before the session ends: the multiplexer hangs up on the
# session's process group when this exits, which can catch the last
# boxctl-status before setsid has moved it out -- the final report was
# lost that way. Seconds usually; the sender gives up after two minutes.
wait
`
}

// reposToUse is the --repo values, or this directory's GitHub repository.
func reposToUse() ([]string, error) {
	if len(claudeRepos) > 0 {
		return parseRepos(claudeRepos)
	}
	dir, err := projectDir()
	if err != nil {
		return nil, err
	}
	if repo := boxrun.GitHubRepo(dir); repo != "" {
		return []string{repo}, nil
	}
	return nil, fmt.Errorf("--task/--issue needs a repository: pass --repo owner/name, or run it in a git repository whose origin is on GitHub (%s isn't)", dir)
}

// goalPauseWhenDone is how long a goal's box may go unused once its run
// has finished before the server pauses it (boxctl-vms's
// boxctl.pause-when-done label), so a box someone is looking into isn't
// paused under them.
const goalPauseWhenDone = "10m"

// newBoxLabels, when set, are the labels ensureClaudeBox gives a box it
// creates: runRepo's, for its run box.
var newBoxLabels map[string]string

// newBoxImage, when set, is the image ensureClaudeBox gives that box,
// and newBoxImageWhy what decided it: runRepo's, chosen from the local
// project or the repository's root files.
var (
	newBoxImage    string
	newBoxImageWhy string
)

// runLabels mark a --repo or --task run's box for the server
// (boxctl-vms's labels), so claude ls finds it -- and the repository,
// branch and issue it's for -- without guessing from its name or
// reaching into it. kind is an unattended run's (runs.go), labeling
// boxctl.run with it, "" for an attended --repo run. An unattended run's
// also asks the server to pause it once the run has finished and nobody
// has used it for goalPauseWhenDone: nothing else will, `claude ls` and
// `logs` only read.
func runLabels(kind string, repos []string, branch string, issue int) map[string]string {
	labels := map[string]string{"boxctl.run": "repo", "boxctl.agent": agent.name, "boxctl.branch": branch}
	if kind != "" {
		labels["boxctl.run"] = kind
		labels["boxctl.pause-when-done"] = goalPauseWhenDone
	}
	// A label value is at most 255 characters; a workspace of that many
	// repositories goes without.
	if r := strings.Join(repos, ","); len(r) <= 255 {
		labels["boxctl.repo"] = r
	}
	if issue > 0 {
		labels["boxctl.issue"] = strconv.Itoa(issue)
	}
	return labels
}

// unattendedRunKind is the kind of the unattended run this command
// starts: the hidden --run-kind's (the backlog's follow-ups), else change
// on --pr's branch, else code.
func unattendedRunKind() (string, error) {
	switch {
	case claudeRunKind != "":
		if !unattendedKind(claudeRunKind) {
			return "", fmt.Errorf("--run-kind %q: not an unattended run's kind", claudeRunKind)
		}
		return claudeRunKind, nil
	case claudePR != 0:
		return string(backlog.Change), nil
	}
	return string(backlog.Code), nil
}

// sessionLabels mark a box an interactive run creates: kind is
// "session" for an ephemeral run's box, "box" for the project's own
// (--keep, --box, --workspace). boxctl.project is the local directory the box
// holds, at the same path, so claude ls can tell a project's run boxes
// from the list alone -- by name, a boxctl-web box looks like boxctl's --
// instead of reaching into each one to read its project marker.
func sessionLabels(kind, dir, branch string) map[string]string {
	labels := map[string]string{"boxctl.run": kind, "boxctl.agent": agent.name}
	if len(dir) <= 255 {
		labels["boxctl.project"] = dir
	}
	if repo := boxrun.GitHubRepo(dir); repo != "" {
		labels["boxctl.repo"] = repo
	}
	if branch != "" {
		labels["boxctl.branch"] = branch
	}
	return labels
}

func runRepo(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	if len(claudeRepos) == 0 && claudeTask == "" && claudeIssue == 0 {
		return errors.New("nothing to do")
	}
	if claudeIssue < 0 {
		return fmt.Errorf("--issue %d: use an issue number", claudeIssue)
	}
	var conflicts []string
	for flag, set := range map[string]bool{
		"--workspace": claudeWorkspace != "", "--own-box": claudeOwnBox, "--handoff": claudeHandoff != "",
		"--prompt": claudePrompt != "", "--project": claudeProject != "" && len(claudeRepos) > 0,
	} {
		if set {
			conflicts = append(conflicts, flag)
		}
	}
	if claudeTask != "" || claudeIssue != 0 {
		if claudeDetach {
			conflicts = append(conflicts, "--detach (a task always runs detached)")
		}
	}
	repos, err := reposToUse()
	if err != nil {
		return err
	}
	// goal is what Claude is asked to do unattended; "" for an attended run.
	goal, slugText := claudeTask, claudeTask
	if claudeIssue != 0 {
		if len(repos) != 1 {
			return errors.New("--issue is an issue of one repository: pass a single --repo")
		}
		goal = issueGoal(repos[0], claudeIssue, claudeTask)
		slugText = fmt.Sprintf("issue %d", claudeIssue)
	}
	if err := checkRepoFlags(goal, claudeGitHub, conflicts); err != nil {
		return err
	}
	if err := checkPRFlags(claudePR, repos, claudeIssue); err != nil {
		return err
	}
	if claudePR != 0 && claudeTask == "" {
		slugText = fmt.Sprintf("pr %d", claudePR)
	}
	model, args, err := chooseModel(args)
	if err != nil {
		return err
	}
	// Every run here starts a new session, attended or not.
	announceModel(model)
	args = append(model.args(), args...)
	switch claudeGitHub {
	case githubStore, githubOff:
	default:
		return fmt.Errorf("--github must be %s or %s", githubStore, githubOff)
	}
	dirs, workDir := repoDirs(repos)
	// A box with several repositories is named for the workspace, not for one of them.
	namePrefix := "workspace"
	if len(repos) == 1 {
		_, namePrefix, _ = strings.Cut(repos[0], "/")
	}
	// An unattended run's box says so, so claude ls finds it from anywhere.
	if goal != "" {
		namePrefix = goalBoxPrefix + namePrefix
	}

	// Everything that can fail fails before a box is made.
	env, apiKey, err := claudeEnv(claudeAuth)
	if err != nil {
		return err
	}
	if goal != "" && env == "" {
		return errors.New("a task runs without you, so Claude can't log in on the box with /login: run boxctl claude login once, or use --claude-auth api-key")
	}
	// A task's words name the box and branch; without one, an
	// adjective-noun pair does. --box names the box, not the branch.
	gen, err := newBoxName(ctx, namePrefix, slugText)
	if err != nil {
		return err
	}
	id, name := gen.id, gen.box()
	if claudeBox != "" {
		name = claudeBox
	}
	token := ""
	if claudeGitHub == githubStore {
		if token, err = readGitHubToken(ctx); err != nil {
			return err
		}
	}
	branch := gen.branch()
	if claudePR != 0 {
		// The pull request's branch, not a new one; checked before any box.
		if branch, err = prBranch(ctx, repos[0], claudePR, token); err != nil {
			return err
		}
	}
	kind := ""
	if goal != "" {
		if kind, err = unattendedRunKind(); err != nil {
			return err
		}
	}
	newBoxLabels = runLabels(kind, repos, branch, claudeIssue)
	if claudePR != 0 {
		newBoxLabels["boxctl.pr"] = strconv.Itoa(claudePR)
	}
	if claudeBacklogItem != 0 {
		newBoxLabels["boxctl.backlog"] = strconv.Itoa(claudeBacklogItem)
	}

	localDir := ""
	if len(claudeRepos) == 0 {
		localDir, _ = projectDir() // reposToUse found the repository there
	}
	newBoxImage, newBoxImageWhy = runImage(ctx, newClient(), localDir, repos, token)

	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	gh := boxrun.GitHubOff
	if claudeGitHub == githubStore {
		gh = boxrun.GitHubStore
	}
	s, err := boxrun.Open(ctx, &claudeBoxes{c: newClient()}, boxrun.Options{
		// DirSet: the repositories are the project, whatever --box holds.
		Repos: repos, DirSet: true, Box: name,
		Create: true, Spec: claudeSpec(cmd.Flags().Changed("idle-ttl")),
		Branch: branch, BranchExists: claudePR != 0,
		Agent: agent.runAgent(), Mux: mux, MuxSet: muxExplicit,
		GitHub: gh, GitHubSet: true,
		GitHubToken: func(string, string) (string, error) { return token, nil },
		Env:         env, APIKey: apiKey, Args: args, Detach: claudeDetach,
		// An attended run's box goes when it ends, once its work is on
		// GitHub; an unattended run's stays until the server pauses it.
		Ephemeral: goal == "" && ephemeralRun(),
		// The harness goes on top of your configuration; rules that
		// didn't arrive end the run.
		Configure: func(ctx context.Context, box *boxSSH) error { return applyHarness(ctx, box) },
		Command:   "boxctl " + agent.name, Destroy: "boxctl rm",
		Progress: &progressLines{}, Terminal: terminal,
	})
	if err != nil {
		return err
	}
	// Until Claude is running, a box this run made holds nothing of
	// yours: if setting it up fails (a mistyped --repo, say), it's deleted
	// rather than left idle -- with no run on it, it never reports the
	// status the server's reaper waits for.
	started := false
	defer func() {
		if started || !s.Created {
			s.End()
			return
		}
		s.Box.Close()
		discardBox(s.Name)
	}()
	if !s.Created {
		relabelModel(ctx, name)
	}
	sp := startSpinner("Setting up " + bold(name))
	if err := s.Prepare(ctx); err != nil {
		sp.end("")
		return err
	}
	sp.finish(bold(name) + " is ready")

	if goal == "" {
		started = true
		return s.Start(ctx)
	}

	sess := boxrun.NewWorkspace(workDir, "")
	sess.Session = agent.name + "-goal-" + id
	g := goalRun{dir: workDir, repoDirs: dirs, branch: branch, goalDir: boxGoalsDir + "/" + id, envFile: sess.EnvFile(), args: args}
	if err := boxrun.StageEnv(ctx, s.Box, sess, env); err != nil {
		return fmt.Errorf("passing Claude its credentials: %w", err)
	}
	prompt := goalPrompt(goal, repos, dirs, branch, g.goalDir)
	if claudePR != 0 {
		prompt = prGoalPrompt(goal, repos[0], claudePR, branch)
	}
	if err := s.Box.Run(ctx, "umask 077 && mkdir -p "+shellQuote(g.goalDir)+" && cat >"+shellQuote(g.goalDir+"/prompt.txt"), strings.NewReader(prompt)); err != nil {
		return fmt.Errorf("writing the task on %s: %w", name, err)
	}
	if err := s.Box.Run(ctx, "cat >"+shellQuote(g.goalDir+"/run.sh")+" && ln -sfn "+shellQuote(g.goalDir)+" "+boxGoalsDir+"/latest", strings.NewReader(g.runnerScript())); err != nil {
		return fmt.Errorf("writing the runner on %s: %w", name, err)
	}
	if err := s.Box.Run(ctx, s.Mux.Start(sess, "sh "+shellQuote(g.goalDir+"/run.sh"), true), nil); err != nil {
		return fmt.Errorf("starting Claude on %s: %w", name, err)
	}
	started = true
	if len(repos) > 1 {
		fmt.Printf("Repos:  %s\n", strings.Join(repos, ", "))
	}
	fmt.Printf("Box:    %s\nBranch: %s\nLogs:   boxctl claude logs %s [-f]\nStatus: boxctl claude status %s [--wait]\n", name, branch, name, name)
	return nil
}

// --- boxctl claude status -------------------------------------------------

var claudeStatusWait bool

var claudeStatusCmd = &cobra.Command{
	Use:   "status <box>",
	Short: "Show how a --task run on a box is going, without connecting to it",
	Long: `Prints the box's row from claude ls: its state, how its task is going,
when that last changed, its branch and its pull request -- from what the
box reports to the server, so it works on a paused box too.

--wait waits for the task to finish, then exits 0 if it's done and 1 if
it failed, so a script can wait for a run:

  boxctl claude status --wait goal-boxctl-fix-login-a1b2 && echo merged`,
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: completeBoxName,
	RunE: claudeAgent.runs(func(cmd *cobra.Command, args []string) error {
		return goalStatusOf(cmd.Context(), args[0], claudeStatusWait)
	}),
}

func init() {
	claudeStatusCmd.Flags().BoolVar(&claudeStatusWait, "wait", false, "wait for the task to finish; exit 1 if it failed")
	claudeCmd.AddCommand(claudeStatusCmd)
}

// goalStatusPoll is how often status --wait lists the boxes again. A box
// reports within a second of a change (boxctl-vms's run-status.md).
var goalStatusPoll = 5 * time.Second

func goalStatusOf(ctx context.Context, name string, wait bool) error {
	c := newClient()
	var sp *spinner
	stop := func() {
		if sp != nil {
			sp.end("")
			sp = nil
		}
	}
	defer stop()
	for {
		vms, err := c.List(ctx)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(vms, func(vm client.VM) bool { return vm.Name == name })
		if i < 0 {
			return fmt.Errorf("no box %s", name)
		}
		vm := vms[i]
		st, err := parseGoalStatus(vm.RunStatus)
		switch {
		case err != nil:
			return fmt.Errorf("%s: %w", name, err)
		case !wait || (st != nil && st.finished()):
			stop()
			printRunStatus(vm)
			if wait && st.Status == "failed" {
				return fmt.Errorf("%s's task failed%s", name, goalError(st))
			}
			return nil
		case st == nil && !unattendedBox(vm):
			return fmt.Errorf("%s isn't running a task", name)
		case st == nil:
			return fmt.Errorf("%s reports no run status (an image from before boxctl-status)\nboxctl claude logs -f %s follows it on the box", name, name)
		}
		msg := fmt.Sprintf("Waiting for %s's task (%s)", name, st.Status)
		if sp == nil {
			sp = startSpinner(msg)
		} else {
			sp.setDetail(msg)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(goalStatusPoll):
		}
	}
}

// goalError is ": <error>" for a failed run that said why, "" otherwise.
func goalError(st *goalStatus) string {
	if st.Error == "" {
		return ""
	}
	return ": " + st.Error
}

// --- boxctl claude logs ---------------------------------------------------

var claudeLogsFollow, claudeLogsRaw bool

var claudeLogsCmd = &cobra.Command{
	Use:   "logs <box>",
	Short: "Show how a --task run on a box is going",
	Long: `Prints the status of the box's latest --task run (running, done or failed,
and the pull request's URL), then its log: what Claude said and did, one
step per line (--raw for Claude's JSON lines).
-f keeps following it until the run ends.`,
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: completeBoxName,
	RunE: claudeAgent.runs(func(cmd *cobra.Command, args []string) error {
		return goalLogs(cmd.Context(), args[0], claudeLogsFollow)
	}),
}

func init() {
	claudeLogsCmd.Flags().BoolVarP(&claudeLogsFollow, "follow", "f", false, "keep following the log until the run ends")
	claudeLogsCmd.Flags().BoolVar(&claudeLogsRaw, "raw", false, "print the log as Claude's JSON lines")
	claudeCmd.AddCommand(claudeLogsCmd)
}

func goalLogs(ctx context.Context, name string, follow bool) error {
	box, _, err := connectClaudeBox(ctx, name, "", false, false)
	if err != nil {
		return err
	}
	defer box.Close()
	var out io.Writer = os.Stdout
	var fm *logFormatter
	if !claudeLogsRaw {
		fm = &logFormatter{w: os.Stdout, color: useColor()}
		out = fm
	}
	err = box.StreamTo(ctx, logsScript(follow), out)
	if fm != nil {
		if ferr := fm.Flush(); err == nil {
			err = ferr
		}
	}
	return err
}

// logsScript prints the latest goal's status and log. Following, it
// stops once the run has ended, with the status it ended with.
func logsScript(follow bool) string {
	d := boxGoalsDir + "/latest"
	s := `[ -d ` + d + ` ] || { echo "no --task run on this box" >&2; exit 1; }
cat ` + d + `/status.json 2>/dev/null
`
	if !follow {
		return s + `exec tail -n 200 ` + d + `/claude.log`
	}
	return s + `tail -n 200 -f ` + d + `/claude.log & t=$!
while [ ! -f ` + d + `/status.json ] || grep -q '"status":"running"' ` + d + `/status.json; do sleep 5; done
sleep 1; kill $t 2>/dev/null; wait $t 2>/dev/null
echo; cat ` + d + `/status.json`
}
