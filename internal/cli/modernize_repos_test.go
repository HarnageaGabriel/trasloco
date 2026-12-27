package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HarnageaGabriel/trasloco/internal/dialect/azurepipelines/modernize"
)

func gitBareRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not available")
	}
	work := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(context.Background(), "git", args...)
		cmd.Dir = work
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
			"GIT_TERMINAL_PROMPT=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q")
	for name, content := range files {
		path := filepath.Join(work, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("add", "-A")
	run("commit", "-q", "-m", "init")
	bare := filepath.Join(t.TempDir(), "repo.git")
	run("clone", "-q", "--bare", work, bare)
	return bare
}

func writeReposFile(t *testing.T, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "repos.txt")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

type repoReport struct {
	Findings []struct {
		Path string `json:"path"`
	} `json:"findings"`
	Roots []struct {
		Path         string `json:"path"`
		FilesScanned int    `json:"filesScanned"`
		Findings     int    `json:"findings"`
		Pass         bool   `json:"pass"`
	} `json:"roots"`
}

func TestModernizeReposFileScansLocalBareRepos(t *testing.T) {
	retired := gitBareRepo(t, map[string]string{"azure-pipelines.yml": retiredCopy})
	clean := gitBareRepo(t, map[string]string{"pipeline.yml": "steps:\n- script: echo ok\n"})
	repos := writeReposFile(t, "# repositories", "", clean, retired)

	code, output, stderr := executeModernize(t, "modernize", "--repos-file", repos, "--format", "json")
	if code != ExitOK {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	var report repoReport
	if err := json.Unmarshal([]byte(output), &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Roots) != 2 {
		t.Fatalf("roots = %d, want 2: %s", len(report.Roots), output)
	}
	if report.Roots[0].Path != clean || report.Roots[1].Path != retired {
		t.Fatalf("roots must follow file order: %#v", report.Roots)
	}
	if report.Roots[0].Findings != 0 || !report.Roots[0].Pass || report.Roots[1].Findings != 1 || report.Roots[1].Pass {
		t.Fatalf("root stats = %#v", report.Roots)
	}
	if len(report.Findings) != 1 || !strings.HasPrefix(report.Findings[0].Path, retired+"/") {
		t.Fatalf("finding path must use the repo label: %#v", report.Findings)
	}
	if strings.Contains(output, filepath.Base(repos)) || strings.Contains(output, "trasloco-repos-") {
		t.Fatalf("report leaked a temporary path: %s", output)
	}

	code, _, stderr = executeModernize(t, "modernize", "--repos-file", repos, "--check")
	if code != ExitPolicy || stderr != "" {
		t.Fatalf("--check exit = %d, stderr = %s", code, stderr)
	}
}

func TestModernizeReposFileIsolatesCloneFailure(t *testing.T) {
	retired := gitBareRepo(t, map[string]string{"azure-pipelines.yml": retiredCopy})
	missing := filepath.Join(t.TempDir(), "missing")
	repos := writeReposFile(t, missing, retired)

	code, output, stderr := executeModernize(t, "modernize", "--repos-file", repos, "--format", "json")
	if code != ExitError {
		t.Fatalf("exit = %d, want 1; stderr = %s", code, stderr)
	}
	if !strings.Contains(stderr, missing) {
		t.Fatalf("clone failure must name the repository: %s", stderr)
	}
	var report repoReport
	if err := json.Unmarshal([]byte(output), &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Roots) != 2 || report.Roots[0].Path != missing || report.Roots[0].Pass || report.Roots[1].FilesScanned != 1 || report.Roots[1].Findings != 1 {
		t.Fatalf("failed clone must only fail its own root: %#v", report.Roots)
	}
	if len(report.Findings) != 1 || !strings.HasPrefix(report.Findings[0].Path, retired+"/") {
		t.Fatalf("other repositories must still be scanned: %#v", report.Findings)
	}
}

func TestModernizeReposFileRefusesWrite(t *testing.T) {
	code, _, stderr := executeModernize(t, "modernize", "--write", "--repos-file", "repos.txt")
	if code != ExitUsage {
		t.Fatalf("exit = %d, want 64; stderr = %s", code, stderr)
	}
	if !strings.Contains(stderr, "--write cannot be used with --repos-file") {
		t.Fatalf("stderr = %s", stderr)
	}
}

func TestModernizeRepoCloneURL(t *testing.T) {
	accepted := map[string]string{
		"https://github.com/o/r":       "https://github.com/o/r",
		"ssh://git@github.com/o/r.git": "ssh://git@github.com/o/r.git",
		"git@github.com:o/r.git":       "git@github.com:o/r.git",
		"owner/repo":                   "https://github.com/owner/repo",
		"/tmp/repo":                    "/tmp/repo",
		`C:\repos\example`:             `C:\repos\example`,
		"./relative/repo":              "./relative/repo",
	}
	for line, want := range accepted {
		got, err := modernizeRepoCloneURL(line)
		if err != nil || got != want {
			t.Fatalf("%q -> %q, %v; want %q", line, got, err, want)
		}
	}
	rejected := []string{
		"-oProxyCommand=calc",
		"http://example.com/r.git",
		"git://example.com/r.git",
		"file:///tmp/repo",
		"ext::sh -c calc",
		"fd::3",
		"https://",
		"https://example.com/o/r?token=supersecret",
		"https://example.com/o/r#supersecret",
		"https://user@example.com/o/r",
		"https://user:supersecret@example.com/o/r",
		"ssh://git:supersecret@github.com/o/r.git",
		"user:supersecret@github.com:o/r.git",
		"owner/repo/r",
	}
	for _, line := range rejected {
		if _, err := modernizeRepoCloneURL(line); err == nil {
			t.Fatalf("%q must be rejected", line)
		} else if strings.Contains(err.Error(), "supersecret") {
			t.Fatalf("%q: error leaked the credential: %v", line, err)
		}
	}
}

func TestModernizeCloneEnvScrubsCredentialsAndScopesHeader(t *testing.T) {
	t.Setenv("GH_TOKEN", "gh-secret")
	t.Setenv("GITHUB_TOKEN", "github-secret")
	t.Setenv("AZURE_DEVOPS_EXT_PAT", "ado-secret")
	t.Setenv("GIT_ASKPASS", "askpass")
	t.Setenv("SSH_ASKPASS", "ssh-askpass")
	t.Setenv("GIT_TRACE", "1")
	t.Setenv("GIT_CONFIG_COUNT", "2")
	auth := &modernizeRepoAuth{scheme: "https", host: "github.com", header: "Bearer gh-secret"}
	env := strings.Join(modernizeCloneEnv("https://github.com/acme/repo.git", auth), "\n")
	for _, value := range []string{"GH_TOKEN=", "GITHUB_TOKEN=", "AZURE_DEVOPS_EXT_PAT=", "GIT_ASKPASS=", "SSH_ASKPASS=", "GIT_TRACE="} {
		if strings.Contains(env, value) {
			t.Fatalf("child environment contains %q: %s", value, env)
		}
	}
	if strings.Contains(env, "GIT_CONFIG_COUNT=2") || strings.Count(env, "GIT_CONFIG_COUNT=1") != 1 {
		t.Fatalf("inherited git config was not scrubbed: %s", env)
	}
	if !strings.Contains(env, "GIT_CONFIG_KEY_0=http.https://github.com/.extraheader") || !strings.Contains(env, "GIT_TERMINAL_PROMPT=0") {
		t.Fatalf("header is not host-scoped: %s", env)
	}
}

func TestModernizeTextReportEscapesUnsafeUnicode(t *testing.T) {
	var out bytes.Buffer
	result := modernizeResult{findings: []modernize.Finding{{Path: "bad\u2028\u2029\u202e\u200b.yml", RetiredTask: "task", Action: "action"}}}
	if err := writeModernizeText(&out, result); err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(out.String(), "\u2028\u2029\u202e\u200b") || strings.Contains(out.String(), "bad\n") {
		t.Fatalf("unsafe text was emitted: %q", out.String())
	}
}

func TestModernizeRepoFileRefusesSecrets(t *testing.T) {
	for _, line := range []string{
		"https://example.com/o/r?token=supersecret",
		"https://example.com/o/r#supersecret",
		"https://user:supersecret@example.com/org/repo",
		"https://supersecret@example.com/org/repo",
		"user:supersecret@example.com:org/repo",
	} {
		if _, err := readModernizeRepoFile(writeReposFile(t, line)); err == nil || strings.Contains(err.Error(), "supersecret") {
			t.Fatalf("%q: err = %v", line, err)
		}
	}
}

func TestModernizeRepoFileRedactsCredentials(t *testing.T) {
	for _, line := range []string{
		"https://token:secret@example.com/org/repo",
		"ssh://user:secret@example.com/org/repo",
	} {
		if _, err := readModernizeRepoFile(writeReposFile(t, line)); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatalf("%q: err = %v", line, err)
		}
	}
	for _, stderr := range []string{
		"fatal: unable to access 'https://token:secret@example.com/org/repo': denied",
		"fatal: could not read from 'user:pass@example.com:org/repo'",
	} {
		message := sanitizeGitError(stderr, os.ErrPermission)
		if strings.Contains(message, "secret") || strings.Contains(message, "pass") {
			t.Fatalf("clone error leaked credentials: %s", message)
		}
	}
}

func TestModernizeTreePath(t *testing.T) {
	for _, name := range []string{
		"", "/a.yml", "a//b.yml", "./a.yml", "a/./b.yml", "../a.yml", "a/../b.yml",
		"a/.git/config.yml", ".GIT/x.yml", `a\b.yml`, "a:b.yml", "a./b.yml", "a /b.yml",
		"CON.yml", "dir/COM1.yaml", "dir/sub/LPT9.yml", "nul",
	} {
		if _, err := modernizeTreePath(map[string]struct{}{}, name); err == nil {
			t.Fatalf("%q must be rejected", name)
		}
	}
	for _, name := range []string{"azure-pipelines.yml", "dir/sub/pipeline.yaml", ".github/workflows/a.yml", "com10.yml", "console.yml"} {
		clean, err := modernizeTreePath(map[string]struct{}{}, name)
		if err != nil || filepath.ToSlash(clean) != name {
			t.Fatalf("%q -> %q, %v", name, clean, err)
		}
	}
}

func TestModernizeTreePathDetectsCaseCollisions(t *testing.T) {
	seen := make(map[string]struct{})
	if _, err := modernizeTreePath(seen, "dir/pipeline.yml"); err != nil {
		t.Fatal(err)
	}
	if _, err := modernizeTreePath(seen, "dir/PIPELINE.yml"); err == nil {
		t.Fatal("case-insensitive collision must be rejected")
	}
}

func TestModernizeYAMLBudget(t *testing.T) {
	budget := modernizeYAMLBudget{}
	for index := 0; index < modernizeMaxYAMLEntries; index++ {
		if err := budget.admit(1); err != nil {
			t.Fatalf("entry %d: %v", index, err)
		}
	}
	if err := budget.admit(1); err == nil {
		t.Fatal("entry budget must be enforced")
	}
	budget = modernizeYAMLBudget{}
	if err := budget.admit(modernizeMaxYAMLBytes + 1); err == nil {
		t.Fatal("byte budget must be enforced")
	}
}
