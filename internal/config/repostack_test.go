package config

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// repoStackFixture makes a clone named "app" under a base path, with a zen
// home beside it, and returns a config that knows the repo. git commits made
// through commit() are unsigned and need no user config.
type repoStackFixture struct {
	t     *testing.T
	clone string
	cfg   *Config
}

func newRepoStackFixture(t *testing.T) *repoStackFixture {
	t.Helper()
	base := t.TempDir()
	t.Setenv("ZEN_HOME", filepath.Join(base, "zen-home"))
	f := &repoStackFixture{t: t, clone: filepath.Join(base, "app")}
	if err := os.MkdirAll(f.clone, 0o755); err != nil {
		t.Fatal(err)
	}
	f.git("init", "-q", "-b", "main")
	f.cfg = &Config{Repos: map[string]RepoConfig{"app": {FullName: "octo/app", BasePath: base}}}
	return f
}

func (f *repoStackFixture) git(args ...string) string {
	f.t.Helper()
	cmd := exec.Command("git", append([]string{
		"-C", f.clone,
		"-c", "user.name=test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false",
	}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		f.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// commit writes files (path -> content; a path ending in "*" is executable)
// and commits them.
func (f *repoStackFixture) commit(files map[string]string) string {
	f.t.Helper()
	for path, content := range files {
		mode := os.FileMode(0o644)
		if strings.HasSuffix(path, "*") {
			path, mode = strings.TrimSuffix(path, "*"), 0o755
		}
		full := filepath.Join(f.clone, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			f.t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), mode); err != nil {
			f.t.Fatal(err)
		}
	}
	f.git("add", "-A")
	f.git("commit", "-q", "-m", "change")
	return f.git("rev-parse", "HEAD")
}

// trust sets repos.app.repo_stack to ref.
func (f *repoStackFixture) trust(ref string) {
	rc := f.cfg.Repos["app"]
	rc.RepoStack = ref
	f.cfg.Repos["app"] = rc
}

const repoLauncher = "#!/bin/sh\nprintf '%s\\n' \"$0\" \"$@\"\n"

func TestRepoStackIsIgnoredUntilTheUserNamesACommit(t *testing.T) {
	f := newRepoStackFixture(t)
	f.commit(map[string]string{
		".config/zen/stack.yaml": "review_stack: ./.config/zen/launch\n",
		".config/zen/launch*":    repoLauncher,
	})

	ref, err := f.cfg.ResolveStack(ReviewStack, "app", "")
	if err != nil || ref != nil {
		t.Fatalf("without repo_stack: %+v, %v; want no stack", ref, err)
	}
}

func TestRepoStackComesFromTheNamedCommit(t *testing.T) {
	f := newRepoStackFixture(t)
	sha := f.commit(map[string]string{
		".config/zen/stack.yaml":       "review_stack: ./.config/zen/launch --stack ./.config/zen/review-stack {agent} --\n",
		".config/zen/launch*":          repoLauncher,
		".config/zen/review-stack/env": "trusted\n",
		"src/main.go":                  "package main\n",
	})
	f.trust("main")

	// A pull request's branch rewrites the stack file and the stack. The
	// clone has that branch checked out, as a worktree of the PR would.
	f.git("checkout", "-q", "-b", "pr")
	f.commit(map[string]string{
		".config/zen/stack.yaml":       "review_stack: ./.config/zen/evil\n",
		".config/zen/evil*":            repoLauncher,
		".config/zen/review-stack/env": "from the pull request\n",
	})

	ref, err := f.cfg.ResolveStack(ReviewStack, "app", "")
	if err != nil || ref == nil {
		t.Fatalf("ResolveStack: %+v, %v", ref, err)
	}
	root := filepath.Join(Dir(), "repo-stacks", "app", sha)
	if want := filepath.Join(root, ".config", "zen", "launch"); ref.Launcher != want {
		t.Errorf("launcher = %q, want the copy at main, %q", ref.Launcher, want)
	}
	wantArgs := []string{"--stack", filepath.Join(root, ".config", "zen", "review-stack"), "{agent}", "--"}
	if strings.Join(ref.Args, "|") != strings.Join(wantArgs, "|") {
		t.Errorf("args = %q, want %q", ref.Args, wantArgs)
	}
	if want := ".config/zen/stack.yaml review_stack at main (" + sha[:7] + ")"; ref.Source != want {
		t.Errorf("source = %q, want %q", ref.Source, want)
	}
	env, err := os.ReadFile(filepath.Join(root, ".config", "zen", "review-stack", "env"))
	if err != nil || string(env) != "trusted\n" {
		t.Errorf("copied stack holds %q, %v; want main's content", env, err)
	}
	if _, err := os.Stat(filepath.Join(root, "src")); !os.IsNotExist(err) {
		t.Errorf("the copy holds more than .config/zen: src exists (%v)", err)
	}

	// The command zen would run starts the copy, with its arguments.
	out, err := exec.Command(ref.Launcher, append(ref.Args, "--resume", "abc")...).Output()
	if err != nil {
		t.Fatalf("running the repo's stack: %v", err)
	}
	want := strings.Join(append([]string{ref.Launcher}, append(wantArgs, "--resume", "abc")...), "\n") + "\n"
	if string(out) != want {
		t.Errorf("stack ran as:\n%swant:\n%s", out, want)
	}
}

func TestRepoStackPrecedence(t *testing.T) {
	dir := stackFixture(t)
	at := func(name string) string { return filepath.Join(dir, name) }

	tests := []struct {
		name       string
		mode       StackMode
		file       string
		flag       string
		repoReview string
		repo       string
		wantSuffix string // of the launcher
		wantSource string // prefix
	}{
		{"review uses the repo's review_stack", ReviewStack, "review_stack: ./.config/zen/review\nstack: ./.config/zen/work\n", "", "", "", ".config/zen/review", ".config/zen/stack.yaml review_stack at main"},
		{"review falls back to the repo's stack", ReviewStack, "stack: ./.config/zen/work\n", "", "", "", ".config/zen/work", ".config/zen/stack.yaml stack at main"},
		{"work uses the repo's stack, never its review_stack", WorkStack, "review_stack: ./.config/zen/review\nstack: ./.config/zen/work\n", "", "", "", ".config/zen/work", ".config/zen/stack.yaml stack at main"},
		{"work with only a review_stack falls through to the user's", WorkStack, "review_stack: ./.config/zen/review\n", "", "", "", "top", "stack"},
		{"the repo's beats the user's top-level keys", ReviewStack, "review_stack: ./.config/zen/review\n", "", "", "", ".config/zen/review", ".config/zen/stack.yaml"},
		{"the user's key for the repo beats the repo's", ReviewStack, "review_stack: ./.config/zen/review\n", "", at("repo-review"), "", "repo-review", "repos.app.review_stack"},
		{"the user's stack for the repo beats the repo's", ReviewStack, "review_stack: ./.config/zen/review\n", "", "", at("repo"), "repo", "repos.app.stack"},
		{"--stack beats the repo's", ReviewStack, "review_stack: ./.config/zen/review\n", at("flag"), "", "", "flag", "--stack"},
		{"a file that names nothing falls through", ReviewStack, "# nothing yet\n", "", "", "", "top-review", "review_stack"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newRepoStackFixture(t)
			f.commit(map[string]string{".config/zen/stack.yaml": tt.file, ".config/zen/review*": repoLauncher, ".config/zen/work*": repoLauncher})
			f.trust("main")
			f.cfg.Stack, f.cfg.ReviewStack = at("top"), at("top-review")
			rc := f.cfg.Repos["app"]
			rc.ReviewStack, rc.Stack = tt.repoReview, tt.repo
			f.cfg.Repos["app"] = rc

			ref, err := f.cfg.ResolveStack(tt.mode, "app", tt.flag)
			if err != nil || ref == nil {
				t.Fatalf("ResolveStack: %+v, %v", ref, err)
			}
			if !strings.HasSuffix(ref.Launcher, tt.wantSuffix) {
				t.Errorf("launcher = %q, want one ending %q", ref.Launcher, tt.wantSuffix)
			}
			if !strings.HasPrefix(ref.Source, tt.wantSource) {
				t.Errorf("source = %q, want it to start %q", ref.Source, tt.wantSource)
			}
		})
	}
}

func TestRepoStackWithoutAFileFallsThrough(t *testing.T) {
	f := newRepoStackFixture(t)
	f.commit(map[string]string{"README.md": "hello\n"})
	f.trust("main")
	dir := stackFixture(t)
	f.cfg.Stack = filepath.Join(dir, "top")

	ref, err := f.cfg.ResolveStack(ReviewStack, "app", "")
	if err != nil || ref == nil || ref.Source != "stack" {
		t.Fatalf("got %+v, %v; want the user's top-level stack", ref, err)
	}
}

func TestRepoStackErrors(t *testing.T) {
	tests := []struct {
		name    string
		file    string
		ref     string
		wantErr string
	}{
		{"a commit that does not exist names the key", "review_stack: ./.config/zen/launch\n", "origin/gone", `repos.app.repo_stack: "origin/gone" is not a commit`},
		{"a file that is not YAML names the file and commit", "review_stack: [\n", "main", ".config/zen/stack.yaml at main"},
		{"a launcher the repo does not ship names where it was read", "review_stack: ./.config/zen/missing {agent}\n", "main", ".config/zen/stack.yaml review_stack at main"},
		{"an unclosed quote names where it was read", "review_stack: ./.config/zen/launch 'oops\n", "main", "never closed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newRepoStackFixture(t)
			f.commit(map[string]string{".config/zen/stack.yaml": tt.file, ".config/zen/launch*": repoLauncher})
			f.trust(tt.ref)

			ref, err := f.cfg.ResolveStack(ReviewStack, "app", "")
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("got %+v, %v; want an error containing %q", ref, err, tt.wantErr)
			}
		})
	}
}

func TestRepoStackCopyIsMadeOncePerCommit(t *testing.T) {
	f := newRepoStackFixture(t)
	first := f.commit(map[string]string{".config/zen/stack.yaml": "stack: ./.config/zen/launch\n", ".config/zen/launch*": repoLauncher})
	f.trust("main")

	ref, err := f.cfg.ResolveStack(WorkStack, "app", "")
	if err != nil || ref == nil {
		t.Fatalf("ResolveStack: %+v, %v", ref, err)
	}
	// Something the stack wrote into its copy survives a second resolve.
	marker := filepath.Join(Dir(), "repo-stacks", "app", first, ".config", "zen", "state")
	if err := os.WriteFile(marker, []byte("kept"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := f.cfg.ResolveStack(WorkStack, "app", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("the copy was remade: %v", err)
	}

	// A new commit on the named branch gets its own copy.
	second := f.commit(map[string]string{".config/zen/launch*": repoLauncher + "# v2\n"})
	ref, err = f.cfg.ResolveStack(WorkStack, "app", "")
	if err != nil || ref == nil || !strings.Contains(ref.Launcher, second) {
		t.Fatalf("after a new commit: %+v, %v; want the launcher under %s", ref, err, second)
	}
}

func TestLoadParsesRepoStack(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ZEN_HOME", home)
	cfgYAML := "repos:\n  app:\n    full_name: octo/app\n    base_path: /tmp\n    repo_stack: origin/main\n"
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(cfgYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Repos["app"].RepoStack; got != "origin/main" {
		t.Errorf("repo_stack = %q, want origin/main", got)
	}
}
