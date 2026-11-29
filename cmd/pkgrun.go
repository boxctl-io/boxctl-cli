package cmd

import boxrun "github.com/cdalar/onctl/pkg/run"

// boxctl runs agents on boxes with onctl's pkg/run, under its own names:
// its files in ~/.boxctl (the key there is shared with the Claude Code
// plugin), boxctl/ branches, and the boxctl Keychain entry.
func init() {
	boxrun.CLI = boxrun.Names{Dir: ".boxctl", Command: "boxctl claude", Keychain: "boxctl-claude-oauth-token", Branch: "boxctl"}
}
