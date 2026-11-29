package cmd

import (
	"context"

	"github.com/boxctl-io/boxctl-cli/internal/client"

	boxrun "github.com/cdalar/onctl/pkg/run"
)

// claudeBoxes is where a boxctl run's box comes from, as onctl's pkg/run
// takes it: boxctl's own boxes, reached through `boxctl ssh-proxy` with
// boxctl's key. Its own rather than pkg/run's ServiceBoxes because a box
// boxctl creates gets what only boxctl's server has: the run's labels
// (newBoxLabels, the model's too) and an image picked for the project's
// stack.
type claudeBoxes struct {
	c *client.Client
	// dir is the local project, whose stack picks a new box's image when
	// --image isn't given; "" for none (a --repo run picks its own).
	dir string
}

// Open resumes the box, or creates it when create is set, sets its idle
// TTL when it's new or spec says to, and authorizes boxctl's key on it.
func (b *claudeBoxes) Open(ctx context.Context, name string, spec boxrun.BoxSpec, create bool) (*boxSSH, bool, error) {
	created, err := ensureClaudeBox(ctx, b.c, name, b.dir, create)
	if err != nil {
		return nil, created, err
	}
	key, err := boxrun.EnsureKey()
	if err != nil {
		return nil, created, err
	}
	// Two independent API calls: no reason to wait for one before the other.
	var ttlErr, authErr error
	inParallel(
		func() {
			if (created || spec.SetIdleTTL) && spec.IdleTTL != 0 {
				_, ttlErr = b.c.SetIdleTTL(ctx, name, spec.IdleTTL)
			}
		},
		func() { authErr = authorizeKey(ctx, b.c, name, key) },
	)
	if ttlErr != nil {
		sayWarn("couldn't set %s's idle TTL: %v", name, ttlErr)
	}
	if authErr != nil {
		return nil, created, authErr
	}
	box, err := newBoxSSH(name, key)
	return box, created, err
}

func (b *claudeBoxes) Destroy(ctx context.Context, name string) error {
	return b.c.Destroy(ctx, name)
}

func (b *claudeBoxes) List(ctx context.Context) ([]boxrun.BoxInfo, error) {
	vms, err := b.c.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]boxrun.BoxInfo, 0, len(vms))
	for _, vm := range vms {
		out = append(out, boxrun.BoxInfo{Name: vm.Name, State: vm.State})
	}
	return out, nil
}

// claudeSpec is a box as --idle-ttl asks for it: set on a new box, and on
// one that's there when setTTL (--idle-ttl given).
func claudeSpec(setTTL bool) boxrun.BoxSpec {
	return boxrun.BoxSpec{IdleTTL: claudeIdle, SetIdleTTL: setTTL}
}

var _ boxrun.Boxes = (*claudeBoxes)(nil)
