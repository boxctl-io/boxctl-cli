package cmd

import (
	"context"
	"fmt"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	client "github.com/cdalar/onctl/pkg/boxesapi"
	"github.com/spf13/cobra"
)

// defaultImage is what create and exec boot when --image isn't given.
// boxctl-vms has no default of its own (a create without an image is a
// 400), so the choice lives here -- keep it in step with boxctl-web's
// DEFAULT_IMAGE (lib/images.ts).
const defaultImage = "debian-slim"

var (
	createApplyFile string
	createImage     string
	createSize      string
	createIdleTTL   time.Duration
	createVars      []string
)

// parseVars turns --vars' NAME=value arguments into the map the server
// takes. Only the shape is checked here: which names and values are
// acceptable is the server's call, and its error says why.
func parseVars(vars []string) (map[string]string, error) {
	env := make(map[string]string, len(vars))
	for _, v := range vars {
		name, value, ok := strings.Cut(v, "=")
		if !ok || name == "" {
			return nil, fmt.Errorf("--vars %q: want NAME=value", v)
		}
		env[name] = value
	}
	return env, nil
}

var createCmd = &cobra.Command{
	Use:     "create [name]",
	Aliases: []string{"up"},
	Short:   "Create a new box",
	Long:    `Creates a new box. Without a name it gets a free one like quiet-otter-1a2b.`,
	Args:    cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		env, err := parseVars(createVars)
		if err != nil {
			return err
		}
		if len(env) > 0 && createApplyFile == "" {
			return fmt.Errorf("--vars needs --apply-file: the variables are for its script")
		}
		var name string
		if len(args) == 1 {
			name = args[0]
		} else {
			n, err := newBoxName(cmd.Context(), "", "")
			if err != nil {
				return err
			}
			name = n.box()
		}
		// The apply-script log tail prints to stdout while we wait, which
		// a spinner would fight with, so that case keeps the plain line.
		var sp *spinner
		if createApplyFile == "" {
			sp = startSpinner("Creating " + bold(name))
		} else {
			fmt.Printf("Creating %s...\n", name)
		}

		c := newClient()
		// With an apply script the server answers only once it has
		// finished (minutes, for something like Rancher), so tail its log
		// off the box meanwhile instead of sitting silent the whole time.
		stopTail := func() {}
		if createApplyFile != "" {
			tailCtx, cancelTail := context.WithCancel(cmd.Context())
			tailDone := make(chan struct{})
			t := &applyLogTail{c: c, box: name, log: "output-" + path.Base(createApplyFile) + ".log"}
			go func() {
				defer close(tailDone)
				t.follow(tailCtx)
			}()
			stopTail = func() {
				cancelTail()
				<-tailDone
				// Whatever the script wrote since the last poll -- best
				// effort, the box may not even exist if the create failed.
				drainCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				t.poll(drainCtx)
			}
		}

		vm, err := c.CreateWithEnv(cmd.Context(), name, createApplyFile, createImage, createSize, nil, env)
		stopTail()
		if err != nil {
			if sp != nil {
				sp.fail(fmt.Sprintf("%s: %v", name, err))
			}
			return err
		}
		created := fmt.Sprintf("Created %s (%s, %s)", bold(vm.Name), stateText(vm.State), sizeLabel(*vm))
		if sp != nil {
			sp.finish(created)
		} else {
			fmt.Println(okMark() + " " + created)
		}
		if cmd.Flags().Changed("idle-ttl") {
			if _, err := c.SetIdleTTL(cmd.Context(), name, createIdleTTL); err != nil {
				return fmt.Errorf("setting %s's idle TTL: %w", name, err)
			}
			fmt.Printf("%s %s\n", dim("•"), dim(fmt.Sprintf("%s pauses after %s unused", name, createIdleTTL)))
		}
		return nil
	},
}

// applyLogPollInterval paces applyLogTail.follow.
const applyLogPollInterval = 2 * time.Second

// applyLogTail relays an apply script's output while create is still
// waiting on it. onctl's CopyAndRunRemoteFile runs the script as
// `./script > ~/.onctl/applyNN/output-<script>.log 2>&1` on the box, so
// this polls that file over Client.Exec (the box runs it as root, same
// user onctl applies as) and prints whatever was appended since the
// last poll. Exec fails until the box is listed, running and ready --
// those errors just mean "not yet" and are ignored.
type applyLogTail struct {
	c   *client.Client
	box string
	log string // file name inside the applyNN dir
	off int64  // bytes of the log already printed
}

func (t *applyLogTail) follow(ctx context.Context) {
	for {
		t.poll(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(applyLogPollInterval):
		}
	}
}

// poll prints the log's bytes past t.off. The file's size is read first
// and reported on stderr, so the new offset comes from the box itself
// rather than from len(stdout) -- which a JSON round trip of non-UTF-8
// output would skew.
func (t *applyLogTail) poll(ctx context.Context) {
	command := fmt.Sprintf(`f=$(ls -t ~/.onctl/apply*/'%s' 2>/dev/null | head -n1); [ -n "$f" ] || exit 0; s=$(stat -c %%s "$f"); tail -c +%d "$f" | head -c $((s-%d)); echo "$s" >&2`,
		t.log, t.off+1, t.off)
	res, err := t.c.Exec(ctx, t.box, command, 10*time.Second)
	if err != nil || res.Error != "" || res.ExitCode != 0 {
		return
	}
	size, err := strconv.ParseInt(strings.TrimSpace(res.Stderr), 10, 64)
	if err != nil || size < t.off {
		return
	}
	if t.off == 0 && size > 0 {
		fmt.Fprintf(os.Stderr, "--- %s output ---\n", createApplyFile)
	}
	fmt.Print(res.Stdout)
	t.off = size
}

func init() {
	createCmd.Flags().StringVarP(&createApplyFile, "apply-file", "a", "", "onctl-templates script to run on the new box, like onctl up -a (e.g. k3s/k3s-server.sh)")
	// The flag's original name, kept so existing commands still work.
	// Deprecated flags are hidden from --help and print a notice when used.
	createCmd.Flags().StringVarP(&createApplyFile, "template", "t", "", "")
	_ = createCmd.Flags().MarkDeprecated("template", "use --apply-file/-a instead")
	// An array, not a slice: a slice would split one value on its commas.
	createCmd.Flags().StringArrayVarP(&createVars, "vars", "e", nil, "variable for the --apply-file script, like onctl up -e (NAME=value; repeat for more)")
	createCmd.Flags().StringVarP(&createImage, "image", "i", defaultImage, "boot image to use (list them with boxctl images)")
	createCmd.Flags().StringVarP(&createSize, "size", "s", "", "box size: small, medium or large (list them with boxctl sizes; default small)")
	_ = createCmd.RegisterFlagCompletionFunc("size", completeSize)
	createCmd.Flags().DurationVar(&createIdleTTL, "idle-ttl", 0, "pause the box after this long unused, 10m to 720h (default: the server's, 1h; 0 never)")
	rootCmd.AddCommand(createCmd)
}
