package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/cdalar/onctl/pkg/backlog"
	client "github.com/cdalar/onctl/pkg/boxesapi"
	"github.com/cdalar/onctl/pkg/forge"
)

// The backlog's loop is onctl's pkg/backlog (Dispatcher: a pass observes,
// Decide decides, it acts); this is boxctl's part, shared by boxctl board
// (a pass every backlog.PassEvery while it's open) and `boxctl backlog
// dispatch` (the same, with no screen). A run is `boxctl claude --repo R
// --box <name> --run-kind K --task "..."` (plus --pr N for a follow-up)
// run as a child process, its output kept in
// ~/.boxctl/backlog/logs/<box>.log.

// newBacklogRunner is the backlog's loop, run here: pkg/backlog's
// Dispatcher on this machine's backlog, launching each run as a child
// boxctl claude.
func newBacklogRunner(c *client.Client) (*backlog.Dispatcher, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("finding boxctl: %w", err)
	}
	l := backlogLocal()
	host, _ := os.Hostname()
	return &backlog.Dispatcher{
		Store: l, Path: l.Path, Boxes: c, Owner: fmt.Sprintf("%s:%d", host, os.Getpid()),
		Forge: func(ctx context.Context) (forge.Code, error) { return backlogForge(ctx) },
		Launch: func(_ context.Context, a backlog.Action) error {
			out, err := launchCommand(exe, backlogLaunchArgs(a), backlogLogPath(l.Path, a.Box))
			if err != nil {
				return errors.New(claudeFailure(out, err))
			}
			return nil
		},
	}, nil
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

// backlogForge is the forge the backlog's pull requests are on: GitHub,
// with the token gh would use. A variable so tests can stand in for it.
var backlogForge = backlog.GitHub

// mergeBacklogItem merges its pull request at the head CI passed on.
func mergeBacklogItem(ctx context.Context, it *backlog.Item, method string) error {
	code, err := backlogForge(ctx)
	if err != nil {
		return err
	}
	return backlog.Merge(ctx, code, it, method)
}
