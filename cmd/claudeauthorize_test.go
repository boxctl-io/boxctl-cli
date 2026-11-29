package cmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/boxctl-io/boxctl-cli/internal/client"
)

// execServer answers exec with each of codes in turn (the last one after
// that), counting the calls.
func execServer(t *testing.T, codes ...int) (*client.Client, *atomic.Int32) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := int(calls.Add(1)) - 1
		_ = json.NewEncoder(w).Encode(client.ExecResult{ExitCode: codes[min(i, len(codes)-1)]})
	}))
	t.Cleanup(srv.Close)
	return client.New(srv.URL, "tok"), &calls
}

// A box the server calls ready can still be booting its sshd, and the
// server's exec goes over ssh: the first runs fail with ssh's 255 and
// nothing else -- which ended every first run on a new box. They're
// tried again until the key goes in; a failure of the command itself
// (any other code) is not, and the error says the code.
func TestAuthorizeKeyWaitsForTheBoxsSSH(t *testing.T) {
	savedFor, savedDelay := authorizeRetryFor, authorizeRetryDelay
	t.Cleanup(func() { authorizeRetryFor, authorizeRetryDelay = savedFor, savedDelay })
	authorizeRetryFor, authorizeRetryDelay = 5*time.Second, time.Millisecond
	key := filepath.Join(t.TempDir(), "id")
	if err := os.WriteFile(key+".pub", []byte("ssh-ed25519 AAAA test\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	c, calls := execServer(t, 255, 255, 0)
	if err := authorizeKey(t.Context(), c, "b", key); err != nil {
		t.Fatalf("not authorized once sshd answered: %v", err)
	}
	if calls.Load() != 3 {
		t.Errorf("%d execs, want 3", calls.Load())
	}

	c, calls = execServer(t, 1)
	err := authorizeKey(t.Context(), c, "b", key)
	if err == nil || !strings.Contains(err.Error(), "exit 1") || calls.Load() != 1 {
		t.Errorf("a failing command: err %v after %d execs", err, calls.Load())
	}

	authorizeRetryFor = 20 * time.Millisecond
	c, _ = execServer(t, 255)
	if err := authorizeKey(t.Context(), c, "b", key); err == nil || !strings.Contains(err.Error(), "exit 255") {
		t.Errorf("ssh never answering: %v", err)
	}
}
