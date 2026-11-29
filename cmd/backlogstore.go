package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/cdalar/onctl/pkg/backlog"
	"github.com/cdalar/onctl/pkg/forge"
	"github.com/spf13/cobra"
)

// The backlog is kept in backlog.json until `backlog repos add` names a
// repository; from then on it's the open issues labelled onctl in the
// repositories named (onctl's docs/plans/agent-layer.md). They're listed,
// one per line, in backlog.json.repos.

func backlogReposPath() string { return mustBacklogPath() + ".repos" }

func loadBacklogRepos() ([]string, error) {
	data, err := os.ReadFile(backlogReposPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var repos []string
	for _, l := range strings.Split(string(data), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			repos = append(repos, l)
		}
	}
	return repos, nil
}

func saveBacklogRepos(repos []string) error {
	if err := os.MkdirAll(filepath.Dir(backlogReposPath()), 0o700); err != nil {
		return err
	}
	data := strings.Join(repos, "\n")
	if data != "" {
		data += "\n"
	}
	return os.WriteFile(backlogReposPath(), []byte(data), 0o600)
}

var (
	storeMu   sync.Mutex
	issueRepo string               // the repos the store below is for
	issues    *backlog.Issues      // found once: Me is a call to GitHub
	newTasks  = githubBacklogTasks // a variable so tests can stand in for GitHub
)

func githubBacklogTasks(ctx context.Context) (forge.Tasks, error) {
	token, err := forge.GitHubToken(ctx, "github.com")
	if err != nil {
		return nil, err
	}
	return forge.NewGitHub("github.com", token), nil
}

// backlogStore is where the backlog is: the file, or the issues of the
// repositories `backlog repos` names.
func backlogStore(ctx context.Context) (backlog.Store, error) {
	repos, err := loadBacklogRepos()
	if err != nil {
		return nil, err
	}
	if len(repos) == 0 {
		return backlog.File(mustBacklogPath()), nil
	}
	storeMu.Lock()
	defer storeMu.Unlock()
	key := strings.Join(repos, ",")
	if issues != nil && issueRepo == key {
		return issues, nil
	}
	tasks, err := newTasks(ctx)
	if err != nil {
		return nil, err
	}
	me, err := tasks.Me(ctx)
	if err != nil {
		return nil, fmt.Errorf("asking GitHub who you are: %w", err)
	}
	issues, issueRepo = &backlog.Issues{Tasks: tasks, Repos: repos, Path: mustBacklogPath(), Me: me}, key
	return issues, nil
}

// checkBacklogRepo refuses an item for a repository whose issues aren't
// the backlog: its issue would be opened and then never read.
func checkBacklogRepo(repo string) error {
	repos, err := loadBacklogRepos()
	if err != nil || len(repos) == 0 || slices.Contains(repos, repo) {
		return err
	}
	return fmt.Errorf("the backlog is the issues of %s, not %s: boxctl backlog repos add %s first", strings.Join(repos, ", "), repo, repo)
}

// loadBacklog is the backlog, wherever it's kept.
func loadBacklog() (*backlog.Backlog, error) {
	ctx, cancel := backlogCtx()
	defer cancel()
	s, err := backlogStore(ctx)
	if err != nil {
		return nil, err
	}
	return s.Load(ctx)
}

// updateBacklog is backlog.Update wherever it's kept.
func updateBacklog(fn func(q *backlog.Backlog) error) error {
	ctx, cancel := backlogCtx()
	defer cancel()
	s, err := backlogStore(ctx)
	if err != nil {
		return err
	}
	return s.Update(ctx, fn)
}

var backlogReposCmd = &cobra.Command{
	Use:   "repos [add|rm owner/name...]",
	Short: "Keep the backlog on these repositories' issues (none: in backlog.json)",
	Long: `With no repositories, the backlog is in ~/.boxctl/backlog.json. Name
some and it's their open issues labelled onctl instead: an item's state
and priority are labels on its issue (onctl:queued, onctl:p2, ...) and
its runs are comments there, so it's the same on every machine, and an
issue anyone labels onctl is a task. Adding an item opens an issue.

Items already in backlog.json stay there: boxctl backlog import moves the
open ones of these repositories to issues.

  boxctl backlog repos add acme/api acme/web
  boxctl backlog repos               # list them
  boxctl backlog repos rm acme/web`,
	Args: cobra.ArbitraryArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		repos, err := loadBacklogRepos()
		if err != nil {
			return err
		}
		if len(args) > 0 {
			if args[0] != "add" && args[0] != "rm" {
				return fmt.Errorf("%q: add or rm", args[0])
			}
			if len(args) == 1 {
				return fmt.Errorf("%s which repositories?", args[0])
			}
			for _, a := range args[1:] {
				owner, name, err := parseRepo(a)
				if err != nil {
					return err
				}
				r := owner + "/" + name
				if args[0] == "add" && !slices.Contains(repos, r) {
					repos = append(repos, r)
				}
				if args[0] == "rm" {
					repos = slices.DeleteFunc(repos, func(x string) bool { return x == r })
				}
			}
			if err := saveBacklogRepos(repos); err != nil {
				return err
			}
		}
		if len(repos) == 0 {
			fmt.Println("The backlog is in " + mustBacklogPath() + ".")
			return nil
		}
		fmt.Println("The backlog is the open issues labelled onctl in:")
		for _, r := range repos {
			fmt.Println("  " + r)
		}
		return nil
	},
}

var backlogImportCmd = &cobra.Command{
	Use:   "import",
	Short: "Move backlog.json's open items of the backlog's repositories to issues",
	Long: `Opens an issue for each open item in ~/.boxctl/backlog.json of a
repository boxctl backlog repos names, with its runs as comments, so it
carries on there with the attempts it has used. In backlog.json each one
is then cancelled, with the issue it moved to.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx, cancel := backlogCtx()
		defer cancel()
		s, err := backlogStore(ctx)
		if err != nil {
			return err
		}
		is, ok := s.(*backlog.Issues)
		if !ok {
			return errors.New("the backlog is in backlog.json: name its repositories first (boxctl backlog repos add owner/name)")
		}
		opened, err := is.Import(ctx)
		for _, o := range opened {
			fmt.Println("Opened " + o)
		}
		if err != nil {
			return err
		}
		if len(opened) == 0 {
			fmt.Println("Nothing to move: backlog.json has no open items of " + strings.Join(is.Repos, ", ") + ".")
		}
		return nil
	},
}

func init() {
	backlogCmd.AddCommand(backlogReposCmd, backlogImportCmd)
}
