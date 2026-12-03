package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/charmbracelet/x/ansi"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cdalar/onctl/pkg/backlog"
	client "github.com/cdalar/onctl/pkg/boxesapi"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

func tuiFixture() []client.VM {
	now := time.Now()
	return []client.VM{
		{ID: "1", Name: "old-paused", State: "paused", Image: "debian-slim", CreatedAt: now.Add(-48 * time.Hour)},
		{ID: "2", Name: "web", State: "running", Image: "debian-slim", Size: "small", CreatedAt: now.Add(-2 * time.Hour), Labels: map[string]string{"team": "web"},
			Ingress: []client.Ingress{{URL: "https://web-abc.boxctl.app", Port: 3000, Status: "active"}}},
		{ID: "3", Name: "goal-box", State: "running", Image: "claude-agent", CreatedAt: now.Add(-1 * time.Hour),
			Labels:    map[string]string{"boxctl.run": "code", "boxctl.agent": "claude", "boxctl.repo": "cdalar/boxctl"},
			RunStatus: json.RawMessage(`{"status":"running"}`)},
		{ID: "4", Name: "booting", State: "provisioning", CreatedAt: now},
	}
}

func keys(rows []tableRow) string {
	var out []string
	for _, r := range rows {
		out = append(out, r.key)
	}
	return strings.Join(out, " ")
}

func TestTUIRowsSortAndFilter(t *testing.T) {
	m := boxesTUI(nil)
	m.vms = tuiFixture()
	sortBoxes(m.vms)
	if got, want := keys(m.rows()), "booting goal-box web old-paused"; got != want {
		t.Fatalf("rows = %q, want %q", got, want)
	}
	m.stateFilter = showLiveBoxes
	if got, want := keys(m.rows()), "booting goal-box web"; got != want {
		t.Errorf("running = %q, want %q", got, want)
	}
	m.stateFilter = showPausedBoxes
	if got, want := keys(m.rows()), "old-paused"; got != want {
		t.Errorf("paused = %q, want %q", got, want)
	}
	m.stateFilter = showAllBoxes
	for filter, want := range map[string]string{
		"WEB":           "web",            // name, case-insensitively
		"cdalar/boxctl": "goal-box",       // the project column
		"claude code":   "goal-box",       // the run column
		"debian":        "web old-paused", // image
		"nothing":       "",
	} {
		m.filter.SetValue(filter)
		if got := keys(m.rows()); got != want {
			t.Errorf("filter %q = %q, want %q", filter, got, want)
		}
	}
	m.filter.SetValue("")
	// shift-n sorts by name, again the other way; shift-a by age keeps
	// newest first.
	m.top().sortCol, m.top().sortDesc = 0, false
	if got, want := keys(m.rows()), "booting goal-box old-paused web"; got != want {
		t.Errorf("by name = %q, want %q", got, want)
	}
	m.top().sortDesc = true
	if got, want := keys(m.rows()), "web old-paused goal-box booting"; got != want {
		t.Errorf("by name desc = %q, want %q", got, want)
	}
	m.top().sortCol, m.top().sortDesc = 4, false
	if got, want := keys(m.rows()), "booting goal-box web old-paused"; got != want {
		t.Errorf("by age = %q, want %q", got, want)
	}
	// The urls view has one row per exposed port.
	m.pages = []page{{kind: pageTable, view: urlsView, sortCol: -1}}
	if got, want := keys(m.rows()), "web:3000"; got != want {
		t.Errorf("urls = %q, want %q", got, want)
	}
}

// fakeBoxServer answers GET /api/vms with vms, and records anything else.
func fakeBoxServer(t *testing.T, vms []client.VM) (*client.Client, *[]string) {
	t.Helper()
	var calls []string
	var restored map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "nope", http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/api/vms" {
			_ = json.NewEncoder(w).Encode(vms)
			return
		}
		calls = append(calls, r.Method+" "+r.URL.Path)
		switch {
		case strings.HasSuffix(r.URL.Path, "/restore"):
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			_, _ = w.Write([]byte(`{"import_id":"imp-1"}`))
			restored = body
		case r.URL.Path == "/api/imports/imp-1":
			_, _ = w.Write([]byte(`{"status":"done","vm":{"name":"` + restored["name"] + `","state":"paused","size":"small"}}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(srv.Close)
	return client.New(srv.URL, "tok"), &calls
}

// runCmd runs cmd and returns the messages it produces, a batch
// flattened.
func runCmd(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	batch, ok := msg.(tea.BatchMsg)
	if !ok {
		return []tea.Msg{msg}
	}
	var out []tea.Msg
	for _, c := range batch {
		out = append(out, runCmd(c)...)
	}
	return out
}

// press sends one key to the model.
func press(t *testing.T, m tuiModel, key string) (tuiModel, tea.Cmd) {
	t.Helper()
	var msg tea.KeyMsg
	switch key {
	case "enter":
		msg = tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		msg = tea.KeyMsg{Type: tea.KeyEsc}
	case "ctrl+d":
		msg = tea.KeyMsg{Type: tea.KeyCtrlD}
	case "ctrl+t":
		msg = tea.KeyMsg{Type: tea.KeyCtrlT}
	case "tab":
		msg = tea.KeyMsg{Type: tea.KeyTab}
	case "down":
		msg = tea.KeyMsg{Type: tea.KeyDown}
	case "up":
		msg = tea.KeyMsg{Type: tea.KeyUp}
	case "left":
		msg = tea.KeyMsg{Type: tea.KeyLeft}
	case "right":
		msg = tea.KeyMsg{Type: tea.KeyRight}
	case "home":
		msg = tea.KeyMsg{Type: tea.KeyHome}
	default:
		msg = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)}
	}
	next, cmd := m.Update(msg)
	return next.(tuiModel), cmd
}

// typeIn sends s one key at a time.
func typeIn(t *testing.T, m tuiModel, s string) tuiModel {
	t.Helper()
	for _, r := range s {
		m, _ = press(t, m, string(r))
	}
	return m
}

// hasAction finds a tuiActionMsg among a command's messages.
func hasAction(cmd tea.Cmd) *tuiActionMsg {
	for _, msg := range runCmd(cmd) {
		if am, ok := msg.(tuiActionMsg); ok {
			return &am
		}
	}
	return nil
}

func TestTUIListAndKeys(t *testing.T) {
	tuiFlashFor = time.Millisecond
	c, calls := fakeBoxServer(t, tuiFixture())
	m := boxesTUI(c)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m = next.(tuiModel)

	// The real listing, through the client.
	next, _ = m.Update(m.list("boxes")())
	m = next.(tuiModel)
	if m.loading["boxes"] {
		t.Fatal("still loading after the listing arrived")
	}
	view := m.View()
	for _, want := range []string{"web", "goal-box", "booting", "old-paused", "claude code: running", "cdalar/boxctl",
		"Boxes(all)[4]", "<boxes>", "3 running, 1 paused", "<s>", "shell", "|_.__/"} {
		if !strings.Contains(view, want) {
			t.Errorf("view lacks %q:\n%s", want, view)
		}
	}

	// 1 shows the running ones; the cursor stays on the first box.
	m, _ = press(t, m, "1")
	if strings.Contains(m.View(), "old-paused") || !strings.Contains(m.View(), "Boxes(running)[3]") {
		t.Errorf("1 didn't narrow to running boxes:\n%s", m.View())
	}
	m, _ = press(t, m, "0")
	if m.currentRow().key != "booting" {
		t.Errorf("cursor on %s, want booting", m.currentRow().key)
	}
	m, _ = press(t, m, "j")
	m, _ = press(t, m, "j")
	if m.currentRow().key != "web" {
		t.Errorf("cursor on %s after j j, want web", m.currentRow().key)
	}
	// Two keys that arrived in one message are two keypresses.
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("kk")})
	m = next.(tuiModel)
	if m.currentRow().key != "booting" {
		t.Errorf("cursor on %s after kk, want booting", m.currentRow().key)
	}
	m, _ = press(t, m, "G")
	if m.currentRow().key != "old-paused" {
		t.Errorf("cursor on %s after G, want old-paused", m.currentRow().key)
	}

	// Pausing a paused box is refused here, not sent.
	m, cmd := press(t, m, "p")
	if hasAction(cmd) != nil || !m.flashErr || !strings.Contains(m.flash, "not running") {
		t.Errorf("p on a paused box: flash=%q", m.flash)
	}
	// So is ssh.
	m, cmd = press(t, m, "s")
	if cmd == nil || !strings.Contains(m.flash, "resume it first") {
		t.Errorf("s on a paused box: cmd=%v flash=%q", cmd, m.flash)
	}
	// Resuming is sent, and the box is pending meanwhile.
	m, cmd = press(t, m, "r")
	if hasAction(cmd) == nil || m.pending["old-paused"] != "resume" {
		t.Fatalf("r on a paused box: pending=%v", m.pending)
	}
	if !strings.Contains(m.View(), "resuming") {
		t.Error("pending box's row doesn't say resuming")
	}
	if len(*calls) != 1 || (*calls)[0] != "POST /api/vms/old-paused/resume" {
		t.Errorf("server saw %v", *calls)
	}
	*calls = nil
	// Keys on a pending box are refused until it's done.
	m, _ = press(t, m, "ctrl+d")
	if m.dialog != nil || !strings.Contains(m.flash, "being resumed") {
		t.Errorf("ctrl+d on a pending box: dialog=%v flash=%q", m.dialog, m.flash)
	}
	next, _ = m.Update(tuiActionMsg{name: "old-paused", verb: "resume"})
	m = next.(tuiModel)
	if _, ok := m.pending["old-paused"]; ok || m.flash != "resumed old-paused" {
		t.Errorf("after the action: pending=%v flash=%q", m.pending, m.flash)
	}

	// Delete asks first; n cancels.
	m, _ = press(t, m, "g")
	m, _ = press(t, m, "j") // goal-box, an unfinished goal run
	m, _ = press(t, m, "ctrl+d")
	if m.dialog == nil || !strings.Contains(m.View(), "Delete goal-box?") || !strings.Contains(m.View(), "is not done") {
		t.Errorf("ctrl+d: view:\n%s", m.View())
	}
	m, cmd = press(t, m, "n")
	if m.dialog != nil || hasAction(cmd) != nil {
		t.Errorf("n: dialog=%v", m.dialog)
	}
	// y sends it.
	m, _ = press(t, m, "ctrl+d")
	m, cmd = press(t, m, "y")
	if m.pending["goal-box"] != "destroy" {
		t.Fatalf("y: pending=%v", m.pending)
	}
	if am := hasAction(cmd); am == nil || am.err != nil {
		t.Fatalf("destroy's result: %#v", am)
	}
	if len(*calls) != 1 || (*calls)[0] != "DELETE /api/vms/goal-box" {
		t.Errorf("server saw %v", *calls)
	}
	*calls = nil

	// The filter narrows the rows as it's typed; esc clears it.
	m, _ = press(t, m, "/")
	m = typeIn(t, m, "web")
	if got := keys(m.rows()); got != "web" {
		t.Errorf("filtered rows = %q", got)
	}
	m, _ = press(t, m, "enter")
	if m.filtering || !strings.Contains(m.View(), "</web>") {
		t.Errorf("enter keeps the filter: view:\n%s", m.View())
	}
	m, cmd = press(t, m, "esc")
	if cmd != nil || keys(m.rows()) != "booting goal-box web old-paused" {
		t.Errorf("esc with a filter: rows=%q", keys(m.rows()))
	}

	// Describe and json drill in; esc comes back.
	m, _ = press(t, m, "g")
	m, _ = press(t, m, "j")
	m, _ = press(t, m, "j") // web
	m, _ = press(t, m, "enter")
	if len(m.pages) != 3 || m.top().kind != pageText || !strings.Contains(m.View(), "https://web-abc.boxctl.app") || !strings.Contains(m.View(), "<web>") {
		t.Errorf("enter didn't describe web:\n%s", m.View())
	}
	m, _ = press(t, m, "y")
	if len(m.pages) != 4 || !strings.Contains(m.View(), `"name": "web"`) || !strings.Contains(m.View(), "<web.json>") {
		t.Errorf("y didn't show web's json:\n%s", m.View())
	}
	// The page's box takes the box keys too.
	m, cmd = press(t, m, "p")
	if hasAction(cmd) == nil || m.pending["web"] != "pause" {
		t.Errorf("p on web's json page: pending=%v", m.pending)
	}
	next, _ = m.Update(tuiActionMsg{name: "web", verb: "pause"})
	m = next.(tuiModel)
	*calls = nil
	m, _ = press(t, m, "esc")
	m, _ = press(t, m, "esc")
	if len(m.pages) != 2 || m.top().view != boxesView {
		t.Errorf("esc esc didn't come back: %d pages", len(m.pages))
	}

	// Expose asks for a port.
	m, _ = press(t, m, "e")
	if m.dialog == nil || m.dialog.input == nil {
		t.Fatal("e opened no prompt")
	}
	m = typeIn(t, m, "8080")
	m, cmd = press(t, m, "enter")
	if am := hasAction(cmd); am == nil || am.verb != "expose" {
		t.Fatalf("expose: %#v", am)
	}
	if len(*calls) != 1 || (*calls)[0] != "POST /api/vms/web/ingress" {
		t.Errorf("server saw %v", *calls)
	}
	*calls = nil
	next, _ = m.Update(tuiActionMsg{name: "web", verb: "expose"})
	m = next.(tuiModel)

	// :urls switches view; ctrl+d there unexposes.
	m, _ = press(t, m, ":")
	m = typeIn(t, m, "urls")
	m, _ = press(t, m, "enter")
	if m.top().view != urlsView || !strings.Contains(m.View(), "Public URLs[1]") {
		t.Errorf(":urls: view:\n%s", m.View())
	}
	m, _ = press(t, m, "ctrl+d")
	m, cmd = press(t, m, "y")
	if am := hasAction(cmd); am == nil || am.verb != "unexpose" {
		t.Fatalf("unexpose: %#v", am)
	}
	if len(*calls) != 1 || (*calls)[0] != "DELETE /api/vms/web/ingress/3000" {
		t.Errorf("server saw %v", *calls)
	}

	// q on a view goes home; q on home quits.
	m, _ = press(t, m, "q")
	if m.top().kind != pageHome {
		t.Errorf("q on :urls went to %v, want home", m.top().kind)
	}
	_, cmd = press(t, m, "q")
	if cmd == nil {
		t.Fatal("q on home returned no command")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Error("q on home didn't quit")
	}

	// An unknown command is refused; :q quits.
	m, _ = press(t, m, ":")
	m = typeIn(t, m, "pods")
	m, _ = press(t, m, "enter")
	if !m.flashErr || !strings.Contains(m.flash, "unknown command") {
		t.Errorf(":pods: flash=%q", m.flash)
	}
	m, _ = press(t, m, ":")
	m = typeIn(t, m, "q")
	_, cmd = press(t, m, "enter")
	if cmd == nil {
		t.Fatal(":q returned no command")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Error(":q didn't quit")
	}
}

func TestTUIRestore(t *testing.T) {
	tuiFlashFor = time.Millisecond
	c, calls := fakeBoxServer(t, tuiFixture())
	m := boxesTUI(c)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m = next.(tuiModel)
	next, _ = m.Update(m.list("boxes")())
	m = next.(tuiModel)
	next, _ = m.Update(tuiListMsg{resource: "backups", backups: []client.Backup{
		{ID: "bk-1", VMName: "old-paused", SizeBytes: 1 << 20, CreatedAt: time.Now().Add(-time.Hour), UploadStatus: "uploaded"}}})
	m = next.(tuiModel)
	m, _ = press(t, m, ":")
	m = typeIn(t, m, "backups")
	m, _ = press(t, m, "enter")
	if m.top().view != backupsView || !strings.Contains(m.View(), "<r>") {
		t.Fatalf(":backups: view:\n%s", m.View())
	}
	// r asks for a name, the backed-up box's by default; that one still
	// exists, so it's refused.
	m, _ = press(t, m, "r")
	if m.dialog == nil || m.dialog.input == nil || m.dialog.input.Value() != "old-paused" {
		t.Fatalf("r: dialog=%#v", m.dialog)
	}
	m, cmd := press(t, m, "enter")
	if hasAction(cmd) != nil || !strings.Contains(m.flash, "already exists") {
		t.Errorf("restore over an existing box: flash=%q", m.flash)
	}
	// A new name and a size go through, and the box is pending meanwhile.
	m, _ = press(t, m, "r")
	m.dialog.input.SetValue("")
	m = typeIn(t, m, "old-again large")
	m, cmd = press(t, m, "enter")
	if m.pending["old-again"] != "restore" {
		t.Fatalf("pending=%v", m.pending)
	}
	am := hasAction(cmd)
	if am == nil || am.err != nil || !strings.Contains(am.result, "restored old-again (paused, small)") {
		t.Fatalf("restore's result: %#v", am)
	}
	if len(*calls) < 2 || (*calls)[0] != "POST /api/backups/bk-1/restore" || (*calls)[1] != "GET /api/imports/imp-1" {
		t.Errorf("server saw %v", *calls)
	}
}

func TestTUISSHError(t *testing.T) {
	m := boxesTUI(nil)
	next, _ := m.Update(tuiSSHDoneMsg{name: "web", err: errors.New("exit status 1"),
		stderr: "Error: opening a terminal on web: vm not running (HTTP 409)\n  run boxctl resume web\n"})
	m = next.(tuiModel)
	if !m.flashErr || m.flash != "ssh web: opening a terminal on web: vm not running (HTTP 409)" {
		t.Errorf("flash = %q", m.flash)
	}
}

func TestTUIDescribe(t *testing.T) {
	vms := tuiFixture()
	lines := strings.Join(describeBox(vms[2]), "\n")
	for _, want := range []string{"Name:           goal-box", "State:          running", "Kind:           claude code: running", "boxctl.repo=cdalar/boxctl"} {
		if !strings.Contains(lines, want) {
			t.Errorf("describe lacks %q:\n%s", want, lines)
		}
	}
}

func TestTUICreateForm(t *testing.T) {
	tuiFlashFor = time.Millisecond
	c, calls := fakeBoxServer(t, nil)
	m := boxesTUI(c)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	m = next.(tuiModel)
	m, _ = press(t, m, "c")
	if m.create == nil {
		t.Fatal("c opened no form")
	}
	// Enter before the catalog is in is refused.
	m, _ = press(t, m, "enter")
	if m.create == nil || !strings.Contains(m.flash, "still listing") {
		t.Errorf("early enter: flash=%q", m.flash)
	}
	next, _ = m.Update(tuiCatalogMsg{
		images: []client.Image{{Name: "claude-agent"}, {Name: defaultImage, Description: "Debian, slim"}},
		sizes:  []client.Size{{Name: "small", VCPU: 2, MemMiB: 2048, Default: true}, {Name: "large", VCPU: 8, MemMiB: 16384}},
	})
	m = next.(tuiModel)
	f := m.create
	if f.imageName() != defaultImage || f.sizeName() != "small" {
		t.Errorf("defaults: image=%s size=%s", f.imageName(), f.sizeName())
	}
	// Type a name, then tab to size and cycle it; left from the first
	// entry wraps around.
	m = typeIn(t, m, "my-box")
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = next.(tuiModel)
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = next.(tuiModel)
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyLeft})
	m = next.(tuiModel)
	if f.field != createFieldSize || f.sizeName() != "large" {
		t.Errorf("after tab tab left: field=%d size=%s", f.field, f.sizeName())
	}
	view := m.View()
	for _, want := range []string{"my-box", "‹ large ›", "8 vCPU, 16GiB", defaultImage, "Create a box", "<create>"} {
		if !strings.Contains(view, want) {
			t.Errorf("form lacks %q:\n%s", want, view)
		}
	}
	m, cmd := press(t, m, "enter")
	if m.create != nil || !m.creating || cmd == nil {
		t.Fatalf("enter: creating=%v cmd=%v", m.creating, cmd)
	}
	// Run the create for real against the fake server (it answers {}).
	var got *tuiCreatedMsg
	for _, msg := range runCmd(cmd) {
		if r, ok := msg.(tuiCreatedMsg); ok {
			got = &r
		}
	}
	if got == nil || got.err != nil {
		t.Fatalf("create result: %#v", got)
	}
	if len(*calls) != 1 || (*calls)[0] != "POST /api/vms" {
		t.Errorf("server saw %v", *calls)
	}
	m, _ = press(t, m, "c")
	if m.create != nil || !strings.Contains(m.flash, "already being created") {
		t.Errorf("c while creating: flash=%q", m.flash)
	}

	// From the sizes view, c preselects the row's size.
	next, _ = m.Update(tuiCreatedMsg{vm: &client.VM{Name: "my-box", State: "running"}})
	m = next.(tuiModel)
	m.sizes = []client.Size{{Name: "small", Default: true}, {Name: "large"}}
	m.loaded["sizes"] = true
	m.pages = []page{{kind: pageTable, view: sizesView, sortCol: -1}}
	m, _ = press(t, m, "G")
	m, _ = press(t, m, "c")
	next, _ = m.Update(tuiCatalogMsg{images: []client.Image{{Name: defaultImage}}, sizes: m.sizes})
	m = next.(tuiModel)
	if m.create == nil || m.create.sizeName() != "large" {
		t.Errorf("c from sizes: form=%v", m.create)
	}
}

func TestTUIRepos(t *testing.T) {
	tuiFlashFor = time.Millisecond
	withTUIRepo(t, "")
	cache := filepath.Join(t.TempDir(), "repos.json")
	repoCachePath = func() (string, error) { return cache, nil }
	now := time.Now()
	fetched := 0
	listGitHubRepos = func(context.Context) ([]ghRepo, error) {
		fetched++
		return []ghRepo{
			{FullName: "cdalar/boxctl", Description: "the CLI", Language: "Go", PushedAt: now.Add(-time.Hour)},
			{FullName: "acme/web", Private: true, Fork: true, Language: "TypeScript", PushedAt: now.Add(-48 * time.Hour)},
			{FullName: "acme/old", Archived: true, PushedAt: now.Add(-24 * 30 * time.Hour)},
		}, nil
	}

	c, _ := fakeBoxServer(t, nil)
	m := boardTUI(c)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m = next.(tuiModel)
	// :repos with no cache asks GitHub.
	m, _ = press(t, m, ":")
	for _, r := range "repos" {
		m, _ = press(t, m, string(r))
	}
	m, cmd := press(t, m, "enter")
	if m.top().view != reposView || cmd == nil || !m.loading["repos"] {
		t.Fatalf("view=%v loading=%v cmd=%v", m.top().view, m.loading, cmd != nil)
	}
	var listed *tuiListMsg
	for _, msg := range runCmd(cmd) {
		if lm, ok := msg.(tuiListMsg); ok && lm.resource == "repos" {
			listed = &lm
		}
	}
	if listed == nil || listed.err != nil || fetched != 1 {
		t.Fatalf("listing: %#v fetched=%d", listed, fetched)
	}
	next, _ = m.Update(*listed)
	m = next.(tuiModel)
	if got, want := keys(m.rows()), "cdalar/boxctl acme/web acme/old"; got != want {
		t.Fatalf("rows = %q, want %q", got, want)
	}
	view := m.View()
	for _, want := range []string{"GitHub Repos[3]", "<repos>", "private fork", "archived public", "TypeScript", "the CLI", "<a>", "claude on a new box", "<r>", "task run", "<b>", "backlog task"} {
		if !strings.Contains(view, want) {
			t.Errorf("view lacks %q:\n%s", want, view)
		}
	}
	// shift-p by PUSHED keeps newest first; the other way round reverses it.
	m, _ = press(t, m, "P")
	if got, want := keys(m.rows()), "cdalar/boxctl acme/web acme/old"; got != want {
		t.Errorf("by pushed = %q, want %q", got, want)
	}
	m, _ = press(t, m, "P")
	if got, want := keys(m.rows()), "acme/old acme/web cdalar/boxctl"; got != want {
		t.Errorf("by pushed desc = %q, want %q", got, want)
	}
	m, _ = press(t, m, "P")
	m.filter.SetValue("acme")
	if got, want := keys(m.rows()), "acme/web acme/old"; got != want {
		t.Errorf("filtered = %q, want %q", got, want)
	}
	m.filter.SetValue("")
	m, _ = press(t, m, "home") // g asks for a goal in this view

	// d describes the row; the page names the command enter runs.
	m, _ = press(t, m, "d")
	if m.top().kind != pageText || !strings.Contains(m.View(), "boxctl claude --repo cdalar/boxctl") {
		t.Errorf("describe page:\n%s", m.View())
	}
	m, _ = press(t, m, "esc")
	// enter makes the row the active repo, as in onctl: marked in the
	// list, on the header, and saved for the next tui.
	m, _ = press(t, m, "enter")
	if m.activeRepo != "cdalar/boxctl" || m.dialog != nil {
		t.Fatalf("enter: active=%q dialog=%v", m.activeRepo, m.dialog != nil)
	}
	for _, want := range []string{"Repo:      cdalar/boxctl", "● cdalar/boxctl", "is the active repo"} {
		if !strings.Contains(m.View(), want) {
			t.Errorf("after enter, view lacks %q:\n%s", want, m.View())
		}
	}
	if got := loadTUIRepo(); got != "cdalar/boxctl" {
		t.Errorf("saved active repo = %q", got)
	}
	m.flash = ""
	// a hands the terminal to boxctl claude --repo, the same key as
	// onctl's :repos, so the two tools don't teach two layouts.
	m, cmd = press(t, m, "a")
	if cmd == nil || m.flash != "" || m.dialog != nil {
		t.Errorf("a: cmd=%v flash=%q dialog=%v", cmd != nil, m.flash, m.dialog != nil)
	}
	// r asks for a goal; an empty one is refused, a typed one runs.
	m, _ = press(t, m, "r")
	if m.dialog == nil || m.dialog.title != "Harness for the task on cdalar/boxctl" {
		t.Fatalf("r didn't ask for a harness: %+v", m.dialog)
	}
	m, _ = press(t, m, "enter")
	if m.dialog == nil || m.dialog.area == nil || !strings.Contains(m.View(), "Task for Claude on cdalar/boxctl") {
		t.Fatalf("r didn't ask for a goal:\n%s", m.View())
	}
	m, cmd = press(t, m, "enter")
	if m.dialog != nil || cmd == nil || !strings.Contains(m.flash, "a task description is needed") {
		t.Errorf("empty goal: dialog=%v flash=%q", m.dialog != nil, m.flash)
	}
	m.flash, m.flashErr = "", false
	m, _ = press(t, m, "r")
	m, _ = press(t, m, "enter")
	m.dialog.area.SetValue("bump Go")
	m, cmd = press(t, m, "enter")
	if m.dialog != nil || cmd == nil || m.flashErr {
		t.Errorf("goal: dialog=%v cmd=%v flash=%q", m.dialog != nil, cmd != nil, m.flash)
	}
	if got := strings.Join(claudeRepoArgs("cdalar/boxctl", "bump Go", ""), " "); got != "claude --repo cdalar/boxctl --task bump Go --task-typed=false" {
		t.Errorf("args = %q", got)
	}
	if got := strings.Join(claudeRepoArgs("cdalar/boxctl", "bump Go", "visual"), " "); got != "claude --repo cdalar/boxctl --task bump Go --task-typed=false --harness visual" {
		t.Errorf("args = %q", got)
	}
	// A goal longer than the dialog wraps onto the next line: all of
	// it stays on screen, and no line runs past the terminal.
	m.flash, m.flashErr = "", false
	m, _ = press(t, m, "r")
	m, _ = press(t, m, "enter")
	long := "when writing a goal on the tui it should go to the next line, and nothing that I write should disappear " +
		"on the right of the dialog however long the goal gets, ENDMARK"
	m = typeIn(t, m, long)
	if got := m.dialog.area.Value(); got != long {
		t.Errorf("typed goal = %q", got)
	}
	view = m.View()
	for _, want := range []string{"when writing a goal", "ENDMARK"} {
		if !strings.Contains(view, want) {
			t.Errorf("long goal: view lacks %q:\n%s", want, view)
		}
	}
	for _, l := range strings.Split(view, "\n") {
		if w := lipgloss.Width(l); w > m.width {
			t.Errorf("line %d wide > %d: %q", w, m.width, l)
		}
	}
	m, _ = press(t, m, "esc")

	// The list was cached: a fresh model shows it at once and doesn't
	// ask GitHub again...
	m2 := boardTUI(c)
	next, _ = m2.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m2 = next.(tuiModel)
	cmd = m2.openView(reposView)
	if !m2.loaded["repos"] || m2.loading["repos"] || len(m2.repos) != 3 || len(runCmd(cmd)) > 0 && fetched != 1 {
		t.Fatalf("from the cache: loaded=%v loading=%v repos=%d fetched=%d", m2.loaded, m2.loading, len(m2.repos), fetched)
	}
	// ...R does...
	m2, cmd = press(t, m2, "R")
	runCmd(cmd)
	if fetched != 2 {
		t.Errorf("R fetched %d times, want 2", fetched-1)
	}
	// ...and so does opening it once the cache is an hour old, with the
	// cache shown meanwhile.
	stale, _ := json.Marshal(repoCache{FetchedAt: now.Add(-2 * time.Hour), Repos: []ghRepo{{FullName: "cdalar/stale"}}})
	_ = os.WriteFile(cache, stale, 0o600)
	m3 := boardTUI(c)
	cmd = m3.openView(reposView)
	if keys(m3.rows()) != "cdalar/stale" || !m3.loading["repos"] {
		t.Errorf("stale cache: rows=%q loading=%v", keys(m3.rows()), m3.loading)
	}
	runCmd(cmd)
	if fetched != 3 {
		t.Errorf("stale cache fetched %d times, want 3", fetched)
	}
	if c := readRepoCache(); c == nil || len(c.Repos) != 3 || time.Since(c.FetchedAt) > time.Minute {
		t.Errorf("cache after the fetch: %#v", c)
	}
}

func TestTUIClaudeDone(t *testing.T) {
	m := boxesTUI(nil)
	next, _ := m.Update(tuiClaudeDoneMsg{repo: "cdalar/boxctl", err: errors.New("exit status 1"),
		stderr: "Cloning cdalar/boxctl on boxctl-rapid-stone-ab12...\nError: cloning cdalar/boxctl on boxctl-rapid-stone-ab12: exit status 128\n  fatal: repository not found\n"})
	m = next.(tuiModel)
	if !m.flashErr || m.flash != "claude on cdalar/boxctl: cloning cdalar/boxctl on boxctl-rapid-stone-ab12: exit status 128" {
		t.Errorf("flash = %q", m.flash)
	}
	next, _ = m.Update(tuiClaudeDoneMsg{repo: "cdalar/boxctl", err: errors.New("signal: killed"), stderr: "ssh: connection closed\n"})
	m = next.(tuiModel)
	if m.flash != "claude on cdalar/boxctl: ssh: connection closed" {
		t.Errorf("flash = %q", m.flash)
	}
	next, _ = m.Update(tuiClaudeDoneMsg{repo: "cdalar/boxctl"})
	m = next.(tuiModel)
	if m.flashErr || m.flash != "claude on cdalar/boxctl ended" {
		t.Errorf("flash = %q", m.flash)
	}
	// A goal run names the box it started.
	next, _ = m.Update(tuiClaudeDoneMsg{repo: "cdalar/boxctl", goal: true,
		stdout: "Box:    goal-boxctl-bump-go-ab12\nBranch: boxctl/bump-go-ab12\nLogs:   boxctl claude logs goal-boxctl-bump-go-ab12 [-f]\n"})
	m = next.(tuiModel)
	if m.flashErr || m.flash != "task on cdalar/boxctl started on goal-boxctl-bump-go-ab12 (l in :boxes for its log)" {
		t.Errorf("flash = %q", m.flash)
	}
	next, _ = m.Update(tuiClaudeDoneMsg{repo: "cdalar/boxctl", goal: true})
	m = next.(tuiModel)
	if m.flash != "task on cdalar/boxctl started" {
		t.Errorf("flash = %q", m.flash)
	}
}

func TestParseRepoPage(t *testing.T) {
	repos, err := parseRepoPage([]byte(`[{"full_name":"cdalar/boxctl","description":null,"private":false,"fork":false,"archived":false,
		"language":"Go","default_branch":"main","pushed_at":"2026-10-23T14:17:26Z","html_url":"https://github.com/cdalar/boxctl","permissions":{"push":true}},
		{"full_name":"acme/empty","pushed_at":null,"permissions":{"push":false}}]`))
	if err != nil || len(repos) != 2 {
		t.Fatalf("parse: %v, %d repos", err, len(repos))
	}
	if r := repos[0]; r.FullName != "cdalar/boxctl" || r.Language != "Go" || !r.Permissions.Push || r.PushedAt.Year() != 2026 {
		t.Errorf("repo = %#v", r)
	}
	if r := repos[1]; !r.PushedAt.IsZero() || r.Permissions.Push {
		t.Errorf("empty repo = %#v", r)
	}
	if _, err := parseRepoPage([]byte(`{"message":"Bad credentials"}`)); err == nil {
		t.Error("an error page parsed")
	}
}

// Bare `boxctl` off a terminal (as under go test) prints the help and
// doesn't demand a login.
func TestBareRootHelpOffTerminal(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv(tokenEnv, "")
	var out bytes.Buffer
	rootCmd.SetOut(&out)
	rootCmd.SetArgs([]string{})
	t.Cleanup(func() { rootCmd.SetOut(nil); rootCmd.SetArgs(nil) })
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("bare boxctl: %v", err)
	}
	if !strings.Contains(out.String(), "Available Commands") {
		t.Errorf("want the help, got:\n%s", out.String())
	}
}

// TestTUICommandComplete: tab in the : prompt takes the suggested command,
// down steps to the next one that matches.
func TestTUICommandComplete(t *testing.T) {
	m := boxesTUI(nil)
	m = typeIn(t, m, ":ba")
	m, _ = press(t, m, "tab")
	if got := m.command.Value(); got != "backups" {
		t.Fatalf("tui :ba<tab> = %q, want backups", got)
	}
	m, _ = press(t, m, "esc")

	b := boardTUI(nil)
	b = typeIn(t, b, ":ba")
	b, _ = press(t, b, "tab")
	if got := b.command.Value(); got != "backlog" {
		t.Fatalf("board :ba<tab> = %q, want backlog", got)
	}
	b, _ = press(t, b, "esc")
	b = typeIn(t, b, ":re")
	b, _ = press(t, b, "tab")
	if got := b.command.Value(); got != "repos" {
		t.Fatalf("board :re<tab> = %q, want repos", got)
	}
	b, _ = press(t, b, "enter")
	if b.top().view != reposView {
		t.Fatalf("view = %v, want repos", b.top().view.name)
	}
}

func TestClaudeSessionArgs(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		labels map[string]string
		want   string // the args joined, or the error's substring after "!"
	}{
		{map[string]string{"boxctl.run": "code", "boxctl.agent": "claude", "boxctl.repo": "cdalar/boxctl"}, "claude --box b -- --continue"},
		{map[string]string{"boxctl.run": "repo", "boxctl.agent": "claude"}, "claude --box b"},
		{map[string]string{"boxctl.run": "box", "boxctl.agent": "claude", "boxctl.project": dir}, "claude --box b --project " + dir},
		{map[string]string{"boxctl.run": "session", "boxctl.project": dir + "/gone"}, "!isn't on this machine"},
		{map[string]string{"boxctl.run": "box", "boxctl.agent": "codex"}, "!runs codex"},
		{map[string]string{"team": "web"}, "!no Claude session"},
		{nil, "!no Claude session"},
	} {
		args, err := claudeSessionArgs(&client.VM{Name: "b", Labels: tc.labels})
		if want, ok := strings.CutPrefix(tc.want, "!"); ok {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%v: args %q, err %v; want an error with %q", tc.labels, args, err, want)
			}
			continue
		}
		if err != nil || strings.Join(args, " ") != tc.want {
			t.Errorf("%v: args %q, err %v; want %q", tc.labels, args, err, tc.want)
		}
	}
}

func TestTUIClaudeSessionKey(t *testing.T) {
	m := boxesTUI(nil)
	m.vms = tuiFixture()
	sortBoxes(m.vms)
	m.selectRow("web") // not a boxctl claude box
	m, _ = press(t, m, "a")
	if !m.flashErr || !strings.Contains(m.flash, "no Claude session") {
		t.Errorf("a on web: flash=%q", m.flash)
	}
	next, _ := m.Update(tuiClaudeDoneMsg{box: "goal-box", err: errors.New("exit status 1"), stderr: "Error: goal-box is gone\n"})
	m = next.(tuiModel)
	if !m.flashErr || m.flash != "claude on goal-box: goal-box is gone" {
		t.Errorf("flash = %q", m.flash)
	}
}

func TestTUIScreenKeys(t *testing.T) {
	// No screen key may shadow a key one of its app's views already has.
	for _, app := range []*tuiApp{boxesApp, boardApp} {
		for _, v := range app.views {
			for _, h := range v.hotkeys {
				if app.screenFor(h.key) != nil {
					t.Errorf("%s: screen key %q shadows %s's %q", app.name, h.key, v.name, h.label)
				}
			}
		}
		for _, s := range app.screens {
			if app.findView(s.view.name) == nil {
				t.Errorf("%s: screen key %q opens %s, not one of its views", app.name, s.key, s.view.name)
			}
		}
	}
	for _, tc := range []struct {
		m     tuiModel
		steps []string
		want  []*tableView
	}{
		{boxesTUI(nil), []string{"u", "b", "u"}, []*tableView{urlsView, boxesView, urlsView}},
		{boardTUI(nil), []string{"u", "h", "t", "u"}, []*tableView{runsView, reposView, backlogView, runsView}},
	} {
		m := tc.m
		for i, key := range tc.steps {
			m, _ = press(t, m, key)
			if m.top().view != tc.want[i] || len(m.pages) != 2 {
				t.Fatalf("%s %s: view = %s (%d pages), want %s", m.app.name, key, m.top().view.name, len(m.pages), tc.want[i].name)
			}
		}
	}
	// The board's keys don't switch in boxctl tui (t, h are free there).
	m := boxesTUI(nil)
	m, _ = press(t, m, "t")
	if m.top().view != boxesView {
		t.Errorf("t in boxctl tui opened %s", m.top().view.name)
	}
	// From a pushed page too: the switch replaces the stack.
	b := boardTUI(nil)
	b.openRuns(1)
	b, _ = press(t, b, "t")
	if b.top().view != backlogView || len(b.pages) != 2 {
		t.Fatalf("t from a scoped :runs: view = %s (%d pages)", b.top().view.name, len(b.pages))
	}
}

// TestTUISwitchSides: bare boxctl's split, ctrl-t, a view of the other
// side at the : prompt, and the backlog starting only with the board.
func TestTUISwitchSides(t *testing.T) {
	m := newTUI(nil, nil)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m = next.(tuiModel)
	m.backlog = &backlog.Backlog{}
	if !m.atTop || m.backlogOn {
		t.Fatalf("bare start: atTop=%v backlogOn=%v", m.atTop, m.backlogOn)
	}
	view := m.View()
	for _, want := range []string{"Boxes", "Board", ":boxes :urls", ":backlog :runs :repos", "the backlog runs once you open the board"} {
		if !strings.Contains(view, want) {
			t.Errorf("the split lacks %q:\n%s", want, view)
		}
	}

	// enter opens Boxes' home; esc comes back up; right, enter the board's.
	m, _ = press(t, m, "enter")
	if m.atTop || m.app != boxesApp || m.top().kind != pageHome {
		t.Fatalf("enter: atTop=%v app=%s", m.atTop, m.app.name)
	}
	m, _ = press(t, m, "u")
	m, _ = press(t, m, "esc") // :urls -> boxes' home
	m, _ = press(t, m, "esc") // -> the split
	if !m.atTop {
		t.Fatal("esc on Boxes' home didn't go to the split")
	}
	m, _ = press(t, m, "right")
	m, _ = press(t, m, "enter")
	if m.app != boardApp || !m.backlogOn {
		t.Fatalf("board: app=%s backlogOn=%v", m.app.name, m.backlogOn)
	}

	// ctrl-t switches sides, each kept where it was left.
	m, _ = press(t, m, "u") // :runs
	m, _ = press(t, m, "ctrl+t")
	if m.app != boxesApp || m.top().kind != pageHome {
		t.Fatalf("ctrl-t: app=%s top=%v", m.app.name, m.top().kind)
	}
	m, _ = press(t, m, "b")
	m, _ = press(t, m, "ctrl+t")
	if m.app != boardApp || m.top().view != runsView {
		t.Fatalf("ctrl-t back: app=%s view=%v", m.app.name, m.top().view)
	}
	m, _ = press(t, m, "ctrl+t")
	if m.top().view != boxesView || !m.backlogOn {
		t.Fatalf("ctrl-t again: view=%v backlogOn=%v (the backlog keeps running)", m.top().view, m.backlogOn)
	}
	if !strings.Contains(m.View(), "Backlog:") {
		t.Error("the boxes' header doesn't say the backlog is running")
	}

	// A view of the other side at the : prompt switches to it.
	next, _ = m.runCommand("backlog")
	m = next.(tuiModel)
	if m.app != boardApp || m.top().view != backlogView {
		t.Fatalf(":backlog from the boxes: app=%s view=%v", m.app.name, m.top().view)
	}
	next, _ = m.runCommand("urls")
	m = next.(tuiModel)
	if m.app != boxesApp || m.top().view != urlsView {
		t.Fatalf(":urls from the board: app=%s view=%v", m.app.name, m.top().view)
	}

	// boxctl tui never starts the backlog until the board is shown.
	if b := newTUI(nil, boxesApp); b.backlogOn || b.atTop {
		t.Errorf("boxctl tui: backlogOn=%v atTop=%v", b.backlogOn, b.atTop)
	}
	if b := newTUI(nil, boardApp); !b.backlogOn {
		t.Error("boxctl board doesn't run the backlog")
	}
}

func TestTUIPRs(t *testing.T) {
	tuiFlashFor = time.Millisecond
	asked := ""
	listGitHubPRs = func(_ context.Context, repo string) ([]ghPR, error) {
		asked = repo
		return []ghPR{
			{Number: 7, Title: "Fix the thing", HeadRefName: "fix-thing", ReviewDecision: "APPROVED"},
			{Number: 9, Title: "WIP", HeadRefName: "wip", IsDraft: true},
		}, nil
	}
	c, _ := fakeBoxServer(t, nil)
	m := boardTUI(c)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m = next.(tuiModel)
	m, _ = press(t, m, ":")
	for _, r := range "prs acme/web" {
		m, _ = press(t, m, string(r))
	}
	m, cmd := press(t, m, "enter")
	if m.top().view != prsView || m.prsRepo != "acme/web" || !m.loading["prs"] {
		t.Fatalf("view=%v repo=%q loading=%v", m.top().view, m.prsRepo, m.loading)
	}
	for _, msg := range runCmd(cmd) {
		if lm, ok := msg.(tuiListMsg); ok && lm.resource == "prs" {
			next, _ = m.Update(lm)
			m = next.(tuiModel)
		}
	}
	if asked != "acme/web" || keys(m.rows()) != "7 9" {
		t.Fatalf("asked=%q rows=%q", asked, keys(m.rows()))
	}
	view := m.View()
	for _, want := range []string{"Open PRs[2]", "Fix the thing", "approved", "draft", "ask Claude"} {
		if !strings.Contains(view, want) {
			t.Errorf("view lacks %q:\n%s", want, view)
		}
	}
	if got, want := strings.Join(claudePRArgs("acme/web", 7, "status?", ""), " "), "claude --repo acme/web --pr 7 --task status? --task-typed=false"; got != want {
		t.Errorf("args = %q, want %q", got, want)
	}
	if got, want := strings.Join(claudePRArgs("acme/web", 7, "status?", "pr-visual"), " "), "claude --repo acme/web --pr 7 --task status? --task-typed=false --harness pr-visual"; got != want {
		t.Errorf("args = %q, want %q", got, want)
	}
	// g asks for the harness, then the goal.
	m, _ = press(t, m, "g")
	if m.dialog == nil || m.dialog.title != "Harness for the task on acme/web#7" {
		t.Fatalf("g: %+v", m.dialog)
	}
	m, _ = press(t, m, "enter")
	if m.dialog == nil || m.dialog.title != "Ask Claude about acme/web#7" {
		t.Fatalf("goal prompt: %+v", m.dialog)
	}
	m, _ = press(t, m, "esc")
	m, _ = press(t, m, "enter")
	if !strings.Contains(strings.Join(m.top().lines, "\n"), "acme/web#7") {
		t.Errorf("describe page: %v", m.top().lines)
	}
}

func TestTUIMarkAndDeleteBoxes(t *testing.T) {
	tuiFlashFor = time.Millisecond
	c, calls := fakeBoxServer(t, tuiFixture())
	m := boxesTUI(c)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m = next.(tuiModel)
	next, _ = m.Update(m.list("boxes")())
	m = next.(tuiModel)

	first := m.currentRow().key
	m, _ = press(t, m, " ")
	m, _ = press(t, m, " ")
	if len(m.marked) != 2 || !m.marked[first] {
		t.Fatalf("marked = %v", m.marked)
	}
	// esc clears the marks; space again marks two.
	m, _ = press(t, m, "esc")
	if len(m.marked) != 0 {
		t.Fatalf("esc left marks: %v", m.marked)
	}
	m, _ = press(t, m, " ")
	m, _ = press(t, m, " ")
	names := []string{}
	for k := range m.marked {
		names = append(names, k)
	}
	m, _ = press(t, m, "ctrl+d")
	if m.dialog == nil || !strings.Contains(m.View(), "Delete 2 boxes?") {
		t.Fatalf("ctrl+d with marks:\n%s", m.View())
	}
	m, cmd := press(t, m, "y")
	runCmd(cmd)
	for _, n := range names {
		if m.pending[n] != "destroy" {
			t.Errorf("%s not being destroyed: %v", n, m.pending)
		}
	}
	if len(m.marked) != 0 || len(*calls) != 2 {
		t.Errorf("marked=%v calls=%v", m.marked, *calls)
	}
}

func TestMarkdownLines(t *testing.T) {
	got := markdownLines(strings.Split("# Title\n<!-- hidden -->\n- one `x` **b**\n- [x] done\n```\ncode **no**\n```\n> q\nsee [a](http://u)", "\n"), 20)
	want := []string{"Title", "", "• one x b", "☑ done", "    code **no**", "▎ q", "see a (http://u)"}
	if len(got) != len(want) {
		t.Fatalf("got %q", got)
	}
	for i := range want {
		if ansi.Strip(got[i]) != want[i] {
			t.Errorf("line %d: %q, want %q", i, ansi.Strip(got[i]), want[i])
		}
	}
}

// The tests' tuis keep their active repo in a directory of their own,
// not in ~/.boxctl/tui-repo: a developer's saved repo would otherwise
// filter :backlog in every test, and enter on :repos would overwrite it.
func init() {
	dir, err := os.MkdirTemp("", "boxctl-tui-repo-")
	if err != nil {
		panic(err)
	}
	tuiRepoPath = func() (string, error) { return filepath.Join(dir, "tui-repo"), nil }
}

// withTUIRepo gives the test an active repo file of its own, saved as
// repo ("" for none), so what one test selects doesn't leak into others.
func withTUIRepo(t *testing.T, repo string) {
	t.Helper()
	orig := tuiRepoPath
	path := filepath.Join(t.TempDir(), "tui-repo")
	tuiRepoPath = func() (string, error) { return path, nil }
	t.Cleanup(func() { tuiRepoPath = orig })
	if repo != "" {
		if err := saveTUIRepo(repo); err != nil {
			t.Fatal(err)
		}
	}
}
