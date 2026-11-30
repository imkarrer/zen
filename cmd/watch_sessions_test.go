package cmd

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mgreau/zen/internal/agentdeck"
	"github.com/mgreau/zen/internal/agentdeck/agentdecktest"
	"github.com/mgreau/zen/internal/config"
	"github.com/mgreau/zen/internal/reconciler"
)

// fakeAgentDeck points agentdeck at a script that appends each argv, one
// argument per line and a blank line after, to a log, and answers reply.
func fakeAgentDeck(t *testing.T, reply string) (logPath string) {
	t.Helper()
	dir := t.TempDir()
	logPath = filepath.Join(dir, "calls")
	script := "#!/bin/sh\n{ for a in \"$@\"; do printf '%s\\n' \"$a\"; done; echo; } >> '" + logPath + "'\necho '" + reply + "'\n"
	bin := filepath.Join(dir, "agent-deck")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	orig := agentdeck.Bin
	agentdeck.Bin = bin
	t.Cleanup(func() { agentdeck.Bin = orig })
	return logPath
}

func withCfg(t *testing.T, c *config.Config) {
	t.Helper()
	orig := cfg
	cfg = c
	t.Cleanup(func() { cfg = orig })
}

func TestRegisterReviewSession(t *testing.T) {
	// ensureReviewPrompt writes under HOME; keep it off the real one.
	t.Setenv("HOME", t.TempDir())
	withCfg(t, &config.Config{Agent: "claude", ClaudeBin: "claude", Terminal: "agent-deck", Watch: config.WatchConfig{ReviewSessions: true}})
	log := fakeAgentDeck(t, `{"success": true, "id": "s-1"}`)

	worktree := filepath.Join(t.TempDir(), "repo-pr-5")
	registerReviewSession("repo", worktree)

	calls, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("agent-deck was not called: %v", err)
	}
	got := strings.Split(strings.TrimSpace(string(calls)), "\n")
	if len(got) < 1 || got[0] != "add" {
		t.Fatalf("first argument = %q, want add (register without starting)", got)
	}
	if !strings.Contains(string(calls), "\n-cmd\nclaude '/review-pr'\n") {
		t.Errorf("command is not zen's review launch:\n%s", calls)
	}
}

// A review stack set for the repo reaches the registered session, so a review
// the daemon prepared starts through the same launcher `zen review` would use.
func TestRegisterReviewSessionUsesReviewStack(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ZEN_HOME", filepath.Join(home, ".zen"))
	global := writeLauncher(t, "global")
	repoReview := writeLauncher(t, "repo-review")
	withCfg(t, &config.Config{
		Agent: "claude", ClaudeBin: "claude", Terminal: "agent-deck",
		Stack: global,
		Repos: map[string]config.RepoConfig{"repo": {ReviewStack: repoReview}},
		Watch: config.WatchConfig{ReviewSessions: true},
	})

	for repo, launcher := range map[string]string{"repo": repoReview, "other": global} {
		log := fakeAgentDeck(t, `{"success": true, "id": "s-1"}`)
		worktree := filepath.Join(t.TempDir(), repo+"-pr-5")
		if !registerReviewSession(repo, worktree) {
			t.Fatalf("%s: session was not registered", repo)
		}
		calls, err := os.ReadFile(log)
		if err != nil {
			t.Fatalf("%s: agent-deck was not called: %v", repo, err)
		}
		command := "AGENT_STACKS_DIR='" + filepath.Join(home, ".zen", "stacks", repo+"-pr-5") + "' ZEN_AGENT='claude' '" + launcher + "' '/review-pr'"
		if want := "\n-c\nclaude\n-wrapper\n" + command + "\n"; !strings.Contains(string(calls), want) {
			t.Errorf("%s: agent-deck arguments lack %q:\n%s", repo, want, calls)
		}
	}
}

func TestRegisterReviewSessionSkipsUnresolvedStack(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	withCfg(t, &config.Config{
		Agent: "claude", ClaudeBin: "claude", Terminal: "agent-deck",
		ReviewStack: "/nonexistent/stack",
		Watch:       config.WatchConfig{ReviewSessions: true},
	})
	log := fakeAgentDeck(t, `{"success": true, "id": "s-1"}`)

	if registerReviewSession("repo", "/src/repo-pr-5") {
		t.Error("a session was reported registered although its stack does not resolve")
	}
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Error("agent-deck was called for a stack that does not resolve")
	}
}

// writeLauncher creates an executable stack launcher and returns its path.
func writeLauncher(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReviewSessionHooksOffByDefault(t *testing.T) {
	withCfg(t, &config.Config{Agent: "claude", ClaudeBin: "claude", Terminal: "agent-deck"})
	log := fakeAgentDeck(t, `{"success": true}`)

	registerReviewSession("repo", "/src/repo-pr-5")
	forgetReviewSession("/src/repo-pr-5")

	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Fatal("agent-deck was called with watch.review_sessions off")
	}
}

func TestForgetReviewSession(t *testing.T) {
	withCfg(t, &config.Config{Terminal: "agent-deck", Watch: config.WatchConfig{ReviewSessions: true}})
	calls := agentdecktest.Install(t, "/src/repo-pr-5")

	forgetReviewSession("/src/repo-pr-5")

	if got := calls(); !reflect.DeepEqual(got, agentdecktest.Removed) {
		t.Errorf("agent-deck calls = %q, want %q", got, agentdecktest.Removed)
	}
}

func TestSyncReviewSessionRegistersOnce(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	withCfg(t, &config.Config{Agent: "claude", ClaudeBin: "claude", Terminal: "agent-deck", Watch: config.WatchConfig{ReviewSessions: true}})
	log := fakeAgentDeck(t, `{"success": true, "id": "s-1"}`)
	st := reconciler.DecodePollMemory(nil)

	syncReviewSession(&st, "repo:5", "repo", "/src/repo-pr-5")
	syncReviewSession(&st, "repo:5", "repo", "/src/repo-pr-5")

	if !st.Sessions["repo:5"] {
		t.Fatal("registered session not recorded in poll state")
	}
	calls, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(calls), "add\n"); n != 1 {
		t.Errorf("agent-deck add called %d times, want 1:\n%s", n, calls)
	}
}

func TestSyncReviewSessionRecordsExistingSession(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	withCfg(t, &config.Config{Agent: "claude", ClaudeBin: "claude", Terminal: "agent-deck", Watch: config.WatchConfig{ReviewSessions: true}})
	fakeAgentDeck(t, `{"success": false, "code": "ALREADY_EXISTS", "existing_id": "s-1"}`)
	st := reconciler.DecodePollMemory(nil)

	syncReviewSession(&st, "repo:5", "repo", "/src/repo-pr-5")

	if !st.Sessions["repo:5"] {
		t.Fatal("a worktree that already has a session should be recorded")
	}
}

func TestSyncReviewSessionRetriesAfterFailure(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	withCfg(t, &config.Config{Agent: "claude", ClaudeBin: "claude", Terminal: "agent-deck", Watch: config.WatchConfig{ReviewSessions: true}})
	fakeAgentDeck(t, `{"success": false, "code": "INVALID", "error": "boom"}`)
	st := reconciler.DecodePollMemory(nil)

	syncReviewSession(&st, "repo:5", "repo", "/src/repo-pr-5")

	if st.Sessions["repo:5"] {
		t.Fatal("a failed registration must not be recorded, so the next poll retries")
	}
}

func TestSyncReviewSessionOffDoesNotRecord(t *testing.T) {
	withCfg(t, &config.Config{Terminal: "agent-deck"})
	st := reconciler.DecodePollMemory(nil)

	syncReviewSession(&st, "repo:5", "repo", "/src/repo-pr-5")

	if st.Sessions["repo:5"] {
		t.Fatal("recorded a session with watch.review_sessions off")
	}
}
