package cmd

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/boxctl-io/boxctl-cli/internal/client"
	"golang.org/x/term"

	boxrun "github.com/cdalar/onctl/pkg/run"
)

// cloneProject clones url's default branch to dir on the box -- the same
// absolute path as here -- and starts branch from it, for Claude to work
// on. Nothing local goes: not uncommitted changes, not unpushed commits.
// A private GitHub repository needs the token stored on the box first.
func cloneProject(ctx context.Context, box *boxSSH, dir, url, branch string) error {
	if err := box.Run(ctx, boxrun.CloneScript(url, dir, branch), nil); err != nil {
		return fmt.Errorf("cloning %s on %s: %w", url, box.Name, err)
	}
	sayDone("Cloned %s %s", bold(strings.TrimSuffix(strings.TrimPrefix(url, "https://github.com/"), ".git")), dim("on branch "+branch))
	return nil
}

// uploadProgress draws a progress bar on stderr for an upload of total
// bytes, counted by its Write -- only on a terminal, where \r redraws
// the line; elsewhere it's silent.
type uploadProgress struct {
	label     string
	total     int64
	done      int64
	lastPrint time.Time
	show      bool
}

// uploads is pkg/run's progress hook as boxctl draws it: a bar, or the
// spinner's text under one.
var uploads boxrun.Uploads = func(label string, total int64) boxrun.Upload {
	return newUploadProgress(label, total)
}

func newUploadProgress(label string, total int64) *uploadProgress {
	return &uploadProgress{label: label, total: total, show: term.IsTerminal(int(os.Stderr.Fd()))}
}

func (p *uploadProgress) Write(b []byte) (int, error) {
	p.done += int64(len(b))
	// Under a spinner the progress is its text, not a bar of its own.
	if sp := currentSpinner(); sp != nil {
		if time.Since(p.lastPrint) >= 200*time.Millisecond {
			sp.setDetail(p.spinText())
			p.lastPrint = time.Now()
		}
		return len(b), nil
	}
	if p.show && time.Since(p.lastPrint) >= 200*time.Millisecond {
		fmt.Fprint(os.Stderr, "\r\033[K"+p.line())
		p.lastPrint = time.Now()
	}
	return len(b), nil
}

// finish draws the bar a last time, full when the upload succeeded, and
// ends its line so what's printed next doesn't land on it -- or, under a
// spinner, gives it back its own message, so a finished upload's last
// percentage isn't left there looking stuck.
func (p *uploadProgress) Finish(ok bool) {
	if sp := currentSpinner(); sp != nil {
		sp.setDetail("")
		return
	}
	if !p.show {
		return
	}
	if ok {
		p.done = p.total
	}
	fmt.Fprintln(os.Stderr, "\r\033[K"+p.line())
}

// spinText is the progress as a spinner's text: "label 42% (2.1 MB / 5.0 MB)".
func (p *uploadProgress) spinText() string {
	done := min(p.done, p.total)
	pct := 100.0
	if p.total > 0 {
		pct = float64(done) / float64(p.total) * 100
	}
	return fmt.Sprintf("%s %s %s", p.label, bold(fmt.Sprintf("%.0f%%", pct)),
		dim(fmt.Sprintf("(%s / %s)", client.FormatBytes(done), client.FormatBytes(p.total))))
}

// line is the bar: label, [####----], bytes sent of total, percentage.
// done counts tar headers too, so it can pass total a little: capped.
func (p *uploadProgress) line() string {
	const width = 24
	done := min(p.done, p.total)
	frac := 1.0
	if p.total > 0 {
		frac = float64(done) / float64(p.total)
	}
	filled := int(frac * width)
	return fmt.Sprintf("%s [%s%s] %s / %s %3.0f%%", p.label,
		strings.Repeat("#", filled), strings.Repeat("-", width-filled),
		client.FormatBytes(done), client.FormatBytes(p.total), frac*100)
}
