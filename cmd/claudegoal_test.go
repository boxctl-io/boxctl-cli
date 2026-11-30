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

func TestLogsScript(t *testing.T) {
	if s := logsScript(false); strings.Contains(s, "-f") || !strings.Contains(s, "status.json") {
		t.Error(s)
	}
	if s := logsScript(true); !strings.Contains(s, "tail -n 200 -f "+boxrun.TasksDir+"/latest/claude.log") {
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
