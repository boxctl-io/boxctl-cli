package cmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/boxctl-io/boxctl-cli/internal/client"

	boxrun "github.com/cdalar/onctl/pkg/run"
)

// fakeBoxesServer is boxctl's API with the boxes in vms: it creates one
// (ready at once), records each request, and runs every exec with exit 0.
type fakeBoxesServer struct {
	mu       sync.Mutex
	vms      []client.VM
	requests []string
	labels   map[string]string // the last create's
}

func (f *fakeBoxesServer) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, r.Method+" "+r.URL.Path)
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/vms":
		_ = json.NewEncoder(w).Encode(f.vms)
	case r.Method == http.MethodPost && r.URL.Path == "/api/vms":
		var body struct {
			Name   string            `json:"name"`
			Labels map[string]string `json:"labels"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.labels = body.Labels
		vm := client.VM{Name: body.Name, State: "running", Ready: true}
		f.vms = append(f.vms, vm)
		_ = json.NewEncoder(w).Encode(vm)
	case strings.HasSuffix(r.URL.Path, "/exec"):
		_ = json.NewEncoder(w).Encode(client.ExecResult{})
	default:
		_ = json.NewEncoder(w).Encode(client.VM{})
	}
}

func (f *fakeBoxesServer) made(t *testing.T, vms ...client.VM) *claudeBoxes {
	f.vms = vms
	srv := httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(srv.Close)
	t.Setenv("HOME", t.TempDir())
	return &claudeBoxes{c: client.New(srv.URL, "tok")}
}

func (f *fakeBoxesServer) sent(req string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.requests {
		if r == req {
			return true
		}
	}
	return false
}

// boxctl's runs get their box from claudeBoxes, not pkg/run's
// ServiceBoxes, for what only boxctl's server takes: a box it creates
// carries the run's labels (ls, status and the reaper read them). It
// gets the idle TTL and boxctl's key; one that's there isn't created
// again, and its idle TTL is only set when --idle-ttl is given.
func TestClaudeBoxesOpen(t *testing.T) {
	saved := newBoxLabels
	t.Cleanup(func() { newBoxLabels = saved })
	newBoxLabels = map[string]string{"boxctl.run": "session"}

	f := &fakeBoxesServer{}
	b := f.made(t)
	box, created, err := b.Open(t.Context(), "claude-app", boxrun.BoxSpec{IdleTTL: time.Hour}, true)
	if err != nil {
		t.Fatal(err)
	}
	box.Close()
	if !created || f.labels["boxctl.run"] != "session" {
		t.Errorf("created %v with labels %v", created, f.labels)
	}
	for _, req := range []string{"POST /api/vms", "PUT /api/vms/claude-app/idle-ttl", "POST /api/vms/claude-app/exec"} {
		if !f.sent(req) {
			t.Errorf("no %s: %v", req, f.requests)
		}
	}

	f = &fakeBoxesServer{}
	b = f.made(t, client.VM{Name: "claude-app", State: "running", Ready: true})
	box, created, err = b.Open(t.Context(), "claude-app", boxrun.BoxSpec{IdleTTL: time.Hour}, true)
	if err != nil {
		t.Fatal(err)
	}
	box.Close()
	if created || f.sent("POST /api/vms") || f.sent("PUT /api/vms/claude-app/idle-ttl") {
		t.Errorf("an existing box: created %v, requests %v", created, f.requests)
	}
	if !f.sent("POST /api/vms/claude-app/exec") {
		t.Errorf("boxctl's key wasn't authorized: %v", f.requests)
	}

	if _, _, err := b.Open(t.Context(), "claude-other", boxrun.BoxSpec{}, false); err == nil {
		t.Error("a missing box without create was opened")
	}
}
