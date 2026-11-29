package cmd

import (
	"archive/tar"
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	boxrun "github.com/cdalar/onctl/pkg/run"
)

func TestClaudeBoxName(t *testing.T) {
	cases := map[string]string{
		"/Users/cd/src/boxctl-vms":                "claude-boxctl-vms",
		"/home/x/My Project":                      "claude-my-project",
		"/tmp/a-very-long-project-directory-name": "claude-a-very-long-project",
		"/tmp/--weird--":                          "claude-weird",
		"/tmp/日本":                                 "claude-project",
	}
	for dir, want := range cases {
		if got := claudeBoxName(dir); got != want {
			t.Errorf("claudeBoxName(%q) = %q, want %q", dir, got, want)
		}
	}
}

func TestSSHProxyHost(t *testing.T) {
	for in, want := range map[string]string{"my-box.box": "my-box", "my-box": "my-box", ".box": ""} {
		if got := sshProxyHost(in); got != want {
			t.Errorf("sshProxyHost(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestSessionCommandQuoting runs the generated command line through a
// real shell, so a prompt with quotes or $ reaches claude intact.
func TestSessionCommandQuoting(t *testing.T) {
	s := newWorkspace("/Users/me/my proj", "")
	s.Ephemeral = true // no shell after: just claude's argv
	prompt := `fix "it" -- don't touch $HOME`
	line := commandLine(s, prompt, []string{"--model", "opus"})
	cmd := (tmuxMux{}).Start(s, line, false)
	if !strings.Contains(cmd, "; tmux -u new-session -A -s claude -c '/Users/me/my proj' ") {
		t.Fatalf("got %q", cmd)
	}
	if !strings.Contains((tmuxMux{}).Start(s, line, true), " -d -s claude ") {
		t.Fatal("detached mode doesn't use -d")
	}
	// Replay what tmux hands sh -c, with a claude that prints its words.
	bin := t.TempDir()
	write(t, filepath.Join(bin, "claude"), "#!/bin/sh\nprintf '[%s]' \"$@\"\n")
	if err := os.Chmod(filepath.Join(bin, "claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	c := exec.Command("sh", "-c", line)
	c.Env = append(os.Environ(), "HOME="+t.TempDir(), "PATH="+bin+":/usr/bin:/bin")
	out, err := c.Output()
	if err != nil {
		t.Fatal(err)
	}
	if want := `[--model][opus][` + prompt + `]`; string(out) != want {
		t.Fatalf("claude would get %s, want %s", out, want)
	}
}

func run(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %v: %s", args, err, out)
	}
}

func write(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestAddFilesKeepsModesAndLinks(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "run.sh"), "#!/bin/sh\n")
	if err := os.Chmod(filepath.Join(dir, "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("run.sh", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := boxrun.AddFiles(tw, dir, []string{"link", "missing", "run.sh"}); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(&buf)
	got := map[string]*tar.Header{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		got[h.Name] = h
	}
	if len(got) != 2 {
		t.Fatalf("entries %v: a file gone since listing must be skipped", got)
	}
	if h := got["run.sh"]; h.Mode&0o111 == 0 || h.Uname != "root" || h.Uid != 0 {
		t.Errorf("run.sh: %+v", h)
	}
	if h := got["link"]; h.Typeflag != tar.TypeSymlink || h.Linkname != "run.sh" {
		t.Errorf("link: %+v", h)
	}
}

func TestUploadProgressLine(t *testing.T) {
	p := &uploadProgress{label: "cfg", total: 4 << 20}
	if _, err := p.Write(make([]byte, 1<<20)); err != nil {
		t.Fatal(err)
	}
	if got, want := p.line(), "cfg [######------------------] 1.0 MB / 4.0 MB  25%"; got != want {
		t.Errorf("line %q, want %q", got, want)
	}
	p.done = 5 << 20 // tar headers can take it past total
	if got, want := p.line(), "cfg [########################] 4.0 MB / 4.0 MB 100%"; got != want {
		t.Errorf("line %q, want %q", got, want)
	}
}

// Every agent's box is ai-sandbox unless --size says otherwise.
func TestAgentDefaultSize(t *testing.T) {
	for _, a := range []*boxAgent{claudeAgent} {
		c := &cobra.Command{Use: a.name}
		a.addFlags(c)
		if got := c.Flags().Lookup("size").DefValue; got != "ai-sandbox" {
			t.Errorf("%s default size = %q, want ai-sandbox", a.name, got)
		}
		if err := c.Flags().Parse([]string{"--size", "large"}); err != nil || claudeSize != "large" {
			t.Errorf("%s --size large: claudeSize = %q, err = %v", a.name, claudeSize, err)
		}
	}
}
