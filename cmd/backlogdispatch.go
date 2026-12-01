package cmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/cdalar/onctl/pkg/backlog"
	client "github.com/cdalar/onctl/pkg/boxesapi"
	"github.com/cdalar/onctl/pkg/forge"

	boxrun "github.com/cdalar/onctl/pkg/run"
)

// The backlog's loop is onctl's pkg/backlog (Dispatcher: a pass observes,
// Decide decides, it acts); this is boxctl's part, shared by boxctl board
// (a pass every backlog.PassEvery while it's open) and `boxctl backlog
// dispatch` (the same, with no screen). A run is started here, as
// onctl's is (backlog.StartOptions, run.StartUnattended), with what
// boxctl adds -- its harness, model and image -- and what that says kept
// in ~/.boxctl/backlog/logs/<box>.log.

// newBacklogRunner is the backlog's loop, run here: pkg/backlog's
// Dispatcher on this machine's backlog, starting each run itself.
func newBacklogRunner(c *client.Client) (*backlog.Dispatcher, error) {
	l := backlogLocal()
	host, _ := os.Hostname()
	return &backlog.Dispatcher{
		Store: l, Path: l.Path, Boxes: c, Owner: fmt.Sprintf("%s:%d", host, os.Getpid()),
		Forge: func(ctx context.Context) (forge.Code, error) { return backlogForge(ctx) },
		Launch: func(ctx context.Context, a backlog.Action) error {
			return launchBacklogRun(ctx, c, a, backlogLogPath(l.Path, a.Box))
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

// backlogLogPath is where what starting a run says goes.
func backlogLogPath(backlogPath, box string) string {
	return filepath.Join(filepath.Dir(backlogPath), "backlog", "logs", box+".log")
}

// launchBacklogRun starts a's run, what it says going to logPath; a
// variable so tests stand in for it. Two may run at once, so it reads
// no run's settings from boxctl claude's flags: the harness and model
// are a's, the credentials found here, each time.
var launchBacklogRun = func(ctx context.Context, c *client.Client, a backlog.Action, logPath string) error {
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		return err
	}
	log, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = log.Close() }()
	err = startBacklogRun(ctx, c, a, log)
	if err != nil {
		_, _ = fmt.Fprintf(log, "error: %v\n", err)
	}
	return err
}

func startBacklogRun(ctx context.Context, c *client.Client, a backlog.Action, log io.Writer) error {
	note := func(format string, args ...any) { _, _ = fmt.Fprintf(log, format+"\n", args...) }
	env, apiKey, err := claudeEnv(claudeAuthToken)
	if err != nil {
		return fmt.Errorf("a backlog run goes on without you: %w", err)
	}
	token, err := readGitHubToken(ctx)
	if err != nil {
		return err
	}
	h, err := pickHarness(ctx, a.Harness, true, note)
	if err != nil {
		return err
	}
	m, err := muxNamed(claudeAgent.defaultMux())
	if err != nil {
		return err
	}
	image, why := runImage(ctx, c, "", []string{a.Repo}, token)
	if why != "" {
		note("image %s (%s)", image, why)
	}
	proxy, err := sshProxyCommand()
	if err != nil {
		return err
	}
	boxes := &boxrun.ServiceBoxes{Client: c, Proxy: proxy, ReadyTimeout: claudeReadyTimeout,
		Where: "on the boxes server", Progress: log, Stderr: log}
	o, task, err := backlogStart(a, h, boxrun.Options{
		Spec:  boxrun.BoxSpec{Image: image, Size: claudeSize, IdleTTL: claudeIdle},
		Agent: claudeAgent.runAgent(), Mux: m,
		GitHubToken: func(string, string) (string, error) { return token, nil },
		Env:         env, APIKey: apiKey,
		Command: "boxctl claude", Destroy: "boxctl rm",
		Progress: log,
	}, log)
	if err != nil {
		return err
	}
	return boxrun.StartUnattended(ctx, boxes, o, task)
}

// backlogStart is a's run as pkg/run starts it (backlog.StartOptions on
// top of o), with boxctl's part: the model -- a's, else h's or your
// settings' -- as claude's flags and the box's labels, and h put on the
// box. What it picks is said on out.
func backlogStart(a backlog.Action, h *harness, o boxrun.Options, out io.Writer) (boxrun.Options, boxrun.Task, error) {
	var args []string
	if a.Model != "" {
		args = []string{"--model", a.Model}
	}
	model, err := resolveModel(args, modelSources(h, cfg))
	if err != nil {
		return o, boxrun.Task{}, err
	}
	_, _ = fmt.Fprintln(out, model.describe(boxModelSettings(h)))
	a.Model = "" // in args, with what else claude gets
	o.Args = append(append(model.args(), args...), o.Args...)
	if h != nil {
		o.Configure = func(ctx context.Context, box *boxSSH) error { return h.applyTo(ctx, box, out) }
	}
	o, task := backlog.StartOptions(a, o)
	for k, v := range model.labels() {
		if v != "" {
			o.Spec.Labels[k] = v
		}
	}
	return o, task, nil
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
