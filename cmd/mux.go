package cmd

import (
	"fmt"
	"os"

	boxrun "github.com/cdalar/onctl/pkg/run"
)

// A multiplexer keeps an agent's session running on the box between
// attaches -- across a detach, a dropped connection, a --detach start.
// herdr (herdr.dev) is the default; --mux tmux picks tmux.
// herdr is a terminal workspace manager made for coding agents, which
// tells a working one from a blocked one from an idle one, and shows
// every workspace on the box in one window. Which one a box uses is recorded on it
// (boxrun.MuxMarker) when a session starts, so later runs -- attaching again,
// claude ls -- look for the session where it is without being told.
type multiplexer = boxrun.Multiplexer

// tmuxMux and herdrMux are onctl's pkg/run's.
type (
	tmuxMux  = boxrun.Tmux
	herdrMux = boxrun.Herdr
)

const muxEnv = "BOXCTL_MUX"

var (
	// mux is the running command's multiplexer: --mux, or the box's.
	mux multiplexer = tmuxMux{}
	// muxArg is --mux; muxExplicit says it was given, so it beats the
	// box's marker.
	muxArg      string
	muxExplicit bool
)

// muxNamed is the multiplexer called name.
func muxNamed(name string) (multiplexer, error) {
	m, err := boxrun.MuxNamed(name)
	if err != nil {
		return nil, fmt.Errorf("--mux must be tmux or herdr, not %q", name)
	}
	return m, nil
}

// defaultMux is a's --mux default: BOXCTL_MUX, else the agent's own
// (herdr for claude).
func (a *boxAgent) defaultMux() string {
	if v := os.Getenv(muxEnv); v != "" {
		return v
	}
	if a.mux != "" {
		return a.mux
	}
	return "tmux"
}
