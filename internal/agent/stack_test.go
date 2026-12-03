package agent

import (
	"strings"
	"testing"
)

func TestStackCommands(t *testing.T) {
	plain := &Stack{Launcher: "/nix/store/x/bin/zen-review", Dir: "/zen/stacks/app-pr-1"}
	spaced := &Stack{Launcher: "/My Stacks/bin/launch", Dir: "/zen home/stacks/app-pr-1"}
	const claudePrefix = "AGENT_STACKS_DIR='/zen/stacks/app-pr-1' ZEN_AGENT='claude' '/nix/store/x/bin/zen-review'"
	const codexPrefix = "AGENT_STACKS_DIR='/zen/stacks/app-pr-1' ZEN_AGENT='codex' '/nix/store/x/bin/zen-review'"

	tests := []struct {
		name string
		kind Kind
		st   *Stack
		got  func(Agent) string
		want string
	}{
		{"claude start", Claude, plain,
			func(a Agent) string { return a.StartCommand("review it", "opus") },
			claudePrefix + " --model 'opus' 'review it'"},
		{"claude start no model no prompt", Claude, plain,
			func(a Agent) string { return a.StartCommand("", "") },
			claudePrefix},
		{"claude resume", Claude, plain,
			func(a Agent) string { return a.ResumeCommand("abc-123", "opus") },
			claudePrefix + " --model 'opus' --resume 'abc-123'"},
		{"codex start", Codex, plain,
			func(a Agent) string { return a.StartCommand("review it", "gpt-5-codex") },
			codexPrefix + " -m 'gpt-5-codex' 'review it'"},
		{"codex resume", Codex, plain,
			func(a Agent) string { return a.ResumeCommand("abc-123", "gpt-5-codex") },
			codexPrefix + " resume 'abc-123' -m 'gpt-5-codex'"},
		{"prompt with single quotes", Claude, plain,
			func(a Agent) string { return a.StartCommand("it's a 'test'", "") },
			claudePrefix + ` 'it'\''s a '\''test'\'''`},
		{"stack path with spaces", Claude, spaced,
			func(a Agent) string { return a.StartCommand("p", "") },
			"AGENT_STACKS_DIR='/zen home/stacks/app-pr-1' ZEN_AGENT='claude' '/My Stacks/bin/launch' 'p'"},
		{"stack path with a single quote", Codex, &Stack{Launcher: "/o'brien/stack", Dir: "/d"},
			func(a Agent) string { return a.ResumeCommand("s", "") },
			`AGENT_STACKS_DIR='/d' ZEN_AGENT='codex' '/o'\''brien/stack' resume 's'`},
		{"stack arguments precede the agent's", Claude,
			&Stack{Launcher: "/bin/flox", Args: []string{"activate", "-d", "/My Stacks/global", "--", "claude"}, Dir: "/d"},
			func(a Agent) string { return a.ResumeCommand("s", "m") },
			"AGENT_STACKS_DIR='/d' ZEN_AGENT='claude' '/bin/flox' 'activate' '-d' '/My Stacks/global' '--' 'claude' --model 'm' --resume 's'"},
		{"agent placeholder under claude", Claude,
			&Stack{Launcher: "/bin/run", Args: []string{"launch", "{agent}", "--"}, Dir: "/d"},
			func(a Agent) string { return a.StartCommand("p", "") },
			"AGENT_STACKS_DIR='/d' ZEN_AGENT='claude' '/bin/run' 'launch' 'claude' '--' 'p'"},
		{"agent placeholder under codex", Codex,
			&Stack{Launcher: "/bin/run", Args: []string{"launch", "{agent}", "--"}, Dir: "/d"},
			func(a Agent) string { return a.ResumeCommand("s", "") },
			"AGENT_STACKS_DIR='/d' ZEN_AGENT='codex' '/bin/run' 'launch' 'codex' '--' resume 's'"},
		{"agent placeholder names the kind, not a custom binary", Claude,
			&Stack{Launcher: "/bin/run", Args: []string{"{agent}", "x{agent}"}, Dir: "/d"},
			func(a Agent) string {
				return New(Claude, "/opt/my-claude").WithStack(a.(*claudeAgent).stack).StartCommand("", "")
			},
			"AGENT_STACKS_DIR='/d' ZEN_AGENT='claude' '/bin/run' 'claude' 'x{agent}'"},
		{"nil stack claude start", Claude, nil,
			func(a Agent) string { return a.StartCommand("p", "m") },
			"claude --model 'm' 'p'"},
		{"nil stack claude resume", Claude, nil,
			func(a Agent) string { return a.ResumeCommand("s", "") },
			"claude --resume 's'"},
		{"nil stack codex start", Codex, nil,
			func(a Agent) string { return a.StartCommand("p", "m") },
			"codex -m 'm' 'p'"},
		{"nil stack codex resume", Codex, nil,
			func(a Agent) string { return a.ResumeCommand("s", "m") },
			"codex resume 's' -m 'm'"},
		{"empty stack launcher", Claude, &Stack{Dir: "/d"},
			func(a Agent) string { return a.StartCommand("p", "") },
			"claude 'p'"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ag := New(tt.kind, "").WithStack(tt.st)
			if got := tt.got(ag); got != tt.want {
				t.Errorf("command = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestWithStackKeepsBinAndLeavesOriginal(t *testing.T) {
	for _, kind := range AllKinds() {
		t.Run(string(kind), func(t *testing.T) {
			orig := New(kind, "/custom/real-bin")
			stacked := orig.WithStack(&Stack{Launcher: "/s/launch", Dir: "/d"})

			if got := stacked.Bin(); got != "/custom/real-bin" {
				t.Errorf("stacked Bin() = %q, want the real agent binary", got)
			}
			if got := orig.StartCommand("", ""); got != "/custom/real-bin" {
				t.Errorf("WithStack mutated the original agent: StartCommand() = %q", got)
			}
			if stacked.Kind() != kind {
				t.Errorf("stacked Kind() = %q, want %q", stacked.Kind(), kind)
			}
		})
	}
}

func TestClaudeLoadsExtraPluginsOnTopOfItsStack(t *testing.T) {
	plugins := []string{"/z/repo-stacks/app/abc/.config/zen/plugins/conventions", "/z/with space/p"}
	flags := " --plugin-dir '/z/repo-stacks/app/abc/.config/zen/plugins/conventions' --plugin-dir '/z/with space/p'"

	bare := New(Claude, "claude").WithPlugins(plugins)
	if got, want := bare.StartCommand("/review-pr", ""), "claude"+flags+" '/review-pr'"; got != want {
		t.Errorf("start without a stack:\n got %s\nwant %s", got, want)
	}
	if got, want := bare.ResumeCommand("abc", "opus"), "claude"+flags+" --model 'opus' --resume 'abc'"; got != want {
		t.Errorf("resume without a stack:\n got %s\nwant %s", got, want)
	}

	// The stack is applied after the plugins, as zen does, and both survive.
	st := &Stack{Launcher: "/s/launch", Args: []string{"{agent}", "--"}, Dir: "/z/stacks/wt"}
	stacked := New(Claude, "claude").WithPlugins(plugins).WithStack(st)
	got := stacked.StartCommand("/review-pr", "")
	if !strings.HasSuffix(got, "'/s/launch' 'claude' '--'"+flags+" '/review-pr'") {
		t.Errorf("start through a stack puts the plugins after the stack's own words:\n got %s", got)
	}

	// No plugins leaves the command as it was.
	if got, want := New(Claude, "claude").WithPlugins(nil).StartCommand("/review-pr", ""), "claude '/review-pr'"; got != want {
		t.Errorf("no plugins: got %s, want %s", got, want)
	}
}

func TestCodexIgnoresExtraPlugins(t *testing.T) {
	plain := New(Codex, "codex").StartCommand("go", "")
	if got := New(Codex, "codex").WithPlugins([]string{"/p"}).StartCommand("go", ""); got != plain {
		t.Errorf("codex with plugins = %s, want it unchanged: %s", got, plain)
	}
}
