package cmd

import (
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/boxctl-io/boxctl-cli/internal/backlog"
	client "github.com/cdalar/onctl/pkg/boxesapi"
	"github.com/cdalar/onctl/pkg/forge"
)

// The backlog's loop: what a pass observes and what it does about it. The
// decisions are internal/backlog's (Decide); this is the I/O around them,
// shared by boxctl board (a pass every backlogPassEvery while it's open) and
// `boxctl backlog dispatch` (the same, with no screen). A run is `boxctl claude
// --repo R --box <name> --run-kind K --task "..."` (plus --pr N for a follow-up) run as
// a child process, its output kept in ~/.boxctl/backlog/logs/<box>.log.

// backlogPassEvery paces the passes.
const backlogPassEvery = 30 * time.Second

// backlogBackoff is how long new runs wait after boxctl refused a box.
const backlogBackoff = 2 * time.Minute

type backlogRunner struct {
	path  string
	c     *client.Client
	owner string // who this loop is, in the backlog file's Loop
	exe   string // this boxctl, to run `boxctl claude` with

	mu        sync.Mutex
	launching map[string]bool // boxes whose boxctl claude is running
	wg        sync.WaitGroup

	forgeMu sync.Mutex
	code    forge.Code // the forge, once found
}

func newBacklogRunner(c *client.Client) (*backlogRunner, error) {
	path, err := backlog.Path()
	if err != nil {
		return nil, err
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("finding boxctl: %w", err)
	}
	host, _ := os.Hostname()
	return &backlogRunner{path: path, c: c, exe: exe, owner: fmt.Sprintf("%s:%d", host, os.Getpid()), launching: map[string]bool{}}, nil
}

// errLoopHeld: another boxctl board or `backlog dispatch` is running the passes.
type errLoopHeld struct{ holder string }

func (e errLoopHeld) Error() string {
	return "another boxctl (" + e.holder + ") is running the backlog"
}

// backlogEvent is something a pass did or failed to do, for the board's
// flash or `backlog dispatch`'s output.
type backlogEvent struct {
	text string
	err  bool
}

// pass observes, decides and acts once. It returns what it did.
func (r *backlogRunner) pass(ctx context.Context) ([]backlogEvent, error) {
	q, err := backlog.Load(r.path)
	if err != nil {
		return nil, err
	}
	if !hasOpenItems(q) {
		return nil, nil
	}
	now := time.Now()
	obs := backlog.Obs{Now: now, PRs: map[int]*backlog.PR{}}
	var events []backlogEvent
	listCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	vms, lerr := r.c.List(listCtx)
	cancel()
	if lerr != nil {
		events = append(events, backlogEvent{"listing boxes: " + lerr.Error(), true})
	} else {
		obs.Boxes = backlogBoxes(vms)
	}
	// Each active item's PR, 4 at a time.
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for _, it := range q.Items {
		if it.State != backlog.Active || it.PR == 0 || it.Current() != nil {
			continue
		}
		wg.Add(1)
		go func(id int, repo string, n int, branch string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			pr, err := r.observePR(ctx, repo, n, branch)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				events = append(events, backlogEvent{fmt.Sprintf("%s#%d: %v", repo, n, err), true})
				return
			}
			obs.PRs[id] = pr
		}(it.ID, it.Repo, it.PR, it.Branch)
	}
	wg.Wait()

	var acts []backlog.Action
	err = backlog.Update(r.path, func(q *backlog.Backlog) error {
		if holder, ok := q.Claim(r.owner, now); !ok {
			return errLoopHeld{holder}
		}
		r.mu.Lock()
		obs.Launching = maps.Clone(r.launching)
		r.mu.Unlock()
		acts = backlog.Decide(q, obs)
		return nil
	})
	if err != nil {
		return events, err
	}
	for _, a := range acts {
		if e := r.do(ctx, a); e.text != "" {
			events = append(events, e)
		}
	}
	return events, nil
}

func hasOpenItems(q *backlog.Backlog) bool {
	return slices.ContainsFunc(q.Items, func(it *backlog.Item) bool {
		return it.State == backlog.Queued || it.State == backlog.Active
	})
}

// inFlight is how many launches are still running.
func (r *backlogRunner) inFlight() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.launching)
}

// release gives the loop up (on exit), once launches still running
// have recorded how they went.
func (r *backlogRunner) release() {
	r.wg.Wait()
	if _, err := os.Stat(r.path); err != nil {
		return // never used: don't make the file
	}
	_ = backlog.Update(r.path, func(q *backlog.Backlog) error { q.Release(r.owner); return nil })
}

// backlogBoxes is what the engine needs of every box.
func backlogBoxes(vms []client.VM) map[string]backlog.Box {
	boxes := make(map[string]backlog.Box, len(vms))
	for _, vm := range vms {
		b := backlog.Box{State: vm.State}
		if st, err := parseGoalStatus(vm.RunStatus); err == nil && st != nil {
			b.Status, b.PRURL, b.Branch, b.Error = st.Status, st.PRURL, st.Branch, st.Error
		}
		if b.Branch == "" {
			b.Branch = vm.Labels["boxctl.branch"]
		}
		boxes[vm.Name] = b
	}
	return boxes
}

// do carries one action out.
func (r *backlogRunner) do(ctx context.Context, a backlog.Action) backlogEvent {
	switch a.Kind {
	case backlog.Launch:
		r.launch(a)
		return backlogEvent{text: fmt.Sprintf("#%d: starting a %s run on %s", a.Item, a.Run, a.Box)}
	case backlog.RemoveBox:
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		if err := destroyBox(ctx, r.c, a.Box); err != nil {
			return backlogEvent{fmt.Sprintf("#%d: deleting %s: %v", a.Item, a.Box, err), true}
		}
		return backlogEvent{text: fmt.Sprintf("#%d: deleted %s", a.Item, a.Box)}
	case backlog.Rerun:
		code, err := r.forge(ctx)
		if err != nil {
			return backlogEvent{fmt.Sprintf("#%d: re-running %s's failed jobs: %v", a.Item, a.Repo, err), true}
		}
		for _, id := range a.RunIDs {
			if err := code.RerunFailed(ctx, a.Repo, id); err != nil {
				return backlogEvent{fmt.Sprintf("#%d: re-running %s's failed jobs: %v", a.Item, a.Repo, err), true}
			}
		}
		return backlogEvent{text: fmt.Sprintf("#%d: re-running the failed jobs of %s#%d", a.Item, a.Repo, a.PR)}
	case backlog.UpdateBranch:
		code, err := r.forge(ctx)
		if err == nil {
			err = code.UpdateBranch(ctx, a.Repo, a.PR, a.SHA)
		}
		if err != nil {
			return backlogEvent{fmt.Sprintf("#%d: updating %s#%d's branch: %v", a.Item, a.Repo, a.PR, err), true}
		}
		return backlogEvent{text: fmt.Sprintf("#%d: updating %s#%d's branch with its base", a.Item, a.Repo, a.PR)}
	}
	return backlogEvent{}
}

// destroyBox deletes a run's box; one already gone is no error.
func destroyBox(ctx context.Context, c *client.Client, name string) error {
	if err := c.Destroy(ctx, name); err != nil && !strings.Contains(err.Error(), "not found") {
		return err
	}
	return nil
}

// backlogLaunchArgs is the boxctl command line of a run, less the binary.
func backlogLaunchArgs(a backlog.Action) []string {
	args := []string{"claude", "--repo", a.Repo, "--box", a.Box, "--backlog-item", strconv.Itoa(a.Item), "--run-kind", string(a.Run), "--task", a.Goal}
	if a.Run != backlog.Code && a.PR != 0 {
		args = append(args, "--pr", strconv.Itoa(a.PR))
	}
	if a.Model != "" {
		args = append(args, "--model", a.Model)
	}
	if a.Harness != "" {
		args = append(args, "--harness", a.Harness)
	}
	if apiURLFlag != "" {
		args = append(args, "--api-url", apiURLFlag)
	}
	return args
}

// backlogLogPath is where a run's boxctl claude output goes.
func backlogLogPath(backlogPath, box string) string {
	return filepath.Join(filepath.Dir(backlogPath), "backlog", "logs", box+".log")
}

// launchCommand runs a launch; a variable so tests stand in for boxctl
// claude. It returns the end of its output, for a failure's reason.
var launchCommand = func(exe string, args []string, logPath string) (string, error) {
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		return "", err
	}
	log, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", err
	}
	defer func() { _ = log.Close() }()
	tail := &tailBuffer{max: 4096}
	c := exec.Command(exe, args...)
	c.Stdout, c.Stderr = log, io.MultiWriter(log, tail)
	err = c.Run()
	return tail.String(), err
}

// launch starts a run's boxctl claude in the background and records how
// it went when it returns.
func (r *backlogRunner) launch(a backlog.Action) {
	r.mu.Lock()
	r.launching[a.Box] = true
	r.mu.Unlock()
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		out, err := launchCommand(r.exe, backlogLaunchArgs(a), backlogLogPath(r.path, a.Box))
		_ = backlog.Update(r.path, func(q *backlog.Backlog) error {
			it := q.Item(a.Item)
			if it == nil {
				return nil
			}
			run := it.Current()
			if run == nil || run.Box != a.Box {
				return nil
			}
			if err == nil {
				run.Launched = true
				return nil
			}
			why := claudeFailure(out, err)
			now := time.Now()
			if isRefusal(why) {
				// boxctl said no box now: not the run's fault, so it never was.
				it.Runs = it.Runs[:len(it.Runs)-1]
				if len(it.Runs) == 0 && it.PR == 0 {
					it.State = backlog.Queued
				}
				q.Backoff, q.BackoffWhy = now.Add(backlogBackoff), why
				it.Note = "boxctl refused a box: " + why
				return nil
			}
			run.Ended, run.Outcome, run.Error = &now, backlog.OutcomeFailed, "starting it: "+why
			return nil
		})
		r.mu.Lock()
		delete(r.launching, a.Box)
		r.mu.Unlock()
	}()
}

// isRefusal: boxctl's words for a refused box (internal/client's
// refusalMessage).
func isRefusal(msg string) bool {
	return strings.Contains(msg, "active boxes") || strings.Contains(msg, "at capacity")
}

// backlogForge is the forge the backlog's pull requests are on: GitHub,
// with the token gh would use. A variable so tests can stand in for it.
var backlogForge = func(ctx context.Context) (forge.Code, error) {
	token, err := forge.GitHubToken(ctx, "github.com")
	if err != nil {
		return nil, err
	}
	return forge.NewGitHub("github.com", token), nil
}

// forge is backlogForge, found once.
func (r *backlogRunner) forge(ctx context.Context) (forge.Code, error) {
	r.forgeMu.Lock()
	defer r.forgeMu.Unlock()
	if r.code == nil {
		code, err := backlogForge(ctx)
		if err != nil {
			return nil, err
		}
		r.code = code
	}
	return r.code, nil
}

// observePR asks the forge how pull request n of repo is.
func (r *backlogRunner) observePR(ctx context.Context, repo string, n int, branch string) (*backlog.PR, error) {
	code, err := r.forge(ctx)
	if err != nil {
		return nil, err
	}
	p, err := code.PR(ctx, repo, n, branch)
	if err != nil {
		return nil, err
	}
	pr := backlog.PR(*p)
	return &pr, nil
}

// mergeBacklogItem merges its pull request at the head CI passed on.
func mergeBacklogItem(ctx context.Context, it *backlog.Item, method string) error {
	if it.PR == 0 {
		return fmt.Errorf("#%d has no pull request yet", it.ID)
	}
	if it.ReadySHA == "" {
		return fmt.Errorf("#%d isn't ready to merge (%s)", it.ID, orDash(it.Note))
	}
	code, err := backlogForge(ctx)
	if err != nil {
		return err
	}
	return code.Merge(ctx, it.Repo, it.PR, method, it.ReadySHA)
}
