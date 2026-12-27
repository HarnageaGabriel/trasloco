package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	catalogdata "github.com/HarnageaGabriel/trasloco/catalog"
	"github.com/HarnageaGabriel/trasloco/internal/catalog"
	"github.com/HarnageaGabriel/trasloco/internal/diag"
	"github.com/HarnageaGabriel/trasloco/internal/yamlx"
)

const (
	modernizeRepoConcurrency = 4
	modernizeCloneTimeout    = 3 * time.Minute

	modernizeMaxYAMLEntries = 10000
	modernizeMaxYAMLBytes   = 256 << 20
	modernizeMaxTreeBytes   = 64 << 20

	modernizeAPITimeout       = 30 * time.Second
	modernizeAPIResponseLimit = 8 << 20
	modernizeMaxOrgPages      = 1000
	modernizeOrgRequestBudget = 50
)

// API bases are variables so tests can point them at httptest servers.
var (
	modernizeGitHubAPIBase      = "https://api.github.com"
	modernizeAzureDevOpsAPIBase = "https://dev.azure.com"
	modernizeHTTPClient         = &http.Client{Timeout: modernizeAPITimeout, CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}}
)

func validateModernizeOrgValue(value string) error {
	if value == "." || value == ".." || strings.TrimSpace(value) != value || strings.HasPrefix(value, ".") || strings.HasSuffix(value, ".") {
		return errors.New("must not be empty, whitespace-padded, or start/end with a dot")
	}
	for _, r := range value {
		if unicode.IsControl(r) || unicode.IsSpace(r) || strings.ContainsRune(`/\\?#%`, r) {
			return errors.New("contains an invalid character")
		}
	}
	return nil
}

func validateModernizeAPIText(value, field string) error {
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("%s is empty", field)
	}
	for _, r := range value {
		if !modernizeTextRuneAllowed(r) {
			return fmt.Errorf("%s contains non-printable or format characters", field)
		}
	}
	return nil
}

func modernizeTextRuneAllowed(r rune) bool {
	return unicode.IsPrint(r) && !unicode.IsControl(r) && !unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)
}

func escapeModernizeText(value string) string {
	return strings.Map(func(r rune) rune {
		if modernizeTextRuneAllowed(r) {
			return r
		}
		return '\ufffd'
	}, value)
}

type modernizeRepo struct {
	label string
	url   string
}

var (
	repoUserInfo    = regexp.MustCompile(`(?i)[^@\s/:]+(?::[^@\s/]*)?@`)
	repoSCPLike     = regexp.MustCompile(`^[A-Za-z0-9._-]+@[A-Za-z0-9.-]+:[^@\s]+$`)
	repoOwners      = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	repoWindowsPath = regexp.MustCompile(`^[A-Za-z]:[\\/]`)
)

// runModernizeRepos resolves repositories from --repos-file or an organization
// enumeration, then clones and scans each with path-run logic. --write is
// refused by the caller.
func runModernizeRepos(ctx context.Context, a *app, options modernizeOptions) error {
	var (
		repos []modernizeRepo
		auth  *modernizeRepoAuth
		err   error
	)
	switch {
	case options.githubOrg != "":
		repos, auth, err = enumerateModernizeGitHubRepos(ctx, a, options)
	case options.adoOrg != "":
		repos, auth, err = enumerateModernizeAzureRepos(ctx, a, options)
	default:
		repos, err = readModernizeRepoFile(options.reposFile)
		if err != nil {
			return usageError(err)
		}
	}
	if err != nil {
		var apiErr *modernizeAPIError
		if errors.As(err, &apiErr) && apiErr.status == http.StatusNotFound {
			return usageError(err)
		}
		return err
	}
	return scanModernizeRepos(ctx, a, options, repos, auth)
}

func scanModernizeRepos(ctx context.Context, a *app, options modernizeOptions, repos []modernizeRepo, auth *modernizeRepoAuth) error {
	collector := diag.NewCollector(diag.WithRedactor(a.io.Redactor))
	cat, err := catalog.Load(ctx, catalogdata.FS, collector)
	if err != nil {
		return fmt.Errorf("load catalog: %w", err)
	}

	base, err := os.MkdirTemp("", "trasloco-repos-")
	if err != nil {
		return fmt.Errorf("create temporary directory: %w", err)
	}
	defer func() {
		if removeErr := removeModernizeTemp(base); removeErr != nil {
			_, _ = fmt.Fprintf(a.io.Err, "trasloco: warning: could not clean up temporary clones: %v\n", removeErr)
		}
	}()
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
			cloneCtx, cancel := context.WithTimeout(ctx, modernizeCloneTimeout)
			defer cancel()
			if cloneErr := cloneModernizeRepo(cloneCtx, repos[index].url, dest, hooks, auth); cloneErr != nil {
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
			_, _ = fmt.Fprintf(a.io.Err, "trasloco: warning: %s: %s\n", repo.label, a.io.Redactor.Redact(err.Error()))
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

// modernizeRepoAuth carries an enumeration credential for a single run.
type modernizeRepoAuth struct {
	scheme    string
	host      string
	apiScheme string
	apiHost   string
	header    string
	secret    string
	encoded   string
}

type modernizeAPIError struct {
	provider string
	status   int
	message  string
}

func (e *modernizeAPIError) Error() string { return e.message }

func modernizeEnvToken(a *app, names ...string) string {
	for _, name := range names {
		if value, ok := a.io.Getenv(name); ok {
			if value = strings.TrimSpace(value); value != "" {
				return value
			}
		}
	}
	return ""
}

func enumerateModernizeGitHubRepos(ctx context.Context, a *app, options modernizeOptions) ([]modernizeRepo, *modernizeRepoAuth, error) {
	baseURL, err := url.Parse(strings.TrimRight(modernizeGitHubAPIBase, "/"))
	if err != nil || baseURL.Scheme == "" || baseURL.Host == "" {
		return nil, nil, errors.New("GitHub API base URL is invalid")
	}
	auth := &modernizeRepoAuth{scheme: "https", host: "github.com", apiScheme: baseURL.Scheme, apiHost: baseURL.Host}
	if token := modernizeEnvToken(a, "GH_TOKEN", "GITHUB_TOKEN"); token != "" {
		a.io.Redactor.Add(token)
		auth.secret = token
		auth.header = "Bearer " + token
	}
	base := strings.TrimRight(modernizeGitHubAPIBase, "/")
	endpoint := base + "/orgs/" + url.PathEscape(options.githubOrg) + "/repos?per_page=100"
	seen := make(map[string]bool)
	var repos []modernizeRepo
	pages := 0
	for endpoint != "" {
		pages++
		if pages > modernizeOrgRequestBudget {
			return nil, nil, fmt.Errorf("GitHub organization %q: request budget exceeded %d pages while collecting eligible repositories", options.githubOrg, modernizeOrgRequestBudget)
		}
		if pages > modernizeMaxOrgPages {
			return nil, nil, fmt.Errorf("GitHub organization %q: pagination exceeded %d pages", options.githubOrg, modernizeMaxOrgPages)
		}
		if seen[endpoint] {
			return nil, nil, fmt.Errorf("GitHub organization %q: API pagination loop", options.githubOrg)
		}
		seen[endpoint] = true
		var page []struct {
			FullName string `json:"full_name"`
			Name     string `json:"name"`
			Archived bool   `json:"archived"`
			Fork     bool   `json:"fork"`
			CloneURL string `json:"clone_url"`
		}
		headers, err := modernizeGetJSON(ctx, "GitHub", endpoint, auth.header, auth.apiScheme, auth.apiHost, &page)
		if err != nil {
			return nil, nil, fmt.Errorf("GitHub organization %q: %w", options.githubOrg, err)
		}
		for _, item := range page {
			if item.Archived && !options.includeArchived {
				continue
			}
			if item.Fork && !options.includeForks {
				continue
			}
			label := item.FullName
			if label == "" {
				label = item.Name
			}
			if label == "" {
				return nil, nil, errors.New("GitHub API returned a repository without a name")
			}
			if err := validateModernizeAPIText(label, "repository name"); err != nil {
				return nil, nil, fmt.Errorf("GitHub API returned an invalid repository name: %w", err)
			}
			clone := item.CloneURL
			if clone == "" {
				clone = "https://github.com/" + label + ".git"
			}
			cloneURL, err := modernizeOrgCloneURL(clone, "GitHub", baseURL.Host, "")
			if err != nil {
				_, _ = fmt.Fprintf(a.io.Err, "trasloco: warning: GitHub repository %s skipped: %s\n", escapeModernizeText(modernizeRepoLabel(label)), escapeModernizeText(err.Error()))
				continue
			}
			repos = append(repos, modernizeRepo{label: modernizeRepoLabel(label), url: cloneURL})
			if len(repos) > options.maxRepos {
				break
			}
		}
		if len(repos) > options.maxRepos {
			_, _ = fmt.Fprintf(a.io.Err, "trasloco: warning: GitHub organization %s truncated at --max-repos=%d\n", escapeModernizeText(options.githubOrg), options.maxRepos)
			break
		}
		if endpoint, err = modernizeNextLink(headers, endpoint); err != nil {
			return nil, nil, fmt.Errorf("GitHub organization %q: %w", options.githubOrg, err)
		}
	}
	return finalizeModernizeOrgRepos(repos, options.maxRepos), auth, nil
}

func enumerateModernizeAzureRepos(ctx context.Context, a *app, options modernizeOptions) ([]modernizeRepo, *modernizeRepoAuth, error) {
	baseURL, err := url.Parse(strings.TrimRight(modernizeAzureDevOpsAPIBase, "/"))
	if err != nil || baseURL.Scheme == "" || baseURL.Host == "" {
		return nil, nil, errors.New("azure DevOps API base URL is invalid")
	}
	auth := &modernizeRepoAuth{scheme: baseURL.Scheme, host: baseURL.Host, apiScheme: baseURL.Scheme, apiHost: baseURL.Host}
	if token := modernizeEnvToken(a, "AZURE_DEVOPS_EXT_PAT"); token != "" {
		a.io.Redactor.Add(token)
		auth.secret = token
		auth.encoded = base64.StdEncoding.EncodeToString([]byte(":" + token))
		auth.header = "Basic " + auth.encoded
	}
	endpoint := baseURL.String() + "/" + url.PathEscape(options.adoOrg) + "/" + url.PathEscape(options.adoProject) +
		"/_apis/git/repositories?api-version=7.1"
	seen := make(map[string]bool)
	var repos []modernizeRepo
	pages := 0
	for endpoint != "" {
		pages++
		if pages > modernizeOrgRequestBudget {
			return nil, nil, fmt.Errorf("azure DevOps organization %q: request budget exceeded %d pages while collecting eligible repositories", options.adoOrg, modernizeOrgRequestBudget)
		}
		if pages > modernizeMaxOrgPages {
			return nil, nil, fmt.Errorf("azure DevOps organization %q: pagination exceeded %d pages", options.adoOrg, modernizeMaxOrgPages)
		}
		if seen[endpoint] {
			return nil, nil, fmt.Errorf("azure DevOps organization %q: API pagination loop", options.adoOrg)
		}
		seen[endpoint] = true
		var page struct {
			Value []struct {
				Name      string `json:"name"`
				RemoteURL string `json:"remoteUrl"`
			} `json:"value"`
		}
		headers, err := modernizeGetJSON(ctx, "Azure DevOps", endpoint, auth.header, auth.apiScheme, auth.apiHost, &page)
		if err != nil {
			return nil, nil, fmt.Errorf("azure DevOps project %q in organization %q: %w", options.adoProject, options.adoOrg, err)
		}
		for _, item := range page.Value {
			if err := validateModernizeAPIText(item.Name, "repository name"); err != nil {
				return nil, nil, fmt.Errorf("azure DevOps API returned an invalid repository name: %w", err)
			}
			name := strings.TrimSpace(item.Name)
			if name == "" {
				return nil, nil, errors.New("azure DevOps API returned a repository without a name")
			}
			label := options.adoOrg + "/" + options.adoProject + "/" + name
			clone := item.RemoteURL
			if clone == "" {
				clone = baseURL.String() + "/" + url.PathEscape(options.adoOrg) + "/" + url.PathEscape(options.adoProject) +
					"/_git/" + url.PathEscape(name)
			}
			cloneURL, err := modernizeOrgCloneURL(clone, "Azure DevOps", baseURL.Host, options.adoOrg)
			if err != nil {
				_, _ = fmt.Fprintf(a.io.Err, "trasloco: warning: Azure DevOps repository %s skipped: %s\n", escapeModernizeText(modernizeRepoLabel(label)), escapeModernizeText(err.Error()))
				continue
			}
			repos = append(repos, modernizeRepo{label: modernizeRepoLabel(label), url: cloneURL})
			if len(repos) > options.maxRepos {
				break
			}
		}
		if len(repos) > options.maxRepos {
			_, _ = fmt.Fprintf(a.io.Err, "trasloco: warning: Azure DevOps organization %s truncated at --max-repos=%d\n", escapeModernizeText(options.adoOrg), options.maxRepos)
			break
		}
		token := headers.Get("x-ms-continuationtoken")
		if token == "" {
			endpoint = ""
			continue
		}
		next, err := url.Parse(endpoint)
		if err != nil {
			return nil, nil, fmt.Errorf("azure DevOps API pagination: %w", err)
		}
		query := next.Query()
		query.Set("continuationToken", token)
		next.RawQuery = query.Encode()
		endpoint = next.String()
	}
	return finalizeModernizeOrgRepos(repos, options.maxRepos), auth, nil
}

func modernizeOrgCloneURL(raw, provider, apiHost, adoOrg string) (string, error) {
	clone, err := modernizeRepoCloneURL(raw)
	if err != nil {
		return "", err
	}
	injectedHost := (provider == "GitHub" && apiHost != "api.github.com") || (provider == "Azure DevOps" && apiHost != "dev.azure.com")
	parsed, err := url.Parse(clone)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		if injectedHost && parsed.Host == "" && !strings.Contains(raw, "://") {
			return clone, nil
		}
		return "", errors.New("clone URL must be an HTTPS URL without userinfo")
	}
	if net.ParseIP(parsed.Hostname()) != nil && parsed.Host != apiHost {
		return "", errors.New("clone URL host must not be an IP literal")
	}
	if injectedHost {
		if parsed.Host != apiHost {
			return "", errors.New("clone URL host does not match the API host")
		}
		return clone, nil
	}
	host := strings.ToLower(parsed.Hostname())
	allowed := provider == "GitHub" && host == "github.com"
	if provider == "Azure DevOps" {
		allowed = host == "dev.azure.com" || host == strings.ToLower(adoOrg)+".visualstudio.com"
	}
	if !allowed || parsed.Port() != "" {
		return "", errors.New("clone URL host is not an allowed provider host")
	}
	return clone, nil
}

func finalizeModernizeOrgRepos(repos []modernizeRepo, maxRepos int) []modernizeRepo {
	sort.Slice(repos, func(i, j int) bool {
		if repos[i].label != repos[j].label {
			return repos[i].label < repos[j].label
		}
		return repos[i].url < repos[j].url
	})
	out := make([]modernizeRepo, 0, len(repos))
	seen := make(map[string]bool, len(repos))
	for _, repo := range repos {
		key := repo.label + "\x00" + repo.url
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, repo)
	}
	if maxRepos > 0 && len(out) > maxRepos {
		out = out[:maxRepos]
	}
	return out
}

func modernizeNextLink(headers http.Header, current string) (string, error) {
	for _, part := range strings.Split(headers.Get("Link"), ",") {
		if !strings.Contains(part, `rel="next"`) {
			continue
		}
		start := strings.IndexByte(part, '<')
		end := strings.IndexByte(part, '>')
		if start < 0 || end <= start {
			continue
		}
		base, err := url.Parse(current)
		if err != nil {
			return "", err
		}
		ref, err := url.Parse(strings.TrimSpace(part[start+1 : end]))
		if err != nil {
			return "", err
		}
		next := base.ResolveReference(ref)
		if next.Scheme != base.Scheme || next.Host != base.Host {
			return "", errors.New("API pagination link targets an unexpected host")
		}
		return next.String(), nil
	}
	return "", nil
}

func modernizeGetJSON(ctx context.Context, provider, endpoint, authorization, expectedScheme, expectedHost string, out any) (http.Header, error) {
	requestCtx, cancel := context.WithTimeout(ctx, modernizeAPITimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("%s API request could not be created", provider)
	}
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Scheme != expectedScheme || parsed.Host != expectedHost {
		return nil, fmt.Errorf("%s API request targets an unexpected host", provider)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "trasloco")
	if provider == "GitHub" {
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	}
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	resp, err := modernizeHTTPClient.Do(req) //nolint:gosec // endpoint is a fixed API base or validated pagination link.
	if err != nil {
		return nil, fmt.Errorf("%s API request failed: %w", provider, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.Header, modernizeAPIStatusError(provider, resp.StatusCode)
	}
	limited := &io.LimitedReader{R: resp.Body, N: modernizeAPIResponseLimit + 1}
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, fmt.Errorf("%s API response could not be read", provider)
	}
	if int64(len(data)) > modernizeAPIResponseLimit {
		return nil, fmt.Errorf("%s API response exceeds %d bytes", provider, modernizeAPIResponseLimit)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return nil, fmt.Errorf("%s API returned invalid JSON", provider)
	}
	return resp.Header, nil
}

func modernizeAPIStatusError(provider string, status int) error {
	hint := "check AZURE_DEVOPS_EXT_PAT"
	if provider == "GitHub" {
		hint = "check GH_TOKEN or GITHUB_TOKEN"
	}
	var message string
	switch status {
	case http.StatusUnauthorized:
		message = fmt.Sprintf("%s API authentication failed (HTTP 401); %s", provider, hint)
	case http.StatusForbidden:
		message = fmt.Sprintf("%s API access denied or rate limit exceeded (HTTP 403); %s", provider, hint)
	case http.StatusTooManyRequests:
		message = fmt.Sprintf("%s API rate limit exceeded (HTTP 429); %s", provider, hint)
	case http.StatusNotFound:
		message = fmt.Sprintf("%s API resource not found (HTTP 404)", provider)
	default:
		if detail := http.StatusText(status); detail != "" {
			message = fmt.Sprintf("%s API returned HTTP %d (%s)", provider, status, detail)
		} else {
			message = fmt.Sprintf("%s API returned HTTP %d", provider, status)
		}
	}
	return &modernizeAPIError{provider: provider, status: status, message: message}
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
		label := modernizeRepoLabel(line)
		key := label + "\x00" + cloneURL
		if seen[key] {
			continue
		}
		seen[key] = true
		repos = append(repos, modernizeRepo{label: label, url: cloneURL})
	}
	return repos, nil
}

// modernizeRepoLabel is the repository spec with userinfo stripped, so a
// credential can never reach a report path, warning or error.
func modernizeRepoLabel(line string) string {
	return repoUserInfo.ReplaceAllString(line, "")
}

// modernizeRepoCloneURL accepts only https, ssh, scp-like user@host:path, local
// filesystem paths and GitHub owner/repo shorthand. Lines starting with '-' are
// refused so a value can never be read as a git option, even though callers also
// pass '--'. Queries, fragments and transport helpers are refused because they
// can carry credentials or run programs.
func modernizeRepoCloneURL(line string) (string, error) {
	if strings.HasPrefix(line, "-") {
		return "", errors.New("repository must not start with '-'")
	}
	for _, r := range line {
		if r < 0x20 || r == 0x7f {
			return "", errors.New("repository contains control characters")
		}
	}
	if strings.Contains(line, "::") {
		return "", errors.New("repository must not use a transport helper")
	}
	lower := strings.ToLower(line)
	if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "ssh://") {
		parsed, err := url.Parse(line)
		if err != nil {
			return "", errors.New("invalid repository URL")
		}
		if parsed.Host == "" {
			return "", errors.New("repository URL needs a host")
		}
		if parsed.RawQuery != "" || parsed.Fragment != "" {
			return "", errors.New("repository URL must not contain a query or fragment")
		}
		if parsed.User != nil {
			if strings.HasPrefix(lower, "https://") {
				return "", errors.New("https repository URL must not contain userinfo")
			}
			if _, hasPassword := parsed.User.Password(); hasPassword {
				return "", errors.New("ssh repository URL must not contain a password")
			}
		}
		return line, nil
	}
	if strings.Contains(line, "://") {
		return "", errors.New("unsupported URL scheme")
	}
	if !repoWindowsPath.MatchString(line) && !strings.HasPrefix(line, "/") && !strings.HasPrefix(line, "\\") && !strings.HasPrefix(line, ".") {
		if at := strings.IndexByte(line, '@'); at > 0 && strings.ContainsRune(line[:at], ':') {
			return "", errors.New("repository must not contain a password")
		}
	}
	if repoSCPLike.MatchString(line) {
		if strings.ContainsAny(line, "?#") {
			return "", errors.New("repository must not contain a query or fragment")
		}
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
	return "", errors.New("unsupported repository reference")
}

func cloneModernizeRepo(ctx context.Context, cloneURL, dest, hooks string, auth *modernizeRepoAuth) error {
	args := []string{
		"-c", "credential.helper=",
		"-c", "protocol.allow=never",
		"-c", "protocol.https.allow=always",
		"-c", "protocol.ssh.allow=always",
	}
	if repoUsesFileProtocol(cloneURL) {
		args = append(args, "-c", "protocol.file.allow=always")
	}
	args = append(args,
		"-c", "core.hooksPath="+hooks,
		"-c", "submodule.recurse=false",
		"-c", "filter.lfs.smudge=",
		"-c", "filter.lfs.process=",
		"clone", "--no-checkout", "--depth", "1", "--no-tags", "--single-branch",
		"--no-recurse-submodules", "--quiet", "--", cloneURL, dest,
	)
	cmd := exec.CommandContext(ctx, "git", args...) //nolint:gosec // fixed git binary, validated arguments, no shell.
	cmd.Env = modernizeCloneEnv(cloneURL, auth)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		message := sanitizeGitError(stderr.String(), err)
		return errors.New(redactModernizeSecret(message, auth))
	}
	return materializeModernizeYAML(ctx, dest)
}

// modernizeCloneEnv passes organization auth to git only through the process
// environment, scoped to the expected HTTPS host. The token never enters a
// clone URL or a config file.
func modernizeCloneEnv(cloneURL string, auth *modernizeRepoAuth) []string {
	env := make([]string, 0, len(os.Environ())+2)
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if name == "GH_TOKEN" || name == "GITHUB_TOKEN" || name == "AZURE_DEVOPS_EXT_PAT" ||
			strings.HasPrefix(name, "GIT_ASKPASS") || strings.HasPrefix(name, "SSH_ASKPASS") ||
			strings.HasPrefix(name, "GIT_TRACE") || strings.HasPrefix(name, "GIT_CONFIG_") {
			continue
		}
		env = append(env, entry)
	}
	env = append(env, "GIT_TERMINAL_PROMPT=0", "GIT_LFS_SKIP_SMUDGE=1")
	if auth == nil || auth.header == "" || auth.host == "" || auth.scheme == "" {
		return env
	}
	if !strings.HasPrefix(strings.ToLower(cloneURL), auth.scheme+"://") {
		return env
	}
	parsed, err := url.Parse(cloneURL)
	if err != nil || !strings.EqualFold(parsed.Host, auth.host) {
		return env
	}
	key := "http." + auth.scheme + "://" + auth.host + "/.extraheader"
	return append(env,
		"GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0="+key,
		"GIT_CONFIG_VALUE_0=Authorization: "+auth.header,
	)
}

func redactModernizeSecret(text string, auth *modernizeRepoAuth) string {
	if auth == nil {
		return text
	}
	for _, secret := range []string{auth.secret, auth.encoded} {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "[REDACTED]")
		}
	}
	return text
}

// repoUsesFileProtocol reports whether cloneURL is a local path, which git
// clones over its file transport.
func repoUsesFileProtocol(cloneURL string) bool {
	lower := strings.ToLower(cloneURL)
	if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "ssh://") {
		return false
	}
	return !repoSCPLike.MatchString(cloneURL)
}

// materializeModernizeYAML writes only regular *.yml/*.yaml blobs from HEAD into
// dest. Reading blobs directly runs no checkout filters and creates no symlinks,
// and the per-file cap matches the scanner's input limit. Unsafe tree names,
// case-insensitive collisions and the per-repository budgets fail the clone.
func materializeModernizeYAML(ctx context.Context, dest string) error {
	seen := make(map[string]struct{})
	budget := modernizeYAMLBudget{}
	return streamModernizeGit(ctx, dest, modernizeMaxTreeBytes, func(record []byte) error {
		meta, name, ok := strings.Cut(string(record), "\t")
		if !ok {
			return nil
		}
		fields := strings.Fields(meta)
		if len(fields) != 4 || fields[1] != "blob" || (fields[0] != "100644" && fields[0] != "100755") {
			return nil
		}
		if !pipelineExtension(name) {
			return nil
		}
		size, sizeOK := modernizeBlobSize(fields[3])
		if !sizeOK || size > yamlx.DefaultSizeLimit {
			return nil
		}
		clean, pathErr := modernizeTreePath(seen, name)
		if pathErr != nil {
			return pathErr
		}
		if budgetErr := budget.admit(size); budgetErr != nil {
			return budgetErr
		}
		data, err := runModernizeGit(ctx, dest, "cat-file", "blob", fields[2])
		if err != nil {
			return err
		}
		if int64(len(data)) > yamlx.DefaultSizeLimit {
			return nil
		}
		target := filepath.Join(dest, clean)
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return fmt.Errorf("write YAML from clone: %w", err)
		}
		if err := os.WriteFile(target, data, 0o644); err != nil { //nolint:gosec // validated relative path inside the temporary clone.
			return fmt.Errorf("write YAML from clone: %w", err)
		}
		return nil
	}, "ls-tree", "-r", "-l", "-z", "HEAD")
}

// modernizeBlobSize parses the size column of one ls-tree record.
func modernizeBlobSize(text string) (int64, bool) {
	size, err := strconv.ParseInt(text, 10, 64)
	if err != nil || size < 0 {
		return 0, false
	}
	return size, true
}

// modernizeTreePath validates every component of one tree entry name and
// returns the relative path to write under the clone. seen registers the target
// case-insensitively so two entries cannot overwrite one file.
func modernizeTreePath(seen map[string]struct{}, name string) (string, error) {
	if name == "" {
		return "", errors.New("tree entry has an empty path")
	}
	for _, r := range name {
		if !modernizeTextRuneAllowed(r) {
			return "", fmt.Errorf("unsafe tree entry %q", escapeModernizeText(name))
		}
	}
	for _, component := range strings.Split(name, "/") {
		if component == "" || component == "." || component == ".." {
			return "", fmt.Errorf("unsafe tree entry %q", name)
		}
		if strings.EqualFold(component, ".git") {
			return "", fmt.Errorf("unsafe tree entry %q", name)
		}
		if strings.ContainsAny(component, `\:`) {
			return "", fmt.Errorf("unsafe tree entry %q", name)
		}
		if strings.HasSuffix(component, ".") || strings.HasSuffix(component, " ") {
			return "", fmt.Errorf("unsafe tree entry %q", name)
		}
		if modernizeReservedName(component) {
			return "", fmt.Errorf("unsafe tree entry %q", name)
		}
	}
	clean := filepath.Clean(filepath.FromSlash(name))
	if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("unsafe tree entry %q", name)
	}
	key := strings.ToLower(filepath.ToSlash(clean))
	if _, duplicate := seen[key]; duplicate {
		return "", fmt.Errorf("tree entry %q collides with another entry", name)
	}
	seen[key] = struct{}{}
	return clean, nil
}

// modernizeReservedName reports whether a path component names a Windows
// device, including the "CON.txt" form Windows still treats as reserved.
func modernizeReservedName(component string) bool {
	stem := component
	if index := strings.IndexByte(stem, '.'); index >= 0 {
		stem = stem[:index]
	}
	switch strings.ToUpper(stem) {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	}
	return false
}

// modernizeYAMLBudget caps the YAML entries and materialised bytes of one
// repository so a hostile tree cannot fill the temporary directory.
type modernizeYAMLBudget struct {
	entries int
	bytes   int64
}

func (b *modernizeYAMLBudget) admit(size int64) error {
	b.entries++
	if b.entries > modernizeMaxYAMLEntries {
		return fmt.Errorf("repository has more than %d YAML entries", modernizeMaxYAMLEntries)
	}
	b.bytes += size
	if b.bytes > modernizeMaxYAMLBytes {
		return fmt.Errorf("repository YAML exceeds %d bytes", int64(modernizeMaxYAMLBytes))
	}
	return nil
}

// streamModernizeGit runs git and hands each NUL-terminated record to handle,
// rejecting output larger than limit instead of buffering it all.
func streamModernizeGit(ctx context.Context, dir string, limit int64, handle func([]byte) error, args ...string) error {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...) //nolint:gosec // fixed git binary, fixed subcommands, no shell.
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_LFS_SKIP_SMUDGE=1")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("list repository tree: %w", err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return errors.New(sanitizeGitError(stderr.String(), err))
	}
	reader := bufio.NewReader(&io.LimitedReader{R: stdout, N: limit + 1})
	var total int64
	var handleErr error
	for handleErr == nil {
		record, readErr := reader.ReadBytes(0)
		if len(record) > 0 {
			total += int64(len(record))
			if total > limit {
				handleErr = fmt.Errorf("git listing exceeds %d bytes", limit)
				break
			}
			handleErr = handle(bytes.TrimSuffix(record, []byte{0}))
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			handleErr = readErr
		}
	}
	if handleErr != nil {
		_ = cmd.Process.Kill()
	}
	if waitErr := cmd.Wait(); handleErr == nil && waitErr != nil {
		handleErr = errors.New(sanitizeGitError(stderr.String(), waitErr))
	}
	return handleErr
}

func runModernizeGit(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...) //nolint:gosec // fixed git binary, fixed subcommands, no shell.
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_LFS_SKIP_SMUDGE=1")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, errors.New(sanitizeGitError(stderr.String(), err))
	}
	return stdout.Bytes(), nil
}

// removeModernizeTemp clears git's read-only object files before deleting the
// tree, which Windows refuses otherwise.
func removeModernizeTemp(base string) error {
	_ = filepath.WalkDir(base, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			_ = os.Chmod(path, 0o600) //nolint:gosec // path comes from walking our own temporary tree.
		}
		return nil
	})
	return os.RemoveAll(base)
}

func sanitizeGitError(stderr string, err error) string {
	text := repoUserInfo.ReplaceAllString(stderr, "")
	line := ""
	for _, candidate := range strings.Split(text, "\n") {
		if candidate = strings.TrimSpace(candidate); candidate != "" {
			line = candidate
		}
	}
	if line == "" {
		line = repoUserInfo.ReplaceAllString(err.Error(), "")
	}
	return "git failed: " + line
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
