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

// RepoStackFile is where a repository names what it adds to the sessions
// zen starts in it, relative to the repository root.
const RepoStackFile = ".config/zen/stack.yaml"

// repoStackDir is the directory of a repository that a snapshot holds: the
// stack file and the plugins it names.
// It is not .zen, which zen keeps for its own untracked files in a worktree.
const repoStackDir = ".config/zen"

// repoStackFile is the content of RepoStackFile.
type repoStackFile struct {
	// Plugins are directories under .config/zen, each written "./...".
	Plugins []string `yaml:"plugins"`
}

// RepoPlugins are the agent plugins a repository adds to its sessions, read
// at one commit. A nil *RepoPlugins adds nothing.
type RepoPlugins struct {
	dirs   []string
	source string
}

// Dirs returns the plugin directories, as absolute paths outside any
// worktree.
func (p *RepoPlugins) Dirs() []string {
	if p == nil {
		return nil
	}
	return p.dirs
}

// Source says where the plugins were read, for messages: the file, the
// commit the user named, and the commit that resolved to.
func (p *RepoPlugins) Source() string {
	if p == nil {
		return ""
	}
	return p.source
}

// Names returns each plugin directory's base name.
func (p *RepoPlugins) Names() []string {
	var names []string
	for _, d := range p.Dirs() {
		names = append(names, filepath.Base(d))
	}
	return names
}

// RepoPlugins returns the plugins repo adds to its sessions, or nil when the
// user has not set repos.<repo>.repo_stack or the repository names none.
//
// A plugin can carry hooks, which run on the user's machine, so the file is
// read from the commit that repo_stack names in the repository's main clone
// and never from a worktree: a pull request cannot change what its own
// review loads. The repository's .config/zen directory at that commit is
// copied under zen's home and the plugins are used from that copy.
//
// The plugins are added to whatever the session launches through. They never
// replace the user's own stack.
func (c *Config) RepoPlugins(repo string) (*RepoPlugins, error) {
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
	source := fmt.Sprintf("%s at %s (%s)", RepoStackFile, ref, sha[:7])

	var file repoStackFile
	dec := yaml.NewDecoder(strings.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&file); err != nil && err.Error() != "EOF" {
		return nil, fmt.Errorf("%s: %w", source, err)
	}
	if len(file.Plugins) == 0 {
		return nil, nil
	}

	root, err := snapshotRepoStack(clone, repo, sha)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", source, err)
	}
	plugins := &RepoPlugins{source: source}
	for _, entry := range file.Plugins {
		rel := filepath.Clean(strings.TrimSpace(entry))
		if !strings.HasPrefix(strings.TrimSpace(entry), "./") || !strings.HasPrefix(rel, repoStackDir+string(filepath.Separator)) {
			return nil, fmt.Errorf("%s: plugin %q must be a directory under ./%s/", source, entry, repoStackDir)
		}
		dir := filepath.Join(root, rel)
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			return nil, fmt.Errorf("%s: plugin %q is not a directory at that commit", source, entry)
		}
		plugins.dirs = append(plugins.dirs, dir)
	}
	return plugins, nil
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

// gitOutput runs git in dir and returns its trimmed standard output.
func gitOutput(dir string, args ...string) (string, error) {
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	return strings.TrimSpace(string(out)), err
}
