package cmd

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	boxrun "github.com/cdalar/onctl/pkg/run"
)

func TestParseRepo(t *testing.T) {
	for in, want := range map[string]string{"cdalar/boxctl": "cdalar/boxctl", "a/b.git": "a/b", " o/n-1_x.y ": "o/n-1_x.y"} {
		o, n, err := parseRepo(in)
		if err != nil || o+"/"+n != want {
			t.Errorf("parseRepo(%q) = %s/%s, %v", in, o, n, err)
		}
	}
	for _, in := range []string{"", "boxctl", "a/b/c", "a/", "/b", "a b/c", "https://github.com/a/b"} {
		if _, _, err := parseRepo(in); err == nil {
			t.Errorf("parseRepo(%q) succeeded", in)
		}
	}
}

func TestCheckRepoFlags(t *testing.T) {
	if err := checkRepoFlags("", githubOff, nil); err != nil {
		t.Errorf("--repo alone with off: %v", err)
	}
	if err := checkRepoFlags("do it", githubStore, nil); err != nil {
		t.Errorf("goal with store: %v", err)
	}
	err := checkRepoFlags("do it", githubOff, nil)
	if err == nil || !strings.Contains(err.Error(), "--github off") || !strings.Contains(err.Error(), "BOXCTL_GITHUB_TOKEN") {
		t.Errorf("goal with off: %v", err)
	}
	if err := checkRepoFlags("", githubStore, []string{"--workspace", "--handoff"}); err == nil || !strings.Contains(err.Error(), "--workspace, --handoff") {
		t.Errorf("conflicts: %v", err)
	}
}

func TestGoalPrompt(t *testing.T) {
	p := goalPrompt("fix the bug", []string{"o/n"}, []string{"/root/n"}, "boxctl/fix-the-bug-ab12cd", "/root/.boxctl-goals/x")
	for _, want := range []string{"fix the bug\n", "o/n", "git push -u origin boxctl/fix-the-bug-ab12cd", "/root/.boxctl-goals/x/pr.md", "word for word", "Don't open the pull request yourself"} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt lacks %q:\n%s", want, p)
		}
	}
	// The runner opens it: the agent needs no forge CLI.
	if strings.Contains(p, "gh pr create") {
		t.Errorf("the agent is told to open the pull request:\n%s", p)
	}
}

func TestCloneScript(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	root := t.TempDir()
	origin := filepath.Join(root, "origin")
	run(t, root, "git", "init", "-q", "-b", "main", origin)
	write(t, filepath.Join(origin, "a.txt"), "a")
	run(t, origin, "git", "-c", "user.name=t", "-c", "user.email=t@t", "add", ".")
	run(t, origin, "git", "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "init")

	// Cloned from a local repository rather than GitHub.
	dir := filepath.Join(root, "box", "n")
	script := boxrun.CloneScript(origin, dir, "boxctl/x-ab12cd")
	if out, err := exec.Command("sh", "-c", script).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	head, err := exec.Command("git", "-C", dir, "rev-parse", "--abbrev-ref", "HEAD").Output()
	if err != nil || strings.TrimSpace(string(head)) != "boxctl/x-ab12cd" {
		t.Errorf("HEAD = %q, %v", head, err)
	}
	if out, err := exec.Command("sh", "-c", script).CombinedOutput(); err == nil || !strings.Contains(string(out), "already exists") {
		t.Errorf("second clone: %v %s", err, out)
	}
}

// goalOutcome runs a goal's runner script with a claude and a gh that
// behave as given, and returns status.json and the staged env file's fate.
func goalOutcome(t *testing.T, claude, gh string) (status, log string, envLeft bool) {
	t.Helper()
	return goalOutcomeIn(t, t.TempDir(), "", claude, gh)
}

// goalOutcomeIn is goalOutcome in root, with binDir (if any) first on
// PATH.
func goalOutcomeIn(t *testing.T, root, binDir, claude, gh string) (status, log string, envLeft bool) {
	t.Helper()
	home, project := filepath.Join(root, "home"), filepath.Join(root, "project")
	goalDir := filepath.Join(root, "goal")
	for _, d := range []string{filepath.Join(home, ".local", "bin"), project, goalDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	envFile := filepath.Join(root, "env")
	write(t, envFile, "export CLAUDE_CODE_OAUTH_TOKEN=secret\n")
	write(t, filepath.Join(goalDir, "prompt.txt"), "the goal\nline two")
	write(t, filepath.Join(home, ".local", "bin", "claude"), "#!/bin/sh\n"+claude)
	write(t, filepath.Join(root, "gh"), "#!/bin/sh\n"+gh)
	for _, f := range []string{filepath.Join(home, ".local", "bin", "claude"), filepath.Join(root, "gh")} {
		if err := os.Chmod(f, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	g := goalRun{dir: project, branch: "boxctl/x-ab12cd", goalDir: goalDir, envFile: envFile, args: []string{"--model", "opus"}, gh: filepath.Join(root, "gh")}
	c := exec.Command("sh", "-c", g.runnerScript())
	path := "/usr/bin:/bin"
	if binDir != "" {
		path = binDir + ":" + path
	}
	c.Env = []string{"HOME=" + home, "PATH=" + path}
	if out, err := c.CombinedOutput(); err != nil {
		t.Logf("runner: %v %s", err, out)
	}
	s, _ := os.ReadFile(filepath.Join(goalDir, "status.json"))
	l, _ := os.ReadFile(filepath.Join(goalDir, "claude.log"))
	_, statErr := os.Stat(envFile)
	return strings.TrimSpace(string(s)), string(l), statErr == nil
}

func TestGoalRunnerDone(t *testing.T) {
	status, log, envLeft := goalOutcome(t,
		`echo "token=$CLAUDE_CODE_OAUTH_TOKEN sandbox=$IS_SANDBOX cwd=$(basename "$PWD") args=$*"`,
		`echo https://github.com/o/n/pull/7`)
	if !strings.Contains(status, `"status":"done"`) || !strings.Contains(status, `"pr_url":"https://github.com/o/n/pull/7"`) || !strings.Contains(status, `"branch":"boxctl/x-ab12cd"`) {
		t.Errorf("status = %s", status)
	}
	for _, want := range []string{"token=secret", "sandbox=1", "cwd=project", "-p the goal", "--dangerously-skip-permissions", "--model opus"} {
		if !strings.Contains(log, want) {
			t.Errorf("claude's log lacks %q: %s", want, log)
		}
	}
	if envLeft {
		t.Error("the env file wasn't deleted")
	}
}

func TestGoalRunnerFailed(t *testing.T) {
	status, _, _ := goalOutcome(t, `echo trouble; exit 3`, `echo https://github.com/o/n/pull/7`)
	if !strings.Contains(status, `"status":"failed"`) || !strings.Contains(status, "exited with status 3") {
		t.Errorf("claude failed: %s", status)
	}
	status, _, _ = goalOutcome(t, `echo done`, `exit 0`)
	if !strings.Contains(status, `"status":"failed"`) || !strings.Contains(status, `"pr_url":""`) || !strings.Contains(status, "without a pull request") {
		t.Errorf("no PR: %s", status)
	}
}

// runnerIn runs g's runner with a claude and a gh that behave as given,
// returning status.json and what gh was asked to open (its arguments,
// then the body it was given).
func runnerIn(t *testing.T, root string, g goalRun, claude, gh string) (status, created string) {
	t.Helper()
	home := filepath.Join(root, "home")
	if err := os.MkdirAll(filepath.Join(home, ".local", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(g.goalDir, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(g.goalDir, "prompt.txt"), "the goal")
	write(t, filepath.Join(home, ".local", "bin", "claude"), "#!/bin/sh\n"+claude)
	rec := filepath.Join(root, "created")
	write(t, g.gh, "#!/bin/sh\n"+`if [ "$2" = create ]; then echo "$*" >>`+rec+`; for a; do [ -n "$body" ] && { cat "$a" >>`+rec+`; body=; }; [ "$a" = --body-file ] && body=1; done; fi
`+gh)
	for _, f := range []string{filepath.Join(home, ".local", "bin", "claude"), g.gh} {
		if err := os.Chmod(f, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	c := exec.Command("sh", "-c", g.runnerScript())
	c.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "GIT_CONFIG_GLOBAL=" + os.DevNull}
	if out, err := c.CombinedOutput(); err != nil {
		t.Logf("runner: %v %s", err, out)
	}
	s, _ := os.ReadFile(filepath.Join(g.goalDir, "status.json"))
	cr, _ := os.ReadFile(rec)
	return string(s), string(cr)
}

// pushedClone is a clone at root/name of a new origin, on branch, which
// is on origin too if pushed.
func pushedClone(t *testing.T, root, name, branch string, pushed bool) string {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	origin, dir := filepath.Join(root, name+".git"), filepath.Join(root, "ws", name)
	run(t, root, "git", "init", "-q", "--bare", origin)
	run(t, root, "git", "clone", "-q", origin, dir)
	run(t, dir, "git", "checkout", "-q", "-b", branch)
	write(t, filepath.Join(dir, "a.txt"), "a")
	run(t, dir, "git", "add", ".")
	run(t, dir, "git", "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "the change")
	if pushed {
		run(t, dir, "git", "push", "-q", "-u", "origin", branch)
	}
	return dir
}

// The runner opens the pull request Claude wrote down, once Claude has
// pushed its branch: title from the first line, body from the rest. A
// branch that wasn't pushed, a run that failed, or a pull request that's
// there already (a follow-up's) opens nothing.
func TestGoalRunnerOpensThePR(t *testing.T) {
	const branch = "boxctl/x-ab12cd"
	const listNone = `[ "$2" = list ] && exit 0; echo https://github.com/o/n/pull/9`
	writePR := `printf 'Fix the bug\n\n## Task\nthe goal\n\n## Summary\nfixed\n' >"$GOAL/pr.md"`

	root := t.TempDir()
	g := goalRun{dir: pushedClone(t, root, "n", branch, true), branch: branch, goalDir: filepath.Join(root, "goal"), envFile: filepath.Join(root, "none"), gh: filepath.Join(root, "gh")}
	status, created := runnerIn(t, root, g, "GOAL="+g.goalDir+"; "+writePR, listNone)
	if !strings.Contains(status, `"status":"done"`) || !strings.Contains(status, `"pr_url":"https://github.com/o/n/pull/9"`) {
		t.Errorf("status = %s", status)
	}
	if want := "pr create --head " + branch + " --title Fix the bug --body-file " + g.goalDir + "/pr.md.body\n## Task\nthe goal\n\n## Summary\nfixed\n"; created != want {
		t.Errorf("opened:\n%q\nwant:\n%q", created, want)
	}

	// No file: the pull request comes from the commits.
	root = t.TempDir()
	g = goalRun{dir: pushedClone(t, root, "n", branch, true), branch: branch, goalDir: filepath.Join(root, "goal"), envFile: filepath.Join(root, "none"), gh: filepath.Join(root, "gh")}
	if _, created := runnerIn(t, root, g, "true", listNone); created != "pr create --head "+branch+" --fill\n" {
		t.Errorf("without a file: %q", created)
	}

	for name, tc := range map[string]struct {
		pushed     bool
		claude, gh string
	}{
		"not pushed":   {false, writePR, listNone},
		"claude fails": {true, writePR + "; exit 3", listNone},
		"one's there":  {true, writePR, `echo https://github.com/o/n/pull/4`},
	} {
		root := t.TempDir()
		g := goalRun{dir: pushedClone(t, root, "n", branch, tc.pushed), branch: branch, goalDir: filepath.Join(root, "goal"), envFile: filepath.Join(root, "none"), gh: filepath.Join(root, "gh")}
		if _, created := runnerIn(t, root, g, "GOAL="+g.goalDir+"; "+tc.claude, tc.gh); created != "" {
			t.Errorf("%s: opened %q", name, created)
		}
	}
}

// With several repositories each one's pull request is opened from its
// own file, and one Claude didn't push gets none.
func TestGoalRunnerOpensEachRepositorysPR(t *testing.T) {
	const branch = "boxctl/x-ab12cd"
	root := t.TempDir()
	a, b := pushedClone(t, root, "a", branch, true), pushedClone(t, root, "b", branch, false)
	g := goalRun{dir: filepath.Join(root, "ws"), repoDirs: []string{a, b}, branch: branch, goalDir: filepath.Join(root, "goal"), envFile: filepath.Join(root, "none"), gh: filepath.Join(root, "gh")}
	claude := `printf 'In a\n\nbody a\n' >` + g.goalDir + `/pr-a.md; printf 'In b\n\nbody b\n' >` + g.goalDir + `/pr-b.md`
	status, created := runnerIn(t, root, g, claude, `[ "$2" = list ] && exit 0; echo https://github.com/o/$(basename "$PWD")/pull/1`)
	if !strings.Contains(status, `"pr_urls":["https://github.com/o/a/pull/1"]`) {
		t.Errorf("status = %s", status)
	}
	if !strings.Contains(created, "--title In a") || !strings.Contains(created, "body a") || strings.Contains(created, "In b") {
		t.Errorf("opened: %q", created)
	}
}

func TestLogsScript(t *testing.T) {
	if s := logsScript(false); strings.Contains(s, "-f") || !strings.Contains(s, "status.json") {
		t.Error(s)
	}
	if s := logsScript(true); !strings.Contains(s, "tail -n 200 -f "+boxGoalsDir+"/latest/claude.log") {
		t.Error(s)
	}
}

func TestParseRepos(t *testing.T) {
	got, err := parseRepos([]string{"a/x", "b/y.git", "a/x"})
	if err != nil || strings.Join(got, ",") != "a/x,b/y" {
		t.Errorf("parseRepos = %v, %v", got, err)
	}
	if _, err := parseRepos([]string{"a/x", "b/x"}); err == nil || !strings.Contains(err.Error(), "both be cloned") {
		t.Errorf("same name, different owners: %v", err)
	}
	if _, err := parseRepos([]string{"a/x", "nope"}); err == nil {
		t.Error("a bad repo was accepted")
	}
}

func TestRepoDirs(t *testing.T) {
	dirs, work := repoDirs([]string{"o/n"})
	if len(dirs) != 1 || dirs[0] != "/root/n" || work != "/root/n" {
		t.Errorf("one repo: %v %s", dirs, work)
	}
	dirs, work = repoDirs([]string{"o/a", "p/b"})
	if strings.Join(dirs, ",") != boxWorkspace+"/a,"+boxWorkspace+"/b" || work != boxWorkspace {
		t.Errorf("two repos: %v %s", dirs, work)
	}
}

func TestGoalPromptSeveralRepos(t *testing.T) {
	p := goalPrompt("bump it", []string{"o/a", "p/b"}, []string{"/root/workspace/a", "/root/workspace/b"}, "boxctl/bump-ab12cd", "/g")
	for _, want := range []string{"bump it\n", "- o/a, in /root/workspace/a; its pull request goes in /g/pr-a.md", "- p/b, in /root/workspace/b; its pull request goes in /g/pr-b.md", "boxctl/bump-ab12cd", "for each repository you changed", "word for word"} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt lacks %q:\n%s", want, p)
		}
	}
}

// With several repositories the runner asks gh in each clone, and reports
// every pull request it finds.
func TestGoalRunnerSeveralRepos(t *testing.T) {
	root := t.TempDir()
	home, goalDir := filepath.Join(root, "home"), filepath.Join(root, "goal")
	a, b, c := filepath.Join(root, "ws", "a"), filepath.Join(root, "ws", "b"), filepath.Join(root, "ws", "c")
	for _, d := range []string{filepath.Join(home, ".local", "bin"), a, b, c, goalDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(goalDir, "prompt.txt"), "the goal")
	write(t, filepath.Join(home, ".local", "bin", "claude"), "#!/bin/sh\necho ok")
	// gh knows a pull request only in a and c, by the directory it runs in.
	write(t, filepath.Join(root, "gh"), "#!/bin/sh\ncase \"$PWD\" in */a) echo https://github.com/o/a/pull/1;; */c) echo https://github.com/o/c/pull/3;; esac")
	for _, f := range []string{filepath.Join(home, ".local", "bin", "claude"), filepath.Join(root, "gh")} {
		if err := os.Chmod(f, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	g := goalRun{dir: filepath.Join(root, "ws"), repoDirs: []string{a, b, c}, branch: "boxctl/x-ab12cd", goalDir: goalDir, envFile: filepath.Join(root, "none"), gh: filepath.Join(root, "gh")}
	cmd := exec.Command("sh", "-c", g.runnerScript())
	cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("runner: %v %s", err, out)
	}
	s, _ := os.ReadFile(filepath.Join(goalDir, "status.json"))
	for _, want := range []string{`"status":"done"`, `"pr_url":"https://github.com/o/a/pull/1"`, `"pr_urls":["https://github.com/o/a/pull/1","https://github.com/o/c/pull/3"]`} {
		if !strings.Contains(string(s), want) {
			t.Errorf("status lacks %s: %s", want, s)
		}
	}
}

func TestIssueGoal(t *testing.T) {
	g := issueGoal("o/n", 42, "")
	for _, want := range []string{"issue #42 of o/n", "gh issue view 42 --repo o/n --comments", `"Closes #42"`} {
		if !strings.Contains(g, want) {
			t.Errorf("goal lacks %q:\n%s", want, g)
		}
	}
	if strings.HasSuffix(g, "\n") {
		t.Errorf("goal without extra instructions ends in a newline: %q", g)
	}
	if g := issueGoal("o/n", 42, " keep it small \n"); !strings.HasSuffix(g, "\n\nkeep it small") {
		t.Errorf("extra instructions not appended: %q", g)
	}
	// The slug a box and branch get is from "issue N".
	if got := textSlug("issue 42"); got != "issue-42" {
		t.Errorf("textSlug(issue 42) = %q", got)
	}
}

// The runner reports each status to the control plane through the
// image's boxctl-status, handing it status.json -- not a copy, so the
// sender can re-read it (the newest status wins a race).
func TestGoalRunnerReports(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	rec := filepath.Join(root, "reports")
	// setsid too: boxes have it, macOS doesn't.
	write(t, filepath.Join(bin, "setsid"), "#!/bin/sh\nexec \"$@\"\n")
	// A slow sender: the runner must still wait for it.
	write(t, filepath.Join(bin, "boxctl-status"), "#!/bin/sh\nsleep 0.3\necho \"$1 $(cat \"$1\")\" >>"+rec+"\n")
	for _, f := range []string{"setsid", "boxctl-status"} {
		if err := os.Chmod(filepath.Join(bin, f), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	status, _, _ := goalOutcomeIn(t, root, bin, `echo ok`, `echo https://github.com/o/n/pull/7`)
	if !strings.Contains(status, `"status":"done"`) {
		t.Fatalf("status = %s", status)
	}
	// The runner waits for its reports, so both are in by the time it
	// returns: a run that ends must not lose its last one.
	b, _ := os.ReadFile(rec)
	got := string(b)
	lines := strings.Split(strings.TrimSpace(got), "\n")
	if len(lines) != 2 {
		t.Fatalf("reports: %q, want running then done", got)
	}
	for _, l := range lines {
		if !strings.HasPrefix(l, filepath.Join(root, "goal", "status.json")+" {") {
			t.Errorf("report %q: want status.json's path, then its content", l)
		}
	}
	if !strings.Contains(lines[len(lines)-1], `"status":"done"`) {
		t.Errorf("last report %q isn't done", lines[len(lines)-1])
	}
}

func TestSessionLabels(t *testing.T) {
	agent = claudeAgent
	dir := t.TempDir() // not a git repository: no boxctl.repo
	got := sessionLabels("session", dir, "boxctl/fix-a1b2")
	want := map[string]string{"boxctl.run": "session", "boxctl.agent": "claude", "boxctl.project": dir, "boxctl.branch": "boxctl/fix-a1b2"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("sessionLabels = %v, want %v", got, want)
	}
	if got := sessionLabels("box", "/"+strings.Repeat("d", 300), ""); got["boxctl.project"] != "" || got["boxctl.branch"] != "" {
		t.Errorf("sessionLabels of a long dir = %v, want no project or branch", got)
	}
}

func TestRunLabels(t *testing.T) {
	agent = claudeAgent
	got := runLabels("code", []string{"cdalar/onctl-runners"}, "boxctl/issue-29-0ca8", 29)
	want := map[string]string{"boxctl.run": "code", "boxctl.agent": "claude", "boxctl.branch": "boxctl/issue-29-0ca8", "boxctl.repo": "cdalar/onctl-runners", "boxctl.issue": "29", "boxctl.pause-when-done": "10m"}
	if !maps.Equal(got, want) {
		t.Errorf("unattended labels = %v, want %v", got, want)
	}
	got = runLabels("", []string{"o/a", "o/b"}, "boxctl/x-1234", 0)
	if got["boxctl.run"] != "repo" || got["boxctl.repo"] != "o/a,o/b" || got["boxctl.issue"] != "" || got["boxctl.pause-when-done"] != "" {
		t.Errorf("repo labels = %v", got)
	}
	if got = runLabels("", []string{strings.Repeat("o/r", 100)}, "b", 0); got["boxctl.repo"] != "" {
		t.Error("an over-long repo label was set")
	}
}

// --task used to name a worktree (now --workspace): an old-habit
// `--task auth` must not start an unattended run told only "auth".
func TestCheckTaskText(t *testing.T) {
	for _, short := range []string{"auth", "fix auth", "  fix   auth  "} {
		err := checkTaskText(short)
		if err == nil || !strings.Contains(err.Error(), "--workspace") {
			t.Errorf("checkTaskText(%q) = %v, want a refusal pointing at --workspace", short, err)
		}
	}
	for _, ok := range []string{"", "fix the flaky auth test", "make CI pass"} {
		if err := checkTaskText(ok); err != nil {
			t.Errorf("checkTaskText(%q) = %v", ok, err)
		}
	}
	// The backlog's own runs pass its text through whatever its length.
	t.Cleanup(func() { claudeBacklogItem, claudeTaskTyped = 0, true })
	claudeBacklogItem = 3
	if err := checkTaskText("fix"); err != nil {
		t.Errorf("a backlog run's task was refused: %v", err)
	}
	// A task typed in the tui (:repos or :prs, g) was asked for as a task,
	// so a short one such as "review" runs.
	claudeBacklogItem, claudeTaskTyped = 0, false
	if err := checkTaskText("review"); err != nil {
		t.Errorf("a task from the tui was refused: %v", err)
	}
}

// An unattended run's box is labeled with its kind: a backlog follow-up's
// own (--run-kind), else change on a pull request's branch, else code.
func TestUnattendedRunKind(t *testing.T) {
	t.Cleanup(func() { claudeRunKind, claudePR = "", 0 })
	for _, tt := range []struct {
		runKind string
		pr      int
		want    string
	}{
		{"", 0, "code"},
		{"", 7, "change"},
		{"ci_fix", 7, "ci_fix"},
		{"conflict_fix", 7, "conflict_fix"},
	} {
		claudeRunKind, claudePR = tt.runKind, tt.pr
		if got, err := unattendedRunKind(); err != nil || got != tt.want {
			t.Errorf("--run-kind %q --pr %d: %q, %v; want %q", tt.runKind, tt.pr, got, err, tt.want)
		}
	}
	claudeRunKind = "interactive"
	if _, err := unattendedRunKind(); err == nil {
		t.Error("--run-kind interactive was accepted for an unattended run")
	}
}
