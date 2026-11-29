package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	boxrun "github.com/cdalar/onctl/pkg/run"
)

// A workspace on a box: the project's main checkout, or a git worktree of
// its own beside it (`--workspace auth` -> <dir>@auth, on branch auth), so
// several Claudes can work on one project at once without touching each
// other's files. Each runs in a session of its own in the box's
// multiplexer (mux: tmux, or herdr).

var workspaceNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,29}$`)

type workspace struct {
	name    string // "" for the main checkout
	dir     string // where Claude runs on the box
	session string // its session in the multiplexer: the agent's name, -<name> for a worktree
	// shellAfter: when the agent exits, leave a shell in the session
	// instead of ending it, so it can be started again (--continue).
	shellAfter bool
}

func newWorkspace(project, name string) workspace {
	if name == "" {
		return workspace{dir: project, session: agent.name}
	}
	return workspace{
		name:    name,
		dir:     workspaceDir(project, name),
		session: agent.name + "-" + name,
	}
}

// workspaceDir is where a workspace's worktree lives on the box: beside the
// project, not inside it, so it never shows up as untracked files there.
func workspaceDir(project, name string) string { return project + "@" + name }

// attachHint is the command that comes back to this session.
func (s workspace) attachHint(box string) string {
	hint := "boxctl " + agent.name + " --box " + box
	if s.name != "" {
		hint += " --workspace " + s.name
	}
	return hint
}

// envFile is where this session's secrets wait for Claude to start: in
// /run, a tmpfs -- memory, never the box's disk -- read and deleted by the
// session's command the moment it runs.
func (s workspace) envFile() string { return muxRunDir + "/" + s.session + ".env" }

// commandLine is the shell command the multiplexer runs for this session
// (mux.start): pick up and delete the secrets, then the agent with the
// prompt and arguments.
func (s workspace) commandLine(prompt string, args []string) string {
	f := shellQuote(s.envFile())
	words := []string{
		"if [ -f " + f + " ]; then . " + f + "; rm -f " + f + "; fi;",
		`PATH="$HOME/` + agent.binDir + `:$PATH"`, "exec", agent.bin,
	}
	// --continue with nothing to continue ("No conversation found")
	// exits at once: fall back to a fresh session without it.
	var fresh []string
	for _, a := range args {
		if a != "--continue" {
			fresh = append(fresh, a)
		}
	}
	retry := len(fresh) != len(args)
	if s.shellAfter || retry {
		// No exec, and PATH exported, for the shell that follows or the retry.
		words = []string{
			words[0], `export PATH="$HOME/` + agent.binDir + `:$PATH";`, agent.bin,
		}
	}
	for _, a := range args {
		words = append(words, shellQuote(a))
	}
	if prompt != "" {
		if agent.promptFlag != "" {
			words = append(words, agent.promptFlag)
		}
		words = append(words, shellQuote(prompt))
	}
	line := strings.Join(words, " ")
	if retry {
		w := []string{agent.bin}
		for _, a := range fresh {
			w = append(w, shellQuote(a))
		}
		if prompt != "" {
			if agent.promptFlag != "" {
				w = append(w, agent.promptFlag)
			}
			w = append(w, shellQuote(prompt))
		}
		line += " || " + strings.Join(w, " ")
	}
	if s.shellAfter {
		line += "; echo; echo " + shellQuote(agent.title+" exited. This shell keeps the session; "+agent.bin+" starts it again"+resumeHint()+".") +
			"; exec bash"
	}
	return line
}

// resumeHint is how the agent picks its last conversation back up, if it
// can: Claude's --continue.
func resumeHint() string {
	if agent.name == "claude" {
		return " (--continue resumes the conversation)"
	}
	return ""
}

// worktreeScript makes the workspace's worktree if it isn't there: on
// branch <name>, new from what the box's main checkout has, or the existing
// branch of that name.
func worktreeScript(project, name string) string {
	p, t := shellQuote(workspaceDir(project, name)), shellQuote(name)
	return `set -e
cd ` + shellQuote(project) + `
[ -d .git ] || { echo "workspaces need a git repository" >&2; exit 1; }
if [ ! -d ` + p + ` ]; then
  if git show-ref --verify -q refs/heads/` + name + `; then git worktree add -q ` + p + ` ` + t + `
  else git worktree add -q -b ` + t + ` ` + p + `; fi
  echo "Made worktree ` + workspaceDir(project, name) + ` on branch ` + name + `" >&2
fi`
}

// --- Claude credentials ---------------------------------------------------

// Claude auth modes, by --claude-auth.
const (
	claudeAuthAuto   = "auto"    // token if one is saved, else login
	claudeAuthToken  = "token"   // the token `boxctl claude login` saved
	claudeAuthLogin  = "login"   // Claude's own /login on the box
	claudeAuthAPIKey = "api-key" // ANTHROPIC_API_KEY from here
)

// claudeEnv is what this session's Claude gets in its environment, as a
// sourceable file, plus the API key it was given (for pre-approving it),
// or nothing for login mode.
func claudeEnv(mode string) (env, apiKey string, err error) {
	switch mode {
	case claudeAuthAuto, claudeAuthToken:
		token, err := boxrun.LoadClaudeToken()
		if err != nil {
			return "", "", err
		}
		if token == "" {
			if mode == claudeAuthToken {
				return "", "", errors.New("no saved Claude token -- run boxctl claude login first")
			}
			fmt.Fprintln(os.Stderr, "No saved Claude token, so log in on the box with /login. Run boxctl claude login once to skip that on every box.")
			return "", "", nil
		}
		return "export CLAUDE_CODE_OAUTH_TOKEN=" + shellQuote(token) + "\n", "", nil
	case claudeAuthAPIKey:
		key := strings.TrimSpace(os.Getenv("ANTHROPIC_API_KEY"))
		if key == "" {
			return "", "", errors.New("--claude-auth api-key needs ANTHROPIC_API_KEY set here")
		}
		return "export ANTHROPIC_API_KEY=" + shellQuote(key) + "\n", key, nil
	case claudeAuthLogin:
		return "", "", nil
	}
	return "", "", fmt.Errorf("--claude-auth must be %s, %s, %s or %s", claudeAuthAuto, claudeAuthToken, claudeAuthLogin, claudeAuthAPIKey)
}

// stageClaudeEnv puts env where s's command picks it up, sending it over
// ssh's stdin -- never on a command line, where ps would show it.
func stageClaudeEnv(ctx context.Context, box *boxSSH, s workspace, env string) error {
	if env == "" {
		return nil
	}
	return box.run(ctx, "umask 077 && mkdir -p /run/boxctl && cat >"+shellQuote(s.envFile()), strings.NewReader(env))
}

// claudeStateScript marks what a person would otherwise click through on
// the box's first run: onboarding (with your theme from here), trusting
// the session's directory -- your own project -- and, for an API key,
// approving it. Merged into the box's ~/.claude.json, so Claude's own
// state there is kept.
func claudeStateScript(dirs []string, theme, apiKey string) string {
	filter := `.hasCompletedOnboarding = true`
	if theme != "" {
		filter += ` | .theme = $theme`
	}
	for i := range dirs {
		filter += fmt.Sprintf(` | .projects[$d%d].hasTrustDialogAccepted = true`, i)
	}
	if apiKey != "" {
		filter += ` | .customApiKeyResponses.approved = (((.customApiKeyResponses.approved // []) + [$key]) | unique)`
	}
	args := []string{"--arg theme " + shellQuote(theme), "--arg key " + shellQuote(apiKeySuffix(apiKey))}
	for i, d := range dirs {
		args = append(args, fmt.Sprintf("--arg d%d %s", i, shellQuote(d)))
	}
	return `command -v jq >/dev/null || exit 0
f="$HOME/.claude.json"; [ -s "$f" ] || echo '{}' >"$f"
jq ` + strings.Join(args, " ") + ` ` + shellQuote(filter) + ` "$f" >"$f.tmp" && mv "$f.tmp" "$f"`
}

// apiKeySuffix is how Claude Code remembers an approved API key: its last
// 20 characters, not the key.
func apiKeySuffix(key string) string {
	if len(key) > 20 {
		return key[len(key)-20:]
	}
	return key
}

// localClaudeTheme is the theme picked here, from ~/.claude.json, or "".
func localClaudeTheme() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(home, ".claude.json"))
	if err != nil {
		return ""
	}
	var cfg struct {
		Theme string `json:"theme"`
	}
	if json.Unmarshal(data, &cfg) != nil {
		return ""
	}
	return cfg.Theme
}
