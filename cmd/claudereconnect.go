package cmd

import (
	"context"
	"errors"
	"fmt"
	"time"

	boxrun "github.com/cdalar/onctl/pkg/run"
)

// errConnectionLost: ssh lost its connection to the box, as opposed to
// the session ending or you detaching -- what run.SSH.Attach returns,
// with the terminal reset.
var errConnectionLost = boxrun.ErrConnectionLost

// reconnectProbeTimeout bounds one check whether the box is reachable
// again, so a connection that hangs rather than fails is retried.
const reconnectProbeTimeout = 20 * time.Second

// reconnectMaxDelay caps the wait between checks.
const reconnectMaxDelay = 15 * time.Second

// reattach runs attach, and again each time the connection drops under it
// (on a train, through a tunnel), once the box is reachable again and the
// session still running there; Claude runs in a multiplexer, so it never
// noticed.
// It returns attach's result when the session ends or you detach, nil if
// the session ended while the connection was down, and errConnectionLost
// if you gave up waiting (Ctrl-C).
func reattach(ctx context.Context, box *boxSSH, sess workspace, attach func() error) error {
	for {
		err := attach()
		if !errors.Is(err, errConnectionLost) {
			return err
		}
		running, err := awaitBox(ctx, box, sess)
		if err != nil {
			return errConnectionLost
		}
		if !running {
			sayNote("%s ended on %s while the connection was down", agent.title, box.Name)
			return nil
		}
		sayDone("Reconnected to %s", bold(box.Name))
	}
}

// awaitBox waits until the box can be reached again and reports whether
// sess is still running there. It stops waiting only when ctx is
// cancelled.
func awaitBox(ctx context.Context, box *boxSSH, sess workspace) (running bool, err error) {
	// The shared connection rode the same tunnel: start a new one.
	box.Close()
	sp := startSpinner(fmt.Sprintf("Lost the connection to %s -- reconnecting (Ctrl-C to stop)", bold(box.Name)))
	delay := time.Second
	for {
		probe, cancel := context.WithTimeout(ctx, reconnectProbeTimeout)
		running, err = sessionAlive(probe, box, sess)
		cancel()
		if err == nil {
			sp.end("")
			return running, nil
		}
		select {
		case <-ctx.Done():
			sp.fail("Stopped reconnecting to " + bold(box.Name))
			return false, ctx.Err()
		case <-time.After(delay):
		}
		delay = min(2*delay, reconnectMaxDelay)
	}
}

// sessionAlive reports whether sess is running on the box, or an error if
// the box can't be reached. Quietly: ssh's and the tunnel's complaints
// would only repeat, under the spinner, that the network is down.
func sessionAlive(ctx context.Context, box *boxSSH, sess workspace) (bool, error) {
	return box.Reachable(ctx, mux.running(sess))
}
