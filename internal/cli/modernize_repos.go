package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	catalogdata "github.com/HarnageaGabriel/trasloco/catalog"
	"github.com/HarnageaGabriel/trasloco/internal/catalog"
	"github.com/HarnageaGabriel/trasloco/internal/diag"
)

const modernizeRepoConcurrency = 4

type modernizeRepo struct {
	label string
	url   string
}

var (
	repoURLUserInfo = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)[^/@\s]+@`)
	repoSCPLike     = regexp.MustCompile(`^[A-Za-z0-9._-]+@[A-Za-z0-9.-]+:[^@\s]+$`)
	repoOwners      = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	repoWindowsPath = regexp.MustCompile(`^[A-Za-z]:[\\/]`)
)

// runModernizeRepos clones every repository listed in --repos-file and scans it
// with the same logic as path-based runs. --write is refused by the caller.
func runModernizeRepos(ctx context.Context, a *app, options modernizeOptions) error {
	repos, err := readModernizeRepoFile(options.reposFile)
	if err != nil {
		return usageError(err)
	}
	collector := diag.NewCollector(diag.WithRedactor(a.io.Redactor))
	cat, err := catalog.Load(ctx, catalogdata.FS, collector)
	if err != nil {
		return fmt.Errorf("load catalog: %w", err)
	}

	base, err := os.MkdirTemp("", "trasloco-repos-")
	if err != nil {
		return fmt.Errorf("create temporary directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(base) }()
	hooks := filepath.Join(base, "no-hooks")

	cloneErrs := make([]error, len(repos))
	workers := modernizeRepoConcurrency
	if len(repos) < workers {
		workers = len(repos)
	}
	sem := make(chan struct{}, workers)
	var wait sync.WaitGroup
	for index := range repos {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			dest := filepath.Join(base, fmt.Sprintf("repo-%d", index))
			if cloneErr := cloneModernizeRepo(ctx, repos[index].url, dest, hooks); cloneErr != nil {
				cloneErrs[index] = cloneErr
			}
		}(index)
	}
	wait.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}

	result := modernizeResult{}
	rootIndex := make(map[string]int, len(repos))
	for _, repo := range repos {
		if _, ok := rootIndex[repo.label]; ok {
			continue
		}
		rootIndex[repo.label] = len(result.roots)
		result.roots = append(result.roots, modernizeRoot{Path: repo.label})
	}

	var files []scanFile
	ioFailed := 0
	for index, repo := range repos {
		root := rootIndex[repo.label]
		if err := cloneErrs[index]; err != nil {
			_, _ = fmt.Fprintf(a.io.Err, "trasloco: warning: %s: %v\n", repo.label, err)
			result.roots[root].Unscanned = true
			ioFailed++
			continue
		}
		repoFiles, notices, failures, failed := scanModernizeRepoFiles(filepath.Join(base, fmt.Sprintf("repo-%d", index)), repo.label, options.check)
		for _, notice := range notices {
			_, _ = fmt.Fprintf(a.io.Err, "trasloco: warning: %s\n", notice)
		}
		if failed {
			result.roots[root].Unscanned = true
		}
		ioFailed += failures
		files = append(files, repoFiles...)
	}
	if len(files) == 0 {
		_, _ = fmt.Fprintln(a.io.Err, "trasloco: warning: 0 YAML files scanned")
	}
	result, ioFailed, strictFailed, rewriteFailed := scanModernizeFiles(ctx, a, options, cat, files, result, rootIndex, ioFailed)
	if err := ctx.Err(); err != nil {
		return err
	}
	return finishModernize(a, options, result, ioFailed, strictFailed, rewriteFailed)
}

// readModernizeRepoFile parses one clone URL or GitHub owner/repo per line.
// Blank lines and lines starting with '#' are ignored. Duplicates collapse.
func readModernizeRepoFile(path string) ([]modernizeRepo, error) {
	data, err := os.ReadFile(path) //nolint:gosec // --repos-file is an explicit user-provided path.
	if err != nil {
		return nil, fmt.Errorf("read --repos-file: %w", err)
	}
	var repos []modernizeRepo
	seen := make(map[string]bool)
	for number, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		cloneURL, err := modernizeRepoCloneURL(line)
		if err != nil {
			return nil, fmt.Errorf("--repos-file line %d: %w", number+1, err)
		}
		label := repoURLUserInfo.ReplaceAllString(line, "$1")
		key := label + "\x00" + cloneURL
		if seen[key] {
			continue
		}
		seen[key] = true
		repos = append(repos, modernizeRepo{label: label, url: cloneURL})
	}
	return repos, nil
}

// modernizeRepoCloneURL accepts only https, ssh, local file URLs/paths and
// GitHub owner/repo shorthand. Lines starting with '-' are refused so a value
// can never be read as a git option, even though callers also pass '--'.
func modernizeRepoCloneURL(line string) (string, error) {
	if strings.HasPrefix(line, "-") {
		return "", errors.New("repository must not start with '-'")
	}
	for _, r := range line {
		if r < 0x20 || r == 0x7f {
			return "", errors.New("repository contains control characters")
		}
	}
	lower := strings.ToLower(line)
	if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "ssh://") || strings.HasPrefix(lower, "file://") {
		parsed, err := url.Parse(line)
		if err != nil {
			return "", errors.New("invalid repository URL")
		}
		switch parsed.Scheme {
		case "file":
			if parsed.Path == "" {
				return "", errors.New("file URL needs a path")
			}
		case "https", "ssh":
			if parsed.Host == "" {
				return "", errors.New("repository URL needs a host")
			}
		default:
			return "", fmt.Errorf("unsupported URL scheme %q", parsed.Scheme)
		}
		return line, nil
	}
	if strings.Contains(line, "://") {
		return "", errors.New("unsupported URL scheme")
	}
	if repoSCPLike.MatchString(line) {
		return line, nil
	}
	if repoWindowsPath.MatchString(line) || strings.HasPrefix(line, "/") || strings.HasPrefix(line, "\\") || strings.HasPrefix(line, ".") {
		return line, nil
	}
	if strings.Count(line, "/") == 1 && !strings.ContainsAny(line, "\\:") {
		owner, name, _ := strings.Cut(line, "/")
		if repoOwners.MatchString(owner) && repoOwners.MatchString(name) && name != ".git" {
			return "https://github.com/" + line, nil
		}
	}
	return line, nil
}

func cloneModernizeRepo(ctx context.Context, cloneURL, dest, hooks string) error {
	args := []string{
		"-c", "core.hooksPath=" + hooks,
		"-c", "submodule.recurse=false",
		"clone", "--depth", "1", "--no-tags", "--single-branch",
		"--no-recurse-submodules", "--quiet", "--", cloneURL, dest,
	}
	cmd := exec.CommandContext(ctx, "git", args...) //nolint:gosec // fixed git binary, validated arguments, no shell.
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return errors.New(sanitizeGitCloneError(stderr.String(), err))
	}
	return nil
}

func sanitizeGitCloneError(stderr string, err error) string {
	text := repoURLUserInfo.ReplaceAllString(stderr, "$1")
	line := ""
	for _, candidate := range strings.Split(text, "\n") {
		if candidate = strings.TrimSpace(candidate); candidate != "" {
			line = candidate
		}
	}
	if line == "" {
		line = err.Error()
	}
	return "git clone failed: " + line
}

// scanModernizeRepoFiles lists the YAML files of one clone and relabels their
// paths with the stable repository spec instead of the temporary directory.
func scanModernizeRepoFiles(dir, label string, failClosed bool) ([]scanFile, []string, int, bool) {
	files, notices, failures, failedRoots := pipelineFiles([]string{dir}, failClosed)
	relabel := func(text string) string {
		return strings.ReplaceAll(strings.ReplaceAll(text, filepath.ToSlash(dir), label), dir, label)
	}
	for index := range notices {
		notices[index] = relabel(notices[index])
	}
	for index := range files {
		relative, err := filepath.Rel(dir, files[index].path)
		if err != nil {
			relative = filepath.Base(files[index].path)
		}
		files[index].display = label + "/" + filepath.ToSlash(relative)
		files[index].roots = []string{label}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].display < files[j].display })
	return files, notices, failures, len(failedRoots) > 0
}
