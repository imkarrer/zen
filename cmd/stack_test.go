package cmd

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mgreau/zen/internal/agent"
	"github.com/mgreau/zen/internal/config"
	"github.com/mgreau/zen/internal/worktree"
	"github.com/spf13/cobra"
)

func TestStackModeFor(t *testing.T) {
	if got := stackModeFor(worktree.TypePRReview); got != config.ReviewStack {
		t.Errorf("pr-review worktree mode = %v, want review", got)
	}
	if got := stackModeFor(worktree.TypeFeature); got != config.WorkStack {
		t.Errorf("feature worktree mode = %v, want work", got)
	}
}

func TestResolveStackUsesFlagAndConfig(t *testing.T) {
	dir := t.TempDir()
	flagStack := filepath.Join(dir, "flag-stack")
	cfgStack := filepath.Join(dir, "cfg-stack")
	for _, p := range []string{flagStack, cfgStack} {
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	oldCfg, oldFlag := cfg, stackFlag
	t.Cleanup(func() { cfg, stackFlag = oldCfg, oldFlag })
	cfg = &config.Config{Stack: cfgStack}

	stackFlag = ""
	ref, err := resolveStack(config.WorkStack, "app")
	if err != nil || ref == nil || ref.Launcher != cfgStack {
		t.Fatalf("without flag: %+v, %v; want config stack", ref, err)
	}

	stackFlag = flagStack
	ref, err = resolveStack(config.WorkStack, "app")
	if err != nil || ref == nil || ref.Launcher != flagStack {
		t.Fatalf("with flag: %+v, %v; want flag stack", ref, err)
	}

	stackFlag = filepath.Join(dir, "missing")
	if _, err = resolveStack(config.WorkStack, "app"); err == nil || !strings.Contains(err.Error(), "--stack") {
		t.Fatalf("missing flag stack: error = %v, want one naming --stack", err)
	}
}

func TestStackFlagRegisteredOnLaunchCommands(t *testing.T) {
	for _, c := range []*cobra.Command{reviewCmd, reviewResumeCmd, workNewCmd, workResumeCmd} {
		if c.Flags().Lookup("stack") == nil {
			t.Errorf("%q has no --stack flag", c.CommandPath())
		}
	}
}

func TestRepoPluginsLinesSayWhatIsAddedAndWhetherItLoads(t *testing.T) {
	if got := repoPluginsLines(nil, agent.New(agent.Claude, "claude")); got != nil {
		t.Errorf("no plugins: got %q, want no lines", got)
	}

	// A clone whose main names one plugin.
	base := t.TempDir()
	t.Setenv("ZEN_HOME", filepath.Join(base, "zen-home"))
	clone := filepath.Join(base, "app")
	plugin := filepath.Join(clone, ".config", "zen", "plugins", "conventions")
	if err := os.MkdirAll(plugin, 0o755); err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string]string{
		filepath.Join(plugin, "plugin.json"):                 "{}\n",
		filepath.Join(clone, ".config", "zen", "stack.yaml"): "plugins:\n  - ./.config/zen/plugins/conventions\n",
	} {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "x"}} {
		if out, err := exec.Command("git", append([]string{"-C", clone}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	c := &config.Config{Repos: map[string]config.RepoConfig{"app": {BasePath: base, RepoStack: "main"}}}
	plugins, err := c.RepoPlugins("app")
	if err != nil || plugins == nil {
		t.Fatalf("RepoPlugins: %+v, %v", plugins, err)
	}

	claude := strings.Join(repoPluginsLines(plugins, agent.New(agent.Claude, "claude")), "\n")
	for _, want := range []string{"conventions", "added by the repository: .config/zen/stack.yaml at main ("} {
		if !strings.Contains(claude, want) {
			t.Errorf("claude lines lack %q:\n%s", want, claude)
		}
	}
	if strings.Contains(claude, "not loaded") {
		t.Errorf("claude lines say the plugins are not loaded:\n%s", claude)
	}
	codex := strings.Join(repoPluginsLines(plugins, agent.New(agent.Codex, "codex")), "\n")
	if !strings.Contains(codex, "not loaded: codex takes no plugin directory") {
		t.Errorf("codex lines do not say the plugins are left out:\n%s", codex)
	}
}
