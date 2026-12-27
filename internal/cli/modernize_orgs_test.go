package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func executeModernizeWithEnv(t *testing.T, env map[string]string, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Execute(context.Background(), args, IO{
		Out: &out,
		Err: &errOut,
		Getenv: func(name string) (string, bool) {
			value, ok := env[name]
			return value, ok
		},
	})
	return code, out.String(), errOut.String()
}

func TestModernizeGitHubOrgPaginationFiltersAndAuth(t *testing.T) {
	retired := gitBareRepo(t, map[string]string{"azure-pipelines.yml": retiredCopy})
	clean := gitBareRepo(t, map[string]string{"pipeline.yml": "steps:\n- script: echo ok\n"})
	const canary = "canary-github-token-abcdef987654"
	var (
		mu       sync.Mutex
		requests int
		authSeen []string
	)
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		authSeen = append(authSeen, r.Header.Get("Authorization"))
		mu.Unlock()
		if r.URL.Path != "/orgs/acme/repos" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("page") == "2" {
			_, _ = fmt.Fprintf(w, `[{"full_name":"acme/alpha-clean","clone_url":%q}]`, clean)
			return
		}
		w.Header().Set("Link", fmt.Sprintf(`<%s/orgs/acme/repos?per_page=100&page=2>; rel="next"`, server.URL))
		_, _ = fmt.Fprintf(w, `[
			{"full_name":"acme/zeta-retired","clone_url":%q},
			{"full_name":"acme/old","archived":true,"clone_url":%q},
			{"full_name":"acme/forked","fork":true,"clone_url":%q}
		]`, retired, clean, clean)
	}))
	defer server.Close()
	previous := modernizeGitHubAPIBase
	modernizeGitHubAPIBase = server.URL
	t.Cleanup(func() { modernizeGitHubAPIBase = previous })

	env := map[string]string{"GH_TOKEN": canary}
	code, output, stderr := executeModernizeWithEnv(t, env, "modernize", "--github-org", "acme", "--format", "json")
	if code != ExitOK {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	mu.Lock()
	gotRequests, gotAuth := requests, append([]string(nil), authSeen...)
	mu.Unlock()
	if gotRequests != 2 {
		t.Fatalf("requests = %d, want 2", gotRequests)
	}
	for _, header := range gotAuth {
		if header != "Bearer "+canary {
			t.Fatalf("Authorization header = %q", header)
		}
	}
	var report repoReport
	if err := json.Unmarshal([]byte(output), &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Roots) != 2 || report.Roots[0].Path != "acme/alpha-clean" || report.Roots[1].Path != "acme/zeta-retired" {
		t.Fatalf("roots must be sorted and filtered: %#v", report.Roots)
	}
	if len(report.Findings) != 1 || !strings.HasPrefix(report.Findings[0].Path, "acme/zeta-retired/") {
		t.Fatalf("findings = %#v", report.Findings)
	}
	for _, text := range []string{output, stderr} {
		if strings.Contains(text, canary) {
			t.Fatalf("token leaked: %s", text)
		}
	}
	_, second, secondErr := executeModernizeWithEnv(t, env, "modernize", "--github-org", "acme", "--format", "json")
	if second != output || secondErr != stderr {
		t.Fatal("organization enumeration must be deterministic")
	}

	code, output, stderr = executeModernizeWithEnv(t, env, "modernize", "--github-org", "acme",
		"--include-archived", "--include-forks", "--max-repos", "3", "--format", "json")
	if code != ExitOK {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	if err := json.Unmarshal([]byte(output), &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Roots) != 3 || report.Roots[0].Path != "acme/alpha-clean" || report.Roots[1].Path != "acme/forked" || report.Roots[2].Path != "acme/old" {
		t.Fatalf("include flags and cap failed: %#v", report.Roots)
	}
}

func TestModernizeAzureOrgPaginationAndAuth(t *testing.T) {
	retired := gitBareRepo(t, map[string]string{"azure-pipelines.yml": retiredCopy})
	clean := gitBareRepo(t, map[string]string{"pipeline.yml": "steps:\n- script: echo ok\n"})
	const canary = "canary-ado-pat-abcdef987654"
	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte(":"+canary))
	var (
		mu       sync.Mutex
		requests int
		authSeen []string
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		authSeen = append(authSeen, r.Header.Get("Authorization"))
		mu.Unlock()
		if r.URL.Path != "/contoso/proj/_apis/git/repositories" || r.URL.Query().Get("api-version") != "7.1" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("continuationToken") == "next-page" {
			_, _ = fmt.Fprintf(w, `{"value":[{"name":"alpha-clean","remoteUrl":%q}]}`, clean)
			return
		}
		w.Header().Set("x-ms-continuationtoken", "next-page")
		_, _ = fmt.Fprintf(w, `{"value":[{"name":"zeta-retired","remoteUrl":%q}]}`, retired)
	}))
	defer server.Close()
	previous := modernizeAzureDevOpsAPIBase
	modernizeAzureDevOpsAPIBase = server.URL
	t.Cleanup(func() { modernizeAzureDevOpsAPIBase = previous })

	env := map[string]string{"AZURE_DEVOPS_EXT_PAT": canary}
	code, output, stderr := executeModernizeWithEnv(t, env, "modernize",
		"--ado-org", "contoso", "--ado-project", "proj", "--format", "json")
	if code != ExitOK {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	mu.Lock()
	gotRequests, gotAuth := requests, append([]string(nil), authSeen...)
	mu.Unlock()
	if gotRequests != 2 {
		t.Fatalf("requests = %d, want 2", gotRequests)
	}
	for _, header := range gotAuth {
		if header != wantAuth {
			t.Fatalf("Authorization header = %q, want redacted Basic header", header)
		}
	}
	var report repoReport
	if err := json.Unmarshal([]byte(output), &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Roots) != 2 || report.Roots[0].Path != "contoso/proj/alpha-clean" || report.Roots[1].Path != "contoso/proj/zeta-retired" {
		t.Fatalf("roots must be sorted: %#v", report.Roots)
	}
	if len(report.Findings) != 1 || !strings.HasPrefix(report.Findings[0].Path, "contoso/proj/zeta-retired/") {
		t.Fatalf("findings = %#v", report.Findings)
	}
	for _, text := range []string{output, stderr} {
		if strings.Contains(text, canary) {
			t.Fatalf("token leaked: %s", text)
		}
	}
}

func TestModernizeOrgAPIErrors(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		args     []string
		env      map[string]string
		wantExit int
		want     string
	}{
		{
			name: "github not found", status: http.StatusNotFound,
			args:     []string{"modernize", "--github-org", "missing", "--format", "json"},
			env:      map[string]string{"GITHUB_TOKEN": "canary-github-error-token"},
			wantExit: ExitUsage, want: "not found",
		},
		{
			name: "github rate limit", status: http.StatusForbidden,
			args:     []string{"modernize", "--github-org", "acme", "--format", "json"},
			env:      map[string]string{"GH_TOKEN": "canary-github-error-token"},
			wantExit: ExitError, want: "rate limit",
		},
		{
			name: "ado unauthorized", status: http.StatusUnauthorized,
			args:     []string{"modernize", "--ado-org", "contoso", "--ado-project", "proj"},
			env:      map[string]string{"AZURE_DEVOPS_EXT_PAT": "canary-ado-error-token"},
			wantExit: ExitError, want: "authentication failed",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "secret body that must not be echoed", tc.status)
			}))
			defer server.Close()
			previousGitHub, previousAzure := modernizeGitHubAPIBase, modernizeAzureDevOpsAPIBase
			modernizeGitHubAPIBase, modernizeAzureDevOpsAPIBase = server.URL, server.URL
			t.Cleanup(func() { modernizeGitHubAPIBase, modernizeAzureDevOpsAPIBase = previousGitHub, previousAzure })
			code, output, stderr := executeModernizeWithEnv(t, tc.env, tc.args...)
			if code != tc.wantExit {
				t.Fatalf("exit = %d, want %d; stderr = %s", code, tc.wantExit, stderr)
			}
			if !strings.Contains(stderr, tc.want) {
				t.Fatalf("stderr = %q, want %q", stderr, tc.want)
			}
			for _, secret := range []string{"canary-github-error-token", "canary-ado-error-token", "secret body"} {
				if strings.Contains(output+stderr, secret) {
					t.Fatalf("error leaked %q: %s%s", secret, output, stderr)
				}
			}
		})
	}
}

func TestModernizeOrgFlagValidation(t *testing.T) {
	file := filepath.Join(t.TempDir(), "repos.txt")
	cases := [][]string{
		{"modernize", "--github-org", "acme", "--write"},
		{"modernize", "--github-org", "acme", "path"},
		{"modernize", "--github-org", "acme", "--repos-file", file},
		{"modernize", "--github-org", "acme", "--ado-org", "contoso", "--ado-project", "proj"},
		{"modernize", "--ado-org", "contoso"},
		{"modernize", "--ado-project", "proj"},
		{"modernize", "--github-org", "acme", "--max-repos", "0"},
	}
	for _, args := range cases {
		code, _, stderr := executeModernizeWithEnv(t, map[string]string{}, args...)
		if code != ExitUsage {
			t.Fatalf("%v: exit = %d, want %d; stderr = %s", args, code, ExitUsage, stderr)
		}
	}
}

func TestModernizeOrgRejectsUnsafeNames(t *testing.T) {
	for _, value := range []string{"", ".", "..", " acme", "acme ", ".acme", "acme.", "ac/me", `ac\me`, "ac?me", "ac#me", "ac%me", "ac\nme"} {
		for _, flag := range []string{"--github-org", "--ado-org", "--ado-project"} {
			args := []string{"modernize", flag, value}
			if flag == "--ado-project" {
				args = []string{"modernize", "--ado-org", "org", flag, value}
			}
			if flag == "--ado-org" {
				args = append(args, "--ado-project", "proj")
			}
			code, _, _ := executeModernizeWithEnv(t, map[string]string{}, args...)
			if code != ExitUsage {
				t.Fatalf("%v: exit = %d, want %d", args, code, ExitUsage)
			}
		}
	}
}

func TestModernizePaginationCannotLeaveAPIHostOrForwardAuth(t *testing.T) {
	const canary = "pagination-canary-token"
	var otherRequests int
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		otherRequests++
		if got := r.Header.Get("Authorization"); got != "" {
			t.Errorf("unexpected Authorization on other host: %q", got)
		}
	}))
	defer other.Close()
	server := httptest.NewServer(nil)
	server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Link", fmt.Sprintf("<%s/next>; rel=\"next\"", other.URL))
		_, _ = fmt.Fprint(w, "[]")
	})
	defer server.Close()
	previous := modernizeGitHubAPIBase
	modernizeGitHubAPIBase = server.URL
	t.Cleanup(func() { modernizeGitHubAPIBase = previous })
	code, output, stderr := executeModernizeWithEnv(t, map[string]string{"GH_TOKEN": canary}, "modernize", "--github-org", "acme")
	if code == ExitOK || otherRequests != 0 || strings.Contains(output+stderr, canary) {
		t.Fatalf("unsafe pagination: exit=%d otherRequests=%d output=%q stderr=%q", code, otherRequests, output, stderr)
	}
}

func TestModernizeRedirectDoesNotForwardAuth(t *testing.T) {
	const canary = "redirect-canary-token"
	var otherRequests int
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		otherRequests++
		if got := r.Header.Get("Authorization"); got != "" {
			t.Errorf("unexpected Authorization on redirect target: %q", got)
		}
	}))
	defer other.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusFound)
	}))
	defer server.Close()
	parsed, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	_, err = modernizeGetJSON(context.Background(), "GitHub", server.URL, "Bearer "+canary, parsed.Scheme, parsed.Host, &struct{}{})
	if err == nil || otherRequests != 0 || strings.Contains(err.Error(), canary) {
		t.Fatalf("redirect handling: err=%v otherRequests=%d", err, otherRequests)
	}
}

func TestModernizeEnumerationCapsUniquePagination(t *testing.T) {
	var requests int
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		page := r.URL.Query().Get("page")
		if page == "" {
			page = "1"
		}
		w.Header().Set("Link", fmt.Sprintf("<%s/orgs/acme/repos?page=%s>; rel=\"next\"", server.URL, page+"x"))
		_, _ = fmt.Fprint(w, "[]")
	}))
	defer server.Close()
	previous := modernizeGitHubAPIBase
	modernizeGitHubAPIBase = server.URL
	t.Cleanup(func() { modernizeGitHubAPIBase = previous })
	code, _, stderr := executeModernizeWithEnv(t, map[string]string{}, "modernize", "--github-org", "acme", "--max-repos", "1")
	if code != ExitError || requests != modernizeOrgRequestBudget || !strings.Contains(stderr, "request budget exceeded") {
		t.Fatalf("pagination cap: exit=%d requests=%d stderr=%q", code, requests, stderr)
	}
}

func TestModernizeEnumerationSkipsUntrustedCloneHost(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `[{"full_name":"acme/bad","clone_url":"https://evil.example/acme/bad.git"}]`)
	}))
	defer server.Close()
	previous := modernizeGitHubAPIBase
	modernizeGitHubAPIBase = server.URL
	t.Cleanup(func() { modernizeGitHubAPIBase = previous })

	code, output, stderr := executeModernizeWithEnv(t, map[string]string{}, "modernize", "--github-org", "acme", "--format", "json")
	if code != ExitOK || !strings.Contains(stderr, "acme/bad") || !strings.Contains(stderr, "skipped") {
		t.Fatalf("untrusted clone host: exit=%d stderr=%q", code, stderr)
	}
	var report repoReport
	if err := json.Unmarshal([]byte(output), &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Roots) != 0 {
		t.Fatalf("roots = %#v", report.Roots)
	}
}

func TestModernizeRejectsControlCharactersFromAPIRepositoryNames(t *testing.T) {
	cases := []struct {
		name string
		args []string
		body string
	}{
		{name: "github", args: []string{"modernize", "--github-org", "acme"}, body: `[{"full_name":"acme/bad\nname"}]`},
		{name: "ado", args: []string{"modernize", "--ado-org", "acme", "--ado-project", "proj"}, body: `{"value":[{"name":"bad\nname"}]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			previousGitHub, previousAzure := modernizeGitHubAPIBase, modernizeAzureDevOpsAPIBase
			modernizeGitHubAPIBase, modernizeAzureDevOpsAPIBase = server.URL, server.URL
			t.Cleanup(func() { modernizeGitHubAPIBase, modernizeAzureDevOpsAPIBase = previousGitHub, previousAzure })
			code, _, stderr := executeModernizeWithEnv(t, map[string]string{}, tc.args...)
			if code != ExitError || !strings.Contains(stderr, "invalid repository name") || strings.Contains(stderr, "bad\nname") {
				t.Fatalf("exit=%d stderr=%q", code, stderr)
			}
		})
	}
}
