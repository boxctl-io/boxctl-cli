package cmd

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cdalar/onctl/pkg/backlog"
	"github.com/cdalar/onctl/pkg/forge"
)

// issueForge is GitHub's issues in memory, for the backlog's store.
type issueForge struct {
	mu     sync.Mutex
	issues map[string][]*forge.Issue
	closed map[string]bool
	calls  []string
}

func (f *issueForge) find(repo string, n int) *forge.Issue {
	for _, is := range f.issues[repo] {
		if is.Number == n {
			return is
		}
	}
	return nil
}

func (f *issueForge) Issues(_ context.Context, repo, label string) ([]forge.Issue, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []forge.Issue
	for _, is := range f.issues[repo] {
		if !f.closed[fmt.Sprintf("%s#%d", repo, is.Number)] && slices.Contains(is.Labels, label) {
			c := *is
			c.Labels, c.Comments = slices.Clone(is.Labels), slices.Clone(is.Comments)
			out = append(out, c)
		}
	}
	return out, nil
}

func (f *issueForge) NewIssue(_ context.Context, repo, title, body string, labels []string) (*forge.Issue, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "new "+repo+" "+title)
	is := &forge.Issue{Number: len(f.issues[repo]) + 1, Title: title, Body: body, Labels: slices.Clone(labels)}
	f.issues[repo] = append(f.issues[repo], is)
	return is, nil
}

func (f *issueForge) Relabel(_ context.Context, repo string, n int, add, remove []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	is := f.find(repo, n)
	is.Labels = slices.DeleteFunc(append(is.Labels, add...), func(l string) bool { return slices.Contains(remove, l) })
	return nil
}

func (f *issueForge) Comment(_ context.Context, repo string, n int, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	line, _, _ := strings.Cut(body, "\n")
	f.calls = append(f.calls, fmt.Sprintf("comment %s#%d %s", repo, n, line))
	is := f.find(repo, n)
	is.Comments = append(is.Comments, forge.Comment{Author: "me", Body: body})
	return nil
}

func (f *issueForge) Close(_ context.Context, repo string, n int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed[fmt.Sprintf("%s#%d", repo, n)] = true
	return nil
}

func (f *issueForge) Me(context.Context) (string, error) { return "me", nil }

func (f *issueForge) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// stubIssues makes GitHub's issues f, for a store found afresh.
func stubIssues(t *testing.T) *issueForge {
	t.Helper()
	f := &issueForge{issues: map[string][]*forge.Issue{}, closed: map[string]bool{}}
	old := newTasks
	newTasks = func(context.Context) (forge.Tasks, error) { return f, nil }
	localMu.Lock()
	local = nil
	localMu.Unlock()
	t.Cleanup(func() {
		newTasks = old
		localMu.Lock()
		local = nil
		localMu.Unlock()
	})
	return f
}

// Once backlog repos names a repository the backlog is its issues: an
// item added opens one, a pass's run is a comment there, and an item for
// a repository not named is refused, since its issue would never be read.
// Until then it's the file, and GitHub isn't asked anything.
func TestBacklogOnIssues(t *testing.T) {
	stubBacklog(t, func([]string) (string, error) { return "", nil })
	gh := stubIssues(t)

	if _, err := addBacklogItem("o/r", "in the file", "", "", 0); err != nil {
		t.Fatal(err)
	}
	if calls := gh.seen(); len(calls) != 0 {
		t.Fatalf("GitHub asked with no repos named: %v", calls)
	}

	if err := backlogReposCmd.RunE(backlogReposCmd, []string{"add", "o/r"}); err != nil {
		t.Fatal(err)
	}
	it, err := addBacklogItem("o/r", "fix the bug", "", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if calls := gh.seen(); len(calls) < 1 || calls[0] != "new o/r fix the bug" {
		t.Fatalf("adding: %v", calls)
	}
	if _, err := addBacklogItem("o/elsewhere", "g", "", "", 0); err == nil || !strings.Contains(err.Error(), "backlog repos add o/elsewhere") {
		t.Errorf("an unnamed repository: %v", err)
	}

	c, _, _ := backlogServer(t)
	r, err := newBacklogRunner(c)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitLaunches(r)
	q, err := loadBacklog()
	if err != nil {
		t.Fatal(err)
	}
	got := q.Item(it.ID)
	if got == nil || got.State != backlog.Active || got.Current() == nil || !got.Current().Launched {
		t.Fatalf("after a pass: %+v", got)
	}
	if !slices.ContainsFunc(gh.seen(), func(c string) bool { return strings.HasPrefix(c, "comment o/r#1 onctl: a code run started on q") }) {
		t.Errorf("the run isn't on the issue: %v", gh.seen())
	}

	// The file's item is moved by import, and isn't run from the file again.
	if err := backlogImportCmd.RunE(backlogImportCmd, nil); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(gh.seen(), "new o/r in the file") {
		t.Errorf("import: %v", gh.seen())
	}
	file, _ := backlog.Load(mustBacklogPath())
	if fi := file.Item(1); fi == nil || fi.State != backlog.Cancelled || fi.Note != "moved to o/r#2" {
		t.Errorf("the file's item after import: %+v", fi)
	}
}
