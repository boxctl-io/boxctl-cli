package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/cdalar/onctl/pkg/backlog"
	"github.com/spf13/cobra"

	boxrun "github.com/cdalar/onctl/pkg/run"
)

// boxctl backlog: tasks waiting to become pull requests, worked on by
// unattended `boxctl claude --task` runs, a few at a time (internal/backlog
// has the rules). boxctl board runs the passes while it's open;
// `boxctl backlog dispatch` runs them with no screen.

var backlogCmd = &cobra.Command{
	Use:   "backlog",
	Short: "Tasks for Claude to turn into pull requests, a few at a time",
	Long: `A backlog of tasks, each ending in one pull request. Each one becomes an
unattended boxctl claude --task run on a box of its own, a few at a time
(boxctl backlog limit), and its pull request is then watched until you merge it:

  - CI fails: the failed jobs are re-run once; if they fail again, a
    follow-up run fixes it on the pull request's branch (claude --pr).
  - It conflicts with its base: a follow-up run merges the base in.
  - It's behind its base: GitHub is asked to update the branch, and it's
    ready again only once CI passes on that.
  - You ask for changes (boxctl backlog change, or c in boxctl board):
    a follow-up run makes them on the pull request's branch.
  - Green and up to date: "ready to merge" -- boxctl backlog merge, or m in
    boxctl board. Nothing is merged without you.

Each kind of run gets 2 attempts (boxctl backlog retry adds one); after that
the item needs you. A run's box is deleted once the next run starts or the
pull request is merged.

The passes run while the tui is open once it has shown the board (boxctl
board, or ctrl-t to it) or while boxctl backlog dispatch is, never both. Nothing moves while neither is running;
runs already on boxes carry on.

  boxctl backlog add --repo owner/name "bump Go and fix what breaks"
  boxctl backlog                     # list it
  boxctl backlog merge 3             # merge #3's pull request
  boxctl backlog dispatch           # run the passes here, no screen`,
	Args: cobra.NoArgs,
	RunE: runBacklogLs,
}

var backlogLsCmd = &cobra.Command{
	Use:     "ls",
	Aliases: []string{"list"},
	Short:   "List the backlog",
	Args:    cobra.NoArgs,
	RunE:    runBacklogLs,
}

var (
	backlogRepo     string
	backlogPriority int
	backlogModel    string
	backlogHarness  string
	backlogMethod   string
	backlogGlobal   int
	backlogPerRepo  int
	backlogAll      bool
)

var backlogAddCmd = &cobra.Command{
	Use:   "add [--repo owner/name] <description...>",
	Short: "Add a task: its description (- reads it from stdin)",
	Args:  cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		goal := strings.TrimSpace(strings.Join(args, " "))
		if goal == "-" {
			data, err := readAllLimited(os.Stdin, 1<<20)
			if err != nil {
				return err
			}
			goal = strings.TrimSpace(data)
		}
		if goal == "" {
			return errors.New("an empty task description")
		}
		repo := backlogRepo
		if repo == "" {
			dir, err := projectDir()
			if err != nil {
				return err
			}
			if repo = boxrun.GitHubRepo(dir); repo == "" {
				return fmt.Errorf("--repo owner/name: %s has no GitHub origin", dir)
			}
		}
		owner, name, err := parseRepo(repo)
		if err != nil {
			return err
		}
		it, err := addBacklogItem(owner+"/"+name, goal, backlogModel, backlogHarness, backlogPriority)
		if err != nil {
			return err
		}
		fmt.Printf("Queued #%d on %s.\n", it.ID, it.Repo)
		if q, err := loadBacklog(); err == nil && (q.Loop == "" || time.Since(q.LoopSeen) > backlog.LoopStale) {
			fmt.Fprintln(os.Stderr, "Nothing is running the backlog: open boxctl board or run boxctl backlog dispatch.")
		}
		return nil
	},
}

var backlogDispatchCmd = &cobra.Command{
	Use:   "dispatch",
	Short: "Run the backlog's passes here until interrupted, with no screen",
	Long: `Runs a pass every 30s -- start runs, follow them, watch their pull
requests -- printing what each one does, until Ctrl-C. The tui does the
same while it's open; only one of them runs the passes at a time.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
		defer stop()
		r, err := newBacklogRunner(newClient())
		if err != nil {
			return err
		}
		defer r.Release()
		for {
			events, err := r.Pass(ctx)
			for _, e := range events {
				prefix := ""
				if e.Err {
					prefix = "warning: "
				}
				fmt.Fprintf(os.Stderr, "%s %s%s\n", time.Now().Format("15:04:05"), prefix, e.Text)
			}
			var held backlog.ErrLoopHeld
			if errors.As(err, &held) {
				return err
			}
			if err != nil {
				fmt.Fprintf(os.Stderr, "%s warning: %v\n", time.Now().Format("15:04:05"), err)
			}
			select {
			case <-ctx.Done():
				fmt.Fprintln(os.Stderr, "Stopping; runs already on boxes carry on.")
				return nil
			case <-time.After(backlog.PassEvery):
			}
		}
	},
}

var backlogMergeCmd = &cobra.Command{
	Use:   "merge <id>",
	Short: "Merge an item's pull request, at the commit CI passed on",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		id, err := backlogID(args[0])
		if err != nil {
			return err
		}
		q, err := loadBacklog()
		if err != nil {
			return err
		}
		it := q.Item(id)
		if it == nil {
			return fmt.Errorf("no backlog item #%d", id)
		}
		if err := mergeBacklogItem(cmd.Context(), it, backlogMethod); err != nil {
			return err
		}
		if err := markBacklogMerged(id); err != nil {
			return fmt.Errorf("merged %s#%d, but couldn't record it: %w", it.Repo, it.PR, err)
		}
		fmt.Printf("Merged %s#%d; #%d is done. The next pass deletes its box.\n", it.Repo, it.PR, id)
		return nil
	},
}

var backlogCancelCmd = &cobra.Command{
	Use:   "cancel <id>",
	Short: "Stop working on an item (its pull request and branch stay)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		id, err := backlogID(args[0])
		if err != nil {
			return err
		}
		if err := cancelBacklogItem(id); err != nil {
			return err
		}
		fmt.Printf("Cancelled #%d; the next pass deletes its boxes.\n", id)
		return nil
	},
}

var backlogChangeCmd = &cobra.Command{
	Use:   "change <id> <what to change|->",
	Short: "Ask for changes to an item's pull request (- reads them from stdin)",
	Long: `Asks for changes to an item's pull request: a follow-up run (claude
--pr) makes them on its branch, pushes, and comments on the pull request,
once no other run of the item is going. Asking again before that run
starts adds to what it's told. An item that needs you becomes active
again.`,
	Args: cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		id, err := backlogID(args[0])
		if err != nil {
			return err
		}
		text := args[1]
		if text == "-" {
			if text, err = readAllLimited(os.Stdin, 1<<20); err != nil {
				return err
			}
		}
		if err := requestBacklogChange(id, text); err != nil {
			return err
		}
		fmt.Printf("Asked for changes on #%d; the next pass starts a run for them.\n", id)
		return nil
	},
}

var backlogRetryCmd = &cobra.Command{
	Use:   "retry <id>",
	Short: "Give an item that needs you one more run of each kind",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		id, err := backlogID(args[0])
		if err != nil {
			return err
		}
		if err := retryBacklogItem(id); err != nil {
			return err
		}
		fmt.Printf("#%d is active again.\n", id)
		return nil
	},
}

var backlogLimitCmd = &cobra.Command{
	Use:   "limit",
	Short: "Show or set how many runs go at once",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		var global, perRepo *int
		if cmd.Flags().Changed("global") {
			global = &backlogGlobal
		}
		if cmd.Flags().Changed("per-repo") {
			perRepo = &backlogPerRepo
		}
		l, err := setBacklogLimits(global, perRepo)
		if err != nil {
			return err
		}
		fmt.Printf("At most %d runs at once, %d per repository.\n", l.Global, l.PerRepo)
		return nil
	},
}

func init() {
	addOutputFlag(backlogCmd)
	addOutputFlag(backlogLsCmd)
	for _, c := range []*cobra.Command{backlogCmd, backlogLsCmd} {
		c.Flags().BoolVarP(&backlogAll, "all", "a", false, "also list done and cancelled items")
	}
	backlogAddCmd.Flags().StringVarP(&backlogRepo, "repo", "R", "", "GitHub repository (owner/name; default: this directory's origin)")
	backlogAddCmd.Flags().IntVarP(&backlogPriority, "priority", "p", 0, "higher starts first")
	backlogAddCmd.Flags().StringVar(&backlogModel, "model", "", "model for its runs (claude --model)")
	backlogAddCmd.Flags().StringVar(&backlogHarness, "harness", "", "harness for its runs (claude --harness: a directory, a name[@ref], or none; default pr-only)")
	backlogMergeCmd.Flags().StringVar(&backlogMethod, "method", "squash", "merge, squash or rebase")
	backlogLimitCmd.Flags().IntVar(&backlogGlobal, "global", 0, "runs at once in all")
	backlogLimitCmd.Flags().IntVar(&backlogPerRepo, "per-repo", 0, "runs at once on one repository")
	backlogCmd.AddCommand(backlogLsCmd, backlogAddCmd, backlogDispatchCmd, backlogMergeCmd, backlogCancelCmd, backlogChangeCmd, backlogRetryCmd, backlogLimitCmd)
	rootCmd.AddCommand(backlogCmd)
}

func mustBacklogPath() string {
	p, err := backlog.Path()
	if err != nil {
		return "backlog.json"
	}
	return p
}

func backlogID(s string) (int, error) {
	id, err := strconv.Atoi(strings.TrimPrefix(s, "#"))
	if err != nil || id < 1 {
		return 0, fmt.Errorf("%q: use an item's number, as boxctl backlog lists it", s)
	}
	return id, nil
}

func addBacklogItem(repo, goal, model, harness string, priority int) (*backlog.Item, error) {
	ctx, cancel := backlogCtx()
	defer cancel()
	return backlogLocal().Add(ctx, repo, goal, model, harness, priority)
}

// setBacklogLimits sets the limits given (nil leaves one as it is) and
// returns them all: `backlog limit` and :backlog's L.
func setBacklogLimits(global, perRepo *int) (backlog.Limits, error) {
	ctx, cancel := backlogCtx()
	defer cancel()
	return backlogLocal().SetLimits(ctx, global, perRepo)
}

// changeBacklogItem applies fn to item id.
func changeBacklogItem(id int, fn func(it *backlog.Item) error) error {
	ctx, cancel := backlogCtx()
	defer cancel()
	return backlogLocal().Change(ctx, id, fn)
}

// backlogDo does one of Local's item commands to item id.
func backlogDo(do func(l *backlog.Local, ctx context.Context, id int) error, id int) error {
	ctx, cancel := backlogCtx()
	defer cancel()
	return do(backlogLocal(), ctx, id)
}

func cancelBacklogItem(id int) error { return backlogDo((*backlog.Local).Cancel, id) }

// markBacklogMerged records a merge made here at once (Local.Merged).
func markBacklogMerged(id int) error { return backlogDo((*backlog.Local).Merged, id) }

func retryBacklogItem(id int) error { return backlogDo((*backlog.Local).Retry, id) }

func requestBacklogChange(id int, text string) error {
	ctx, cancel := backlogCtx()
	defer cancel()
	return backlogLocal().RequestChange(ctx, id, text)
}

func runBacklogLs(cmd *cobra.Command, args []string) error {
	format, err := outputFormat(cmd)
	if err != nil {
		return err
	}
	q, err := loadBacklog()
	if err != nil {
		return err
	}
	var items []*backlog.Item
	for _, it := range q.Sorted() {
		if backlogAll || it.State != backlog.Done && it.State != backlog.Cancelled {
			items = append(items, it)
		}
	}
	if format == "json" {
		if items == nil {
			items = []*backlog.Item{}
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(items)
	}
	if len(items) == 0 {
		fmt.Fprintln(os.Stderr, "The backlog is empty: boxctl backlog add --repo owner/name \"a task description\".")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "ID\tPRI\tREPO\tSTATE\tRUN\tPR\tNOTE\tTASK")
	for _, it := range items {
		_, _ = fmt.Fprintf(w, "%d\t%d\t%s\t%s\t%s\t%s\t%s\t%s\n", it.ID, it.Priority, it.Repo, it.State, backlogRunText(it), backlogPRText(it), truncate(orDash(it.Note), 50), truncate(firstLine(it.Goal), 50))
	}
	return w.Flush()
}

// backlogRunText is an item's RUN cell: its current run's kind and box, or
// how many it had.
func backlogRunText(it *backlog.Item) string {
	if r := it.Current(); r != nil {
		return string(r.Kind) + " " + r.Box
	}
	if len(it.Runs) == 0 {
		return "-"
	}
	return fmt.Sprintf("%d run(s)", len(it.Runs))
}

func backlogPRText(it *backlog.Item) string {
	switch {
	case it.PR == 0:
		return "-"
	case it.ReadySHA != "":
		return fmt.Sprintf("#%d ready", it.PR)
	}
	return fmt.Sprintf("#%d", it.PR)
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return line
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

func readAllLimited(f *os.File, max int64) (string, error) {
	buf := make([]byte, 0, 4096)
	tmp := make([]byte, 4096)
	for int64(len(buf)) <= max {
		n, err := f.Read(tmp)
		buf = append(buf, tmp[:n]...)
		if err != nil {
			break
		}
	}
	if int64(len(buf)) > max {
		return "", fmt.Errorf("a task description over %d bytes", max)
	}
	return string(buf), nil
}

// backlogCtx is a context for one quick backlog call from the tui.
func backlogCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), time.Minute)
}
