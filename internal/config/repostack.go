package config

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// RepoStackFile is where a repository names the stacks its sessions should
// launch through, relative to the repository root.
const RepoStackFile = ".config/zen/stack.yaml"

// repoStackDir is the directory of a repository that a snapshot holds: the
// stack file and anything beside it that its commands refer to.
// It is not .zen, which zen keeps for its own untracked files in a worktree.
const repoStackDir = ".config/zen"

// repoStackFile is the content of RepoStackFile.
type repoStackFile struct {
	Stack       string `yaml:"stack"`
	ReviewStack string `yaml:"review_stack"`
}

// repoStack is a stack a repository names for itself, read at one commit.
type repoStack struct {
	value  string // the command, with "./" words made absolute
	source string // for messages, e.g. ".config/zen/stack.yaml review_stack at origin/main (1a2b3c4)"
}

// repoStackFor returns the stack repo names for itself, or nil when the user
// has not set repos.<repo>.repo_stack or the repository names none for mode.
//
// The file is read from the commit that repo_stack names in the repository's
// main clone, never from a worktree, so a pull request cannot change the
// command its own review runs. The repository's .config/zen directory at that commit
// is copied under zen's home, and a word of the command that starts with "./"
// is resolved against that copy.
func (c *Config) repoStackFor(mode StackMode, repo string) (*repoStack, error) {
	rc, ok := c.Repos[repo]
	ref := strings.TrimSpace(rc.RepoStack)
	if !ok || ref == "" {
		return nil, nil
	}
	key := fmt.Sprintf("repos.%s.repo_stack", repo)
	clone := filepath.Join(rc.BasePath, repo)

	sha, err := gitOutput(clone, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err != nil {
		return nil, fmt.Errorf("%s: %q is not a commit in %s", key, ref, clone)
	}
	raw, err := gitOutput(clone, "show", sha+":"+RepoStackFile)
	if err != nil {
		// The repository has no stack file at that commit.
		return nil, nil
	}
	var file repoStackFile
	if err := yaml.Unmarshal([]byte(raw), &file); err != nil {
		return nil, fmt.Errorf("%s at %s: %w", RepoStackFile, ref, err)
	}

	value, name := strings.TrimSpace(file.Stack), "stack"
	if mode == ReviewStack && strings.TrimSpace(file.ReviewStack) != "" {
		value, name = strings.TrimSpace(file.ReviewStack), "review_stack"
	}
	if value == "" {
		return nil, nil
	}
	source := fmt.Sprintf("%s %s at %s (%s)", RepoStackFile, name, ref, sha[:7])

	root, err := snapshotRepoStack(clone, repo, sha)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", source, err)
	}
	words, err := splitWords(value)
	if err != nil {
		return nil, &StackError{Value: value, Source: source, Err: err}
	}
	for i, w := range words {
		if strings.HasPrefix(w, "./") {
			w = filepath.Join(root, w)
		}
		words[i] = quoteWord(w)
	}
	return &repoStack{value: strings.Join(words, " "), source: source}, nil
}

// snapshotRepoStack copies the repository's .config/zen directory at sha to
// <zen home>/repo-stacks/<repo>/<sha> and returns that directory, which
// stands in for the repository root. A copy that exists is reused.
func snapshotRepoStack(clone, repo, sha string) (string, error) {
	parent := filepath.Join(Dir(), "repo-stacks", repo)
	root := filepath.Join(parent, sha)
	if _, err := os.Stat(root); err == nil {
		return root, nil
	}
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(parent, sha+".tmp-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)

	archive := exec.Command("git", "-C", clone, "archive", "--format=tar", sha, repoStackDir)
	extract := exec.Command("tar", "-x", "-C", tmp)
	var stderr bytes.Buffer
	archive.Stderr, extract.Stderr = &stderr, &stderr
	pipe, err := archive.StdoutPipe()
	if err != nil {
		return "", err
	}
	extract.Stdin = pipe
	if err := extract.Start(); err != nil {
		return "", err
	}
	archiveErr := archive.Run()
	extractErr := extract.Wait()
	if archiveErr != nil || extractErr != nil {
		return "", fmt.Errorf("copying %s at %s: %s", repoStackDir, sha[:7], strings.TrimSpace(stderr.String()))
	}
	if err := os.Rename(tmp, root); err != nil {
		// Another zen made the same copy first.
		if _, statErr := os.Stat(root); statErr == nil {
			return root, nil
		}
		return "", err
	}
	return root, nil
}

// quoteWord writes w so that splitWords reads it back as one word.
func quoteWord(w string) string {
	if w != "" && !strings.ContainsAny(w, " \t\n'\"\\") {
		return w
	}
	return "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
}

// gitOutput runs git in dir and returns its trimmed standard output.
func gitOutput(dir string, args ...string) (string, error) {
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	return strings.TrimSpace(string(out)), err
}
