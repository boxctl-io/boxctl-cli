package cmd

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	boxrun "github.com/cdalar/onctl/pkg/run"
)

// fakeHerdr puts a herdr on PATH that logs its calls to the returned
// file and answers like herdr 0.9.5 does: `workspace list` fails until
// `server` has run, then lists the workspaces `workspace create` made,
// labeled and working; `workspace create` returns its root pane; `server`
// stays up for $FAKE_HERDR_SERVER_SECS, as a real one stays for good. A setsid
// goes with it, for a machine without one (macOS).
func fakeHerdr(t *testing.T) (log string) {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
d=` + dir + `
echo "$@" >>"$d/log"
case "$1 $2" in
"workspace list")
  [ -f "$d/up" ] || { echo '{"error":{"code":"server_not_running"}}' >&2; exit 1; }
  ws=""; n=0
  for l in $(cat "$d/labels" 2>/dev/null); do
    n=$((n+1)); ws="$ws${ws:+,}{\"active_tab_id\":\"w$n:t1\",\"agent_status\":\"working\",\"focused\":true,\"label\":\"$l\",\"number\":$n,\"pane_count\":1,\"tab_count\":1,\"workspace_id\":\"w$n\"}"
  done
  printf '{"id":"cli:workspace:list","result":{"type":"workspace_list","workspaces":[%s]}}\n' "$ws" ;;
"server ") touch "$d/up"; sleep "${FAKE_HERDR_SERVER_SECS:-0}" ;;
"workspace close") grep -v "^$(sed -n "${3#w}p" "$d/labels")$" "$d/labels" >"$d/labels.new"; mv "$d/labels.new" "$d/labels" ;;
"workspace create")
  while [ $# -gt 0 ]; do [ "$1" = --label ] && l=$2; shift; done
  echo "$l" >>"$d/labels"; n=$(wc -l <"$d/labels" | tr -d ' ')
  printf '{"id":"cli:workspace:create","result":{"root_pane":{"agent_status":"unknown","cwd":"/x","focused":true,"pane_id":"w%s:p1","tab_id":"w%s:t1","workspace_id":"w%s"},"type":"workspace_created"}}\n' "$n" "$n" "$n" ;;
esac
`
	for name, body := range map[string]string{"herdr": script, "setsid": "#!/bin/sh\nexec \"$@\"\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return filepath.Join(dir, "log")
}

// boxPaths points the box-side paths at a temporary directory for one
// test.
func boxPaths(t *testing.T) (marker, runDir string) {
	t.Helper()
	dir := t.TempDir()
	marker, runDir = filepath.Join(dir, "boxctl", "mux"), filepath.Join(dir, "run")
	oldMarker, oldRunDir := boxrun.MuxMarker, boxrun.RunDir
	boxrun.MuxMarker, boxrun.RunDir = marker, runDir
	t.Cleanup(func() { boxrun.MuxMarker, boxrun.RunDir = oldMarker, oldRunDir })
	return marker, runDir
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestHerdrStart runs the herdr start script for real against a fake
// herdr: the first start brings the server up, makes the session's
// workspace in its directory and types the command into it; the second
// finds the workspace and only focuses it; both attach.
func TestHerdrStart(t *testing.T) {
	log := fakeHerdr(t)
	marker, runDir := boxPaths(t)
	s := newWorkspace("/w/my app", "")
	s.Ephemeral = true
	line := `exec claude 'fix "it"'`
	start := func(detached bool) string {
		out, err := exec.Command("sh", "-c", (herdrMux{}).Start(s, line, detached)).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return readFile(t, log)
	}

	calls := start(false)
	if got := readFile(t, marker); got != "herdr" {
		t.Errorf("marker: %q", got)
	}
	if got := readFile(t, filepath.Join(runDir, "claude.cmd")); got != line+"\n" {
		t.Errorf("command file: %q", got)
	}
	for _, want := range []string{
		"server\n",
		"integration install claude\n",
		"workspace create --cwd /w/my app --label claude --focus\n",
		// Ephemeral: the attach must return when Claude exits, unless the
		// run kept the box (it removes the stop file then).
		"pane run w1:p1 sh " + shellQuote(runDir+"/claude.cmd") + "; [ ! -e " + shellQuote(boxrun.HerdrStopFile(s)) + " ] || herdr server stop\n",
	} {
		if !strings.Contains(calls, want) {
			t.Errorf("first start: no %q in:\n%s", want, calls)
		}
	}
	if !strings.HasSuffix(calls, "\n\n") { // `exec herdr`: the client, no arguments
		t.Errorf("first start doesn't end attached:\n%s", calls)
	}

	calls = strings.TrimPrefix(start(false), calls)
	if strings.Contains(calls, "workspace create") || !strings.Contains(calls, "workspace focus w1\n") || !strings.HasSuffix(calls, "\n\n") {
		t.Errorf("second start should only focus and attach:\n%s", calls)
	}
}

// TestHerdrStartDetached: a detached start, or one that leaves a shell
// after the agent, doesn't stop the server when the agent exits, and a
// detached one doesn't attach.
func TestHerdrStartDetached(t *testing.T) {
	log := fakeHerdr(t)
	_, runDir := boxPaths(t)
	t.Setenv("FAKE_HERDR_SERVER_SECS", "5")
	s := newWorkspace("/w/app", "auth")
	// Not Ephemeral: a shell after the agent.
	// Over ssh, the start returns when its output closes: the server it
	// leaves running must not hold it (a goal launch hung until the box
	// went), so CombinedOutput's pipe has to close long before the server
	// ends.
	start := time.Now()
	out, err := exec.Command("sh", "-c", (herdrMux{}).Start(s, "claude; exec bash", true)).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("the start's output stayed open %s, while the server ran", d.Round(time.Second))
	}
	calls := readFile(t, log)
	if !strings.Contains(calls, "--label claude-auth --focus\n") || !strings.Contains(calls, "pane run w1:p1 exec sh "+shellQuote(runDir+"/claude-auth.cmd")+"\n") {
		t.Errorf("worktree session:\n%s", calls)
	}
	if strings.Contains(calls, "server stop") || strings.HasSuffix(calls, "\n\n") {
		t.Errorf("detached start stops the server or attaches:\n%s", calls)
	}
}

func TestHerdrRunningAndList(t *testing.T) {
	s := newWorkspace("/w/app", "")
	if got := (herdrMux{}).Running(s); !strings.Contains(got, `'"label":"claude"'`) {
		t.Error(got)
	}
	list := `{"id":"cli:workspace:list","result":{"type":"workspace_list","workspaces":[` +
		`{"active_tab_id":"w1:t1","agent_status":"working","focused":true,"label":"claude","number":1,"pane_count":1,"tab_count":1,"workspace_id":"w1"},` +
		`{"active_tab_id":"w2:t1","agent_status":"blocked","focused":false,"label":"claude-auth","number":2,"pane_count":1,"tab_count":1,"workspace_id":"w2"}]}}`
	got := (herdrMux{}).ParseList(list)
	if got["claude"] != "working" || got["claude-auth"] != "blocked" || len(got) != 2 {
		t.Errorf("parseList: %v", got)
	}
	if got := (herdrMux{}).ParseList(""); len(got) != 0 {
		t.Errorf("no server: %v", got)
	}
}

func TestTmuxList(t *testing.T) {
	got := (tmuxMux{}).ParseList("claude 1700000000\nclaude-auth 1700000001\nbroken\n")
	if len(got) != 2 || !strings.HasSuffix(got["claude"], " ago") {
		t.Errorf("parseList: %v", got)
	}
	if got := (tmuxMux{}).Running(newWorkspace("/w/app", "")); got != "tmux has-session -t =claude 2>/dev/null" {
		t.Error(got)
	}
}

func TestMuxNamed(t *testing.T) {
	for name, want := range map[string]string{"tmux": "tmux", "herdr": "herdr"} {
		m, err := muxNamed(name)
		if err != nil || m.Name() != want {
			t.Errorf("%s: %v %v", name, m, err)
		}
	}
	if _, err := muxNamed("screen"); err == nil {
		t.Error("screen accepted")
	}
}

// TestProjectCheckReportsTheMux: the project check also says which
// multiplexer the box's sessions run in, when one has started.
func TestProjectCheckReportsTheMux(t *testing.T) {
	marker, _ := boxPaths(t)
	proj := t.TempDir()
	projectMarker := filepath.Join(t.TempDir(), "project")
	status, boxMux := parseProjectCheck(sh(t, projectCheckScriptAt(projectMarker, proj)))
	if status != "ok" || boxMux != "" {
		t.Errorf("before any session: %q %q", status, boxMux)
	}
	if err := os.MkdirAll(filepath.Dir(marker), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, []byte("herdr"), 0o644); err != nil {
		t.Fatal(err)
	}
	status, boxMux = parseProjectCheck(sh(t, projectCheckScriptAt(projectMarker, proj)))
	if status != "ok" || boxMux != "herdr" {
		t.Errorf("with a herdr session: %q %q", status, boxMux)
	}
}

// TestHerdrStartAfterServerRestart: a server started afresh restores
// the old layout, so the start closes what it restored and makes the
// session's workspace anew, rather than taking the restored shell for
// the session.
func TestHerdrStartAfterServerRestart(t *testing.T) {
	log := fakeHerdr(t)
	boxPaths(t)
	s := newWorkspace("/w/app", "")
	// Not Ephemeral: a shell after the agent.
	start := func() string {
		out, err := exec.Command("sh", "-c", (herdrMux{}).Start(s, "claude; exec bash", true)).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return readFile(t, log)
	}
	first := start()
	if err := os.Remove(filepath.Join(filepath.Dir(log), "up")); err != nil { // the server died; its labels are its saved layout
		t.Fatal(err)
	}
	calls := strings.TrimPrefix(start(), first)
	if !strings.Contains(calls, "server\n") || !strings.Contains(calls, "workspace close w1\n") || !strings.Contains(calls, "workspace create --cwd /w/app --label claude --focus\n") {
		t.Errorf("after a restart:\n%s", calls)
	}
	if i, j := strings.Index(calls, "workspace close w1"), strings.Index(calls, "workspace create"); i > j {
		t.Errorf("the restored workspace must go before the session's is made:\n%s", calls)
	}
}

func TestAgentDefaultMux(t *testing.T) {
	t.Setenv(muxEnv, "")
	if got := claudeAgent.defaultMux(); got != "herdr" {
		t.Errorf("claude's default = %q, want herdr", got)
	}
	t.Setenv(muxEnv, "tmux")
	if got := claudeAgent.defaultMux(); got != "tmux" {
		t.Errorf("claude's default with %s=tmux = %q, want tmux", muxEnv, got)
	}
}

// The multiplexer a run uses is its own agent's --mux default.
func TestRunsTakesItsCommandsMux(t *testing.T) {
	savedMux, savedArg, savedAgent, savedModel := mux, muxArg, agent, runModel
	t.Cleanup(func() { mux, muxArg, agent, runModel = savedMux, savedArg, savedAgent, savedModel })
	for _, tc := range []struct {
		name string
		a    *boxAgent
		want string
	}{{"claude", claudeAgent, "herdr"}} {
		c, _, err := rootCmd.Find([]string{tc.name})
		if err != nil {
			t.Fatal(err)
		}
		var got string
		run := tc.a.runs(func(*cobra.Command, []string) error { got = mux.Name(); return nil })
		if err := run(c, nil); err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Errorf("%s ran in %s, want %s", tc.name, got, tc.want)
		}
	}
}

// TestHerdrSetupConfig: setup turns herdr's first-run screen off, keeps
// a config that's there, leaves one that already decided alone, and puts
// the agent on an interactive shell's PATH -- each once, however often
// it runs.
func TestHerdrSetupConfig(t *testing.T) {
	log := fakeHerdr(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	defer func(m multiplexer, a *boxAgent) { mux, agent = m, a }(mux, agent)
	mux, agent = herdrMux{}, claudeAgent
	bin := filepath.Join(home, claudeAgent.binDir)
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, claudeAgent.bin), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(home, ".config", "herdr", "config.toml")
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte("[theme]\nname = \"nord\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if out, err := exec.Command("sh", "-c", agent.setupScript()).CombinedOutput(); err != nil {
			t.Fatalf("run %d: %v: %s", i, err, out)
		}
	}
	got := readFile(t, cfg)
	if !strings.HasPrefix(got, "# no first-run screen on a box\nonboarding = false\n[theme]\nname = \"nord\"\n") || strings.Count(got, "onboarding") != 1 {
		t.Errorf("config.toml:\n%s", got)
	}
	if calls := readFile(t, log); strings.Count(calls, "server reload-config") != 1 {
		t.Errorf("reloads:\n%s", calls)
	}
	rc := readFile(t, filepath.Join(home, ".bashrc"))
	if want := `export PATH="$HOME/` + claudeAgent.binDir + `:$PATH"`; strings.Count(rc, want) != 1 {
		t.Errorf(".bashrc:\n%s", rc)
	}

	// Someone chose onboarding: theirs stands.
	if err := os.WriteFile(cfg, []byte("onboarding = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("sh", "-c", agent.setupScript()).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if got := readFile(t, cfg); got != "onboarding = true\n" {
		t.Errorf("a chosen onboarding was changed:\n%s", got)
	}
}
