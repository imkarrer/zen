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

const pluginManifest = `{"name": "conventions"}` + "\n"

// pluginFiles is one plugin under .config/zen/plugins/<name>.
func pluginFiles(name, skill string) map[string]string {
	dir := ".config/zen/plugins/" + name + "/"
	return map[string]string{
		dir + "plugin.json":                  pluginManifest,
		dir + "skills/" + name + "/SKILL.md": skill,
		dir + "hooks/check.sh*":              "#!/bin/sh\necho checked\n",
	}
}

func withFile(files map[string]string, path, content string) map[string]string {
	files[path] = content
	return files
}

func TestRepoPluginsAreIgnoredUntilTheUserNamesACommit(t *testing.T) {
	f := newRepoStackFixture(t)
	f.commit(withFile(pluginFiles("conventions", "trusted\n"), ".config/zen/stack.yaml", "plugins:\n  - ./.config/zen/plugins/conventions\n"))

	plugins, err := f.cfg.RepoPlugins("app")
	if err != nil || plugins != nil {
		t.Fatalf("without repo_stack: %+v, %v; want none", plugins, err)
	}
	if got := plugins.Dirs(); got != nil {
		t.Errorf("Dirs() on no plugins = %v, want nil", got)
	}
}

func TestRepoPluginsComeFromTheNamedCommit(t *testing.T) {
	f := newRepoStackFixture(t)
	files := pluginFiles("conventions", "trusted\n")
	files[".config/zen/stack.yaml"] = "plugins:\n  - ./.config/zen/plugins/conventions\n"
	files["src/main.go"] = "package main\n"
	sha := f.commit(files)
	f.trust("main")

	// A pull request's branch rewrites the plugin and names another one. The
	// clone has that branch checked out, as a worktree of the PR would.
	f.git("checkout", "-q", "-b", "pr")
	evil := pluginFiles("evil", "from the pull request\n")
	evil[".config/zen/stack.yaml"] = "plugins:\n  - ./.config/zen/plugins/evil\n"
	evil[".config/zen/plugins/conventions/skills/conventions/SKILL.md"] = "from the pull request\n"
	f.commit(evil)

	plugins, err := f.cfg.RepoPlugins("app")
	if err != nil || plugins == nil {
		t.Fatalf("RepoPlugins: %+v, %v", plugins, err)
	}
	root := filepath.Join(Dir(), "repo-stacks", "app", sha)
	want := filepath.Join(root, ".config", "zen", "plugins", "conventions")
	if got := plugins.Dirs(); len(got) != 1 || got[0] != want {
		t.Fatalf("dirs = %q, want only the copy at main, %q", got, want)
	}
	if got := plugins.Names(); len(got) != 1 || got[0] != "conventions" {
		t.Errorf("names = %q, want conventions", got)
	}
	if want := ".config/zen/stack.yaml at main (" + sha[:7] + ")"; plugins.Source() != want {
		t.Errorf("source = %q, want %q", plugins.Source(), want)
	}
	skill, err := os.ReadFile(filepath.Join(want, "skills", "conventions", "SKILL.md"))
	if err != nil || string(skill) != "trusted\n" {
		t.Errorf("copied skill holds %q, %v; want main's content", skill, err)
	}
	if info, err := os.Stat(filepath.Join(want, "hooks", "check.sh")); err != nil || info.Mode().Perm()&0o111 == 0 {
		t.Errorf("copied hook is not executable: %v, %v", info, err)
	}
	if _, err := os.Stat(filepath.Join(root, "src")); !os.IsNotExist(err) {
		t.Errorf("the copy holds more than .config/zen: src exists (%v)", err)
	}
}

func TestRepoPluginsNeverChangeTheUsersStack(t *testing.T) {
	f := newRepoStackFixture(t)
	f.commit(withFile(pluginFiles("conventions", "x\n"), ".config/zen/stack.yaml", "plugins:\n  - ./.config/zen/plugins/conventions\n"))
	f.trust("main")
	dir := stackFixture(t)
	f.cfg.Stack = filepath.Join(dir, "top")

	for _, mode := range []StackMode{ReviewStack, WorkStack} {
		ref, err := f.cfg.ResolveStack(mode, "app", "")
		if err != nil || ref == nil || ref.Source != "stack" {
			t.Fatalf("mode %v: %+v, %v; want the user's top-level stack", mode, ref, err)
		}
	}
	plugins, err := f.cfg.RepoPlugins("app")
	if err != nil || len(plugins.Dirs()) != 1 {
		t.Fatalf("RepoPlugins: %+v, %v; want one plugin beside the user's stack", plugins, err)
	}
}

func TestRepoPluginsNoneNamed(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
	}{
		{"no stack file", map[string]string{"README.md": "hello\n"}},
		{"a file with only a comment", map[string]string{".config/zen/stack.yaml": "# nothing yet\n"}},
		{"an empty list", map[string]string{".config/zen/stack.yaml": "plugins: []\n"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newRepoStackFixture(t)
			f.commit(tt.files)
			f.trust("main")
			plugins, err := f.cfg.RepoPlugins("app")
			if err != nil || plugins != nil {
				t.Fatalf("got %+v, %v; want none and no error", plugins, err)
			}
		})
	}
}

func TestRepoPluginsErrors(t *testing.T) {
	tests := []struct {
		name    string
		file    string
		ref     string
		wantErr string
	}{
		{"a commit that does not exist names the key", "plugins:\n  - ./.config/zen/plugins/conventions\n", "origin/gone", `repos.app.repo_stack: "origin/gone" is not a commit`},
		{"a file that is not YAML names the file and commit", "plugins: [\n", "main", ".config/zen/stack.yaml at main"},
		{"a command is refused: the repository adds plugins only", "review_stack: ./.config/zen/launch\n", "main", "field review_stack not found"},
		{"a plugin the repository does not ship", "plugins:\n  - ./.config/zen/plugins/missing\n", "main", `plugin "./.config/zen/plugins/missing" is not a directory at that commit`},
		{"a plugin outside .config/zen", "plugins:\n  - ./src\n", "main", `plugin "./src" must be a directory under ./.config/zen/`},
		{"a plugin that climbs out of .config/zen", "plugins:\n  - ./.config/zen/../../etc\n", "main", "must be a directory under ./.config/zen/"},
		{"a plugin given as an absolute path", "plugins:\n  - /usr/share/plugins/x\n", "main", "must be a directory under ./.config/zen/"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newRepoStackFixture(t)
			f.commit(withFile(pluginFiles("conventions", "x\n"), ".config/zen/stack.yaml", tt.file))
			f.trust(tt.ref)

			plugins, err := f.cfg.RepoPlugins("app")
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("got %+v, %v; want an error containing %q", plugins, err, tt.wantErr)
			}
		})
	}
}

func TestRepoPluginsCopyIsMadeOncePerCommit(t *testing.T) {
	f := newRepoStackFixture(t)
	first := f.commit(withFile(pluginFiles("conventions", "v1\n"), ".config/zen/stack.yaml", "plugins:\n  - ./.config/zen/plugins/conventions\n"))
	f.trust("main")

	if _, err := f.cfg.RepoPlugins("app"); err != nil {
		t.Fatal(err)
	}
	// Something written into the copy survives a second read.
	marker := filepath.Join(Dir(), "repo-stacks", "app", first, "marker")
	if err := os.WriteFile(marker, []byte("kept"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := f.cfg.RepoPlugins("app"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("the copy was remade: %v", err)
	}

	// A new commit on the named branch gets its own copy.
	second := f.commit(map[string]string{".config/zen/plugins/conventions/skills/conventions/SKILL.md": "v2\n"})
	plugins, err := f.cfg.RepoPlugins("app")
	if err != nil || len(plugins.Dirs()) != 1 || !strings.Contains(plugins.Dirs()[0], second) {
		t.Fatalf("after a new commit: %+v, %v; want the plugin under %s", plugins, err, second)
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
