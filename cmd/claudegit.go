package cmd

import (
	"context"
	"fmt"
	"os"
	"os/exec"

	"github.com/spf13/cobra"

	boxrun "github.com/cdalar/onctl/pkg/run"
)

// The box as a git remote: `boxctl claude fetch` brings the box's
// branches -- pushed to GitHub or not -- and its uncommitted work back as
// box/*, and `boxctl claude push` sends local commits there. Plain git
// over the same ssh as everything else, so nothing is copied file by
// file and nothing is synced. See boxctl-vms's
// docs/plans/claude-on-the-box.md ("Getting results back").

// fetchCmd and pushCmd are an agent's fetch and push subcommands.
func (a *boxAgent) fetchCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "fetch",
		Short: "Fetch the box's branches and uncommitted work as box/*",
		Long: a.fill(`Fetches every branch of the project on its box into this repository as
box/<branch>, whether or not {Agent} has pushed it anywhere, plus
box/wip: a commit of the box's uncommitted work (tracked changes and
untracked files that aren't ignored) on top of whatever the box has
checked out. Nothing on the box changes.

  boxctl {agent} fetch
  git log box/fix-auth
  git diff main box/fix-auth
  git show --stat box/wip           # what {Agent} is in the middle of
  git checkout -b fix-auth box/fix-auth

The box is a git remote named box (root@<box>.box:<project dir>);
boxctl {agent} fetch and push supply the ssh to reach it.`),
		Args: cobra.NoArgs,
		RunE: a.runs(func(cmd *cobra.Command, _ []string) error {
			return claudeFetch(cmd.Context())
		}),
	}
}

func (a *boxAgent) pushCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "push [refspec...]",
		Short: "Push local commits to the project on its box",
		Long: a.fill(`Pushes to the project on its box -- the current branch, or the refspecs
given, as git push would -- so {Agent} has commits made here: a fix, a
rebase onto the latest main.

Pushing to the branch the box has checked out updates its files too, as
long as {Agent} has no uncommitted changes there; with some, git refuses
rather than overwrite them. Push to another branch then, or have {Agent}
commit first.

  boxctl {agent} push                 # the current branch
  boxctl {agent} push main:main`),
		RunE: a.runs(func(cmd *cobra.Command, args []string) error {
			return claudePush(cmd.Context(), args)
		}),
	}
}

func init() {
	claudeCmd.AddCommand(claudeAgent.fetchCmd(), claudeAgent.pushCmd())
}

func claudeFetch(ctx context.Context) error {
	s, err := openClaudeGit(ctx)
	if err != nil {
		return err
	}
	defer s.Box.Close()
	return boxrun.Fetch(ctx, s.Box, s.Dir, os.Stderr)
}

func claudePush(ctx context.Context, refspecs []string) error {
	s, err := openClaudeGit(ctx)
	if err != nil {
		return err
	}
	defer s.Box.Close()
	return boxrun.Push(ctx, s.Box, s.Dir, refspecs, os.Stderr)
}

// openClaudeGit is the project's box for fetch and push: the project a
// git repository on both sides, with the box set up as its box remote.
func openClaudeGit(ctx context.Context) (*boxrun.Session, error) {
	dir, err := projectDir()
	if err != nil {
		return nil, err
	}
	if err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--git-dir").Run(); err != nil {
		return nil, fmt.Errorf("%s isn't a git repository", dir)
	}
	s, err := openBox(ctx)
	if err != nil {
		return nil, err
	}
	if s.NeedsCopy {
		s.Box.Close()
		return nil, fmt.Errorf("%s doesn't have %s yet -- run boxctl %s first", s.Name, s.Dir, agent.name)
	}
	if err := boxrun.EnsureRemote(ctx, s.Box, s.Dir); err != nil {
		s.Box.Close()
		return nil, err
	}
	return s, nil
}
