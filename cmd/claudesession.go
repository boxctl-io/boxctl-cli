package cmd

import (
	"errors"
	"fmt"
	"os"
	"strings"

	boxrun "github.com/cdalar/onctl/pkg/run"
)

// A workspace on a box: the project's main checkout, or a git worktree of
// its own beside it (`--workspace auth` -> <dir>@auth, on branch auth), so
// several Claudes can work on one project at once without touching each
// other's files. Each runs in a session of its own in the box's
// multiplexer (mux: tmux, or herdr).

var workspaceNamePattern = boxrun.WorkspaceNamePattern

// workspace is onctl's pkg/run's: its session is the agent's name (claude),
// claude-<name> for a worktree, and a session on a box that outlives the
// run (not Ephemeral) keeps a shell when the agent exits.
type workspace = boxrun.Workspace

var newWorkspace = boxrun.NewWorkspace

// workspaceAttachHint is the command that comes back to this session.
func workspaceAttachHint(s workspace, box string) string {
	hint := "boxctl " + agent.name + " --box " + box
	if s.Name != "" {
		hint += " --workspace " + s.Name
	}
	return hint
}

// commandLine is the shell command the multiplexer runs for s (mux.start):
// pick up and delete the secrets, then the agent with the prompt and
// arguments.
func commandLine(s workspace, prompt string, args []string) string {
	return s.CommandLine(agent.runAgent(), prompt, args)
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
