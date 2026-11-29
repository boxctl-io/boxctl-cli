package cmd

import (
	"context"
	"fmt"
	"path/filepath"
	"time"
)

// An ephemeral run -- boxctl claude without --keep, --box,
// --detach or --workspace -- gets a box of its own, created for this run and
// deleted when it ends: the session quits or setup fails.
// Not when you detach or the connection drops (that's reconnected, and if
// you give up on it): the box is kept, its session still running (see
// startSession). Before the box goes, its branches and
// uncommitted work are fetched here as box/* (the same as boxctl claude
// fetch), so nothing Claude did is lost with it.

// ephemeralRun reports whether this run's box is deleted when it ends.
// Call it after checkSessionFlags, which turns --own-box into --box.
func ephemeralRun() bool {
	return !claudeKeep && claudeBox == "" && !claudeDetach && claudeWorkspace == ""
}

// ephemeralBoxName is a fresh box name for this project:
// <project>-<slug>-<id>, the slug from --prompt if there is one (see
// boxName).
func ephemeralBoxName(ctx context.Context, dir string) (boxName, error) {
	return newBoxName(ctx, filepath.Base(dir), claudePrompt)
}

// discardBox deletes this run's box.
func discardBox(name string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	sp := startSpinner("Deleting " + bold(name))
	if err := newClient().Destroy(ctx, name); err != nil {
		sp.fail(fmt.Sprintf("Couldn't delete %s: %v -- delete it with boxctl rm %s", name, err, name))
		return
	}
	sp.finish("Deleted " + bold(name))
}
