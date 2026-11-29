package cmd

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	boxrun "github.com/cdalar/onctl/pkg/run"
)

func TestWorkspace(t *testing.T) {
	main := newWorkspace("/w/app", "")
	if main.Dir != "/w/app" || main.Session != "claude" {
		t.Errorf("main: %+v", main)
	}
	if workspaceAttachHint(main, "claude-app") != "boxctl claude --box claude-app" {
		t.Error(workspaceAttachHint(main, "claude-app"))
	}
	auth := newWorkspace("/w/app", "auth")
	if auth.Dir != "/w/app@auth" || auth.Session != "claude-auth" {
		t.Errorf("worktree: %+v", auth)
	}
	if workspaceAttachHint(auth, "claude-app") != "boxctl claude --box claude-app --workspace auth" {
		t.Error(workspaceAttachHint(auth, "claude-app"))
	}
	if auth.EnvFile() == main.EnvFile() || !strings.HasPrefix(auth.EnvFile(), "/run/") {
		t.Errorf("env files: %s %s", main.EnvFile(), auth.EnvFile())
	}
}

// TestSessionCommandTakesItsSecrets runs a session's command for real: it
// must source the staged env file, delete it, and run claude with the
// token in its environment -- never in its arguments.
func TestSessionCommandTakesItsSecrets(t *testing.T) {
	root := t.TempDir()
	s := newWorkspace("/w/app", "auth")
	s.Ephemeral = true // no shell after: just what claude sees
	envFile := filepath.Join(root, "claude-auth.env")
	line := strings.ReplaceAll(commandLine(s, "", nil), shellQuote(s.EnvFile()), shellQuote(envFile))
	write(t, envFile, "export CLAUDE_CODE_OAUTH_TOKEN="+shellQuote("sk-ant-oat01-secret")+"\n")

	bin := t.TempDir()
	write(t, filepath.Join(bin, "claude"), `#!/bin/sh
echo "token=$CLAUDE_CODE_OAUTH_TOKEN args=$*"
`)
	if err := os.Chmod(filepath.Join(bin, "claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	c := exec.Command("sh", "-c", line)
	c.Env = []string{"HOME=" + root, "PATH=" + bin + ":/usr/bin:/bin"}
	out, err := c.Output()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(out)); got != "token=sk-ant-oat01-secret args=" {
		t.Errorf("claude saw %q", got)
	}
	if _, err := os.Stat(envFile); !os.IsNotExist(err) {
		t.Error("the env file outlived the start")
	}
	if strings.Contains(line, "sk-ant") {
		t.Error("the token is on the command line")
	}
	// Restarting without a staged file is fine: no secrets, no error.
	if err := exec.Command("sh", "-c", line).Run(); err != nil {
		t.Logf("(claude itself missing on a plain PATH is fine): %v", err)
	}
}

func TestClaudeEnv(t *testing.T) {
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "sk-ant-oat01-fromenv-xxxxxxxxxxxx")
	env, key, err := claudeEnv(claudeAuthAuto)
	if err != nil || key != "" || env != "export CLAUDE_CODE_OAUTH_TOKEN='sk-ant-oat01-fromenv-xxxxxxxxxxxx'\n" {
		t.Fatalf("auto with a token here: %q %q %v", env, key, err)
	}
	if env, _, _ := claudeEnv(claudeAuthLogin); env != "" {
		t.Error("login mode passed a credential")
	}
	t.Setenv("ANTHROPIC_API_KEY", "")
	if _, _, err := claudeEnv(claudeAuthAPIKey); err == nil {
		t.Error("api-key without ANTHROPIC_API_KEY")
	}
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-api03-abcdefghijklmnopqrstuvwxyz")
	env, key, err = claudeEnv(claudeAuthAPIKey)
	if err != nil || key == "" || !strings.HasPrefix(env, "export ANTHROPIC_API_KEY=") {
		t.Fatalf("api-key: %q %v", env, err)
	}
	if _, _, err := claudeEnv("bogus"); err == nil {
		t.Error("unknown mode accepted")
	}
}

func TestClaudeStateScript(t *testing.T) {
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("no jq")
	}
	home := t.TempDir()
	write(t, filepath.Join(home, ".claude.json"), `{"numStartups":3,"projects":{"/other":{"x":1}}}`)
	script := boxrun.StateScript([]string{"/w/app", "/w/app@auth"}, "dark", "sk-ant-api03-abcdefghijklmnopqrstuvwxyz")
	c := exec.Command("sh", "-c", script)
	c.Env = append(os.Environ(), "HOME="+home)
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	data, err := os.ReadFile(filepath.Join(home, ".claude.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	projects := got["projects"].(map[string]any)
	approved := got["customApiKeyResponses"].(map[string]any)["approved"].([]any)
	if got["hasCompletedOnboarding"] != true || got["theme"] != "dark" || got["numStartups"] != float64(3) ||
		projects["/w/app"].(map[string]any)["hasTrustDialogAccepted"] != true ||
		projects["/w/app@auth"].(map[string]any)["hasTrustDialogAccepted"] != true ||
		projects["/other"] == nil ||
		!reflect.DeepEqual(approved, []any{"defghijklmnopqrstuvwxyz"[3:]}) && !reflect.DeepEqual(approved, []any{"sk-ant-api03-abcdefghijklmnopqrstuvwxyz"[19:]}) {
		t.Fatalf("got %s", data)
	}
	if strings.Contains(string(data), "sk-ant-api03") {
		t.Error("the API key itself was stored")
	}
}

func TestWorktreeScript(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	// git reports real paths; macOS's temp dir is behind a symlink.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	proj := filepath.Join(root, "app")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, proj, "git", "init", "-q", "-b", "main")
	write(t, filepath.Join(proj, "a.txt"), "a")
	run(t, proj, "git", "add", "-A")
	run(t, proj, "git", "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-qm", "init")

	sh(t, boxrun.WorktreeScript(proj, "auth"))
	if gitOut(t, boxrun.WorkspaceDir(proj, "auth"), "branch", "--show-current") != "auth" {
		t.Fatal("workspace worktree isn't on branch auth")
	}
	sh(t, boxrun.WorktreeScript(proj, "auth")) // again: already there, no error
	// An existing branch is checked out, not recreated.
	run(t, proj, "git", "branch", "billing")
	sh(t, boxrun.WorktreeScript(proj, "billing"))
	if gitOut(t, boxrun.WorkspaceDir(proj, "billing"), "branch", "--show-current") != "billing" {
		t.Fatal("billing worktree")
	}

	ws := boxrun.ParseWorktrees(gitOut(t, proj, "worktree", "list", "--porcelain"), proj)
	var names []string
	for _, w := range ws {
		names = append(names, w.Name+"="+w.WipName())
	}
	if want := []string{"=wip", "auth=wip-auth", "billing=wip-billing"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("worktrees %v, want %v", names, want)
	}
	branches := worktreeBranches(gitOut(t, proj, "worktree", "list", "--porcelain"))
	if branches[boxrun.WorkspaceDir(proj, "auth")] != "auth" {
		t.Errorf("branches %v", branches)
	}
}

func TestResolveWorkspace(t *testing.T) {
	prevWorkspace, prevOwn, prevBox, prevProj := claudeWorkspace, claudeOwnBox, claudeBox, claudeProject
	t.Cleanup(func() {
		claudeWorkspace, claudeOwnBox, claudeBox, claudeProject = prevWorkspace, prevOwn, prevBox, prevProj
	})

	claudeProject = t.TempDir()
	claudeWorkspace, claudeOwnBox, claudeBox = "Bad_Name", false, ""
	if resolveWorkspace() == nil {
		t.Error("an invalid workspace name was accepted")
	}
	claudeWorkspace, claudeOwnBox = "", true
	if resolveWorkspace() == nil {
		t.Error("--own-box without --workspace was accepted")
	}
	claudeWorkspace, claudeOwnBox, claudeBox = "auth", true, ""
	if err := resolveWorkspace(); err != nil {
		t.Fatal(err)
	}
	if claudeWorkspace != "" || !strings.HasSuffix(claudeBox, "-auth") || !strings.HasPrefix(claudeBox, "claude-") {
		t.Errorf("own box: workspace %q box %q", claudeWorkspace, claudeBox)
	}
}

// TestSessionShellAfterExit: a kept box's session runs the agent without
// exec and ends in a shell, so the session outlives the agent.
func TestSessionShellAfterExit(t *testing.T) {
	s := newWorkspace("/w/app", "")
	s.Ephemeral = true
	if strings.Contains(commandLine(s, "", nil), "exec bash") {
		t.Error("an ephemeral session must end with the agent")
	}
	s.Ephemeral = false
	line := commandLine(s, "", nil)
	if !strings.Contains(line, "exec bash") || strings.Contains(line, "exec claude") {
		t.Errorf("got %q", line)
	}
	if !strings.Contains(line, `export PATH="$HOME/.local/bin:$PATH"; claude`) {
		t.Errorf("PATH isn't exported for the shell: %q", line)
	}
}

// TestSessionContinueFallsBack: --continue with no conversation to resume
// starts a fresh session instead of leaving the user at a shell.
func TestSessionContinueFallsBack(t *testing.T) {
	s := newWorkspace("/w/app", "") // not Ephemeral: a shell after
	line := commandLine(s, "", []string{"--continue"})
	if !strings.Contains(line, "claude '--continue' || claude;") {
		t.Errorf("got %q", line)
	}
}
