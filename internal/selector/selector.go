// Package selector parses and evaluates source selectors against an inventory.
// It is deliberately independent of CLI and network concerns.
package selector

import (
	"bufio"
	"errors"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/HarnageaGabriel/trasloco/internal/diag"
	"golang.org/x/text/unicode/norm"
)

const (
	maxFileBytes = 4 << 20
	maxFileLines = 100000
)

// Pipeline is a discoverable pipeline in a repository.
type Pipeline struct{ ID, Name string }

// Repository is the authorized source inventory entry used for matching.
// Organization is the owner for GitHub/GHES and the organization for ADO.
type Repository struct {
	Platform, Host, Organization, Project, Name, ID string
	Pipelines                                       []Pipeline
}

// Endpoint identifies the configured source endpoint. Aliases are additional
// ADO organization names that resolve to Organization.
type Endpoint struct {
	Platform     string
	URL          string
	Organization string
	Aliases      []string
}

// Selector is one parsed selector. ID is its one-based occurrence number.
type Selector struct {
	ID                                                              int
	Original                                                        string
	Exclude                                                         bool
	Platform, Host, Organization, Project, Repository, RepositoryID string
	Pipeline, PipelineID                                            string
}

// Unit is one selected repository context, optionally narrowed to a pipeline.
type Unit struct {
	Repository    Repository
	Pipeline      *Pipeline
	SelectorIDs   []int
	SelectorTexts []string
}

// Result is deterministic regardless of inventory or selector order.
type Result struct {
	Units       []Unit
	Diagnostics []diag.Diagnostic
}

// Resolve reads selection files, parses all entries, and evaluates them.
// Files are concatenated after entries; their order only affects provenance.
func Resolve(entries, files []string, inventory []Repository, endpoints ...Endpoint) (Result, error) {
	all := append([]string(nil), entries...)
	for _, path := range files {
		loaded, err := readFile(path)
		if err != nil {
			return Result{}, diagnosticError("TRL-SEL-0007", fmt.Sprintf("selection file %q: %v", path, err))
		}
		all = append(all, loaded...)
	}
	selectors := make([]Selector, 0, len(all))
	for i, entry := range all {
		selector, err := Parse(entry)
		if err != nil {
			return Result{}, err
		}
		selector.ID = i + 1
		selector.Original = entry
		selectors = append(selectors, selector)
	}
	// The default port depends on the endpoint scheme, so every GHES host is normalized against it.
	scheme := ""
	if len(endpoints) > 0 {
		if parsed, err := url.Parse(endpoints[0].URL); err == nil {
			scheme = parsed.Scheme
		}
	}
	for i := range selectors {
		if selectors[i].Platform == "ghes" {
			selectors[i].Host = effectiveHost(selectors[i].Host, scheme)
		}
	}
	normalizedInventory := append([]Repository(nil), inventory...)
	for i := range normalizedInventory {
		if normalizedInventory[i].Platform == "ghes" {
			normalizedInventory[i].Host = effectiveHost(normalizedInventory[i].Host, scheme)
		}
	}
	if len(endpoints) > 0 {
		for i, selector := range selectors {
			if !contained(selector, endpoints[0]) {
				return Result{}, diagnosticError("TRL-SEL-0008", fmt.Sprintf("selector %q is outside the configured source endpoint", render(selector)))
			}
			if selector.Platform == "ado" && !same(selector.Organization, endpoints[0].Organization, false) {
				selector.Organization = endpoints[0].Organization
				selectors[i] = selector
			}
		}
	}
	if !hasInclude(selectors) {
		return Result{}, diagnosticError("TRL-SEL-0004", "selection has no include entries")
	}

	selected := make(map[string]Unit)
	excluded := make(map[string]bool)
	excludedUnits := make(map[string]bool)
	positiveRepos := make(map[string][]int)
	positiveRepoTexts := make(map[string][]string)
	var diagnostics []diag.Diagnostic
	for _, selector := range selectors {
		matches := match(selector, normalizedInventory)
		if len(matches) == 0 {
			if selector.Exclude {
				continue
			}
			code := "TRL-SEL-0003"
			repositories := repositoryMatches(selector, normalizedInventory)
			if len(repositories) == 0 && selector.RepositoryID != "" {
				code = "TRL-SEL-0005"
			} else if len(repositories) > 0 && selector.PipelineID != "" {
				found := false
				for _, repository := range repositories {
					for _, pipeline := range repository.Pipelines {
						if pipeline.ID == selector.PipelineID {
							found = true
							break
						}
					}
					if found {
						break
					}
				}
				if !found {
					code = "TRL-SEL-0005"
				}
			}
			d, err := diag.New(code, diag.WithMessage(fmt.Sprintf("selector %q matched nothing", render(selector))))
			if err != nil {
				return Result{}, err
			}
			diagnostics = append(diagnostics, d)
			continue
		}
		for _, unit := range matches {
			key := unitKey(unit)
			if selector.Exclude {
				if selector.PipelineID == "" && selector.Pipeline == "" {
					excluded[repoKey(unit.Repository)] = true
				} else {
					excludedUnits[key] = true
				}
				continue
			}
			if selector.Pipeline == "" {
				rkey := repoKey(unit.Repository)
				if !containsInt(positiveRepos[rkey], selector.ID) {
					positiveRepos[rkey] = append(positiveRepos[rkey], selector.ID)
					positiveRepoTexts[rkey] = append(positiveRepoTexts[rkey], selector.Original)
				}
			}
			if existing, ok := selected[key]; ok {
				existing.SelectorIDs = append(existing.SelectorIDs, selector.ID)
				existing.SelectorTexts = append(existing.SelectorTexts, selector.Original)
				selected[key] = existing
			} else {
				unit.SelectorIDs = []int{selector.ID}
				unit.SelectorTexts = []string{selector.Original}
				selected[key] = unit
			}
		}
	}
	for key, unit := range selected {
		if excluded[repoKey(unit.Repository)] || excludedUnits[key] {
			delete(selected, key)
		}
	}
	for rkey, ids := range positiveRepos {
		if excluded[rkey] {
			continue
		}
		found := false
		for key := range selected {
			if strings.HasPrefix(key, rkey+"\x00") {
				found = true
				break
			}
		}
		if !found {
			for _, repository := range normalizedInventory {
				if repoKey(repository) == rkey {
					selected[rkey+"\x00"] = Unit{Repository: repository, SelectorIDs: ids, SelectorTexts: positiveRepoTexts[rkey]}
					break
				}
			}
		}
	}
	result := Result{Diagnostics: diagnostics}
	for _, unit := range selected {
		result.Units = append(result.Units, unit)
	}
	sort.Slice(result.Units, func(i, j int) bool {
		a, b := result.Units[i], result.Units[j]
		ak, bk := canonical(a), canonical(b)
		if ak != bk {
			return ak < bk
		}
		ark, brk := repositoryID(a.Repository), repositoryID(b.Repository)
		if ark != brk {
			return ark < brk
		}
		return pipelineID(a) < pipelineID(b)
	})
	return result, nil
}

// Parse parses one selector according to docs/spec/selectors.md.
func Parse(input string) (Selector, error) {
	if input == "" || !utf8.ValidString(input) {
		return Selector{}, diagnosticError("TRL-SEL-0001", "invalid selector")
	}
	s := input
	selector := Selector{}
	if s[0] == '!' {
		selector.Exclude, s = true, s[1:]
	}
	s = uppercasePercentEscapes(s)
	if s == "" || strings.ContainsAny(s, " \t\r\n?@") {
		return Selector{}, diagnosticError("TRL-SEL-0001", "invalid selector")
	}
	if strings.HasPrefix(s, "kind:") {
		return Selector{}, diagnosticError("TRL-SEL-0001", "unsupported reserved selector prefix")
	}
	if strings.HasPrefix(s, `\#`) {
		return Selector{}, diagnosticError("TRL-SEL-0001", "invalid comment escape")
	}
	hash := strings.IndexByte(s, '#')
	if hash >= 0 {
		if strings.IndexByte(s[hash+1:], '#') >= 0 || hash == len(s)-1 {
			return Selector{}, diagnosticError("TRL-SEL-0001", "invalid pipeline selector")
		}
		selector.Pipeline = s[hash+1:]
		s = s[:hash]
	}
	sep := strings.Index(s, "://")
	if sep <= 0 {
		return Selector{}, diagnosticError("TRL-SEL-0002", "unknown platform scheme")
	}
	selector.Platform = s[:sep]
	if selector.Platform != "ado" && selector.Platform != "github" && selector.Platform != "ghes" {
		return Selector{}, diagnosticError("TRL-SEL-0002", "unknown platform scheme")
	}
	parts := strings.Split(s[sep+3:], "/")
	want := 2
	if selector.Platform != "github" {
		want = 3
	}
	if len(parts) != want {
		return Selector{}, diagnosticError("TRL-SEL-0001", "invalid selector segments")
	}
	if selector.Platform == "ghes" {
		selector.Host = canonicalGHESHost(parts[0])
		parts = parts[1:]
	}
	selector.Organization = parts[0]
	if selector.Platform == "ado" {
		selector.Project, selector.Repository = parts[1], parts[2]
	} else {
		selector.Repository = parts[1]
	}
	partsToValidate := []struct {
		value           string
		host            bool
		stableIDAllowed bool
	}{{selector.Organization, false, false}, {selector.Repository, false, true}, {selector.Pipeline, false, true}}
	if selector.Pipeline == "" {
		partsToValidate = partsToValidate[:2]
	}
	if selector.Platform == "ado" {
		partsToValidate = append(partsToValidate, struct {
			value           string
			host            bool
			stableIDAllowed bool
		}{selector.Project, false, false})
	}
	if selector.Platform == "ghes" {
		partsToValidate = append(partsToValidate, struct {
			value           string
			host            bool
			stableIDAllowed bool
		}{selector.Host, true, false})
	}
	for _, part := range partsToValidate {
		value := part.value
		if err := validatePart(value, part.host, part.stableIDAllowed); err != nil {
			return Selector{}, err
		}
	}
	selector.RepositoryID = stableID(selector.Repository)
	if selector.Pipeline != "" {
		selector.PipelineID = stableID(selector.Pipeline)
	}
	return selector, nil
}

func validatePart(value string, host, stableIDAllowed bool) error {
	if value == "" {
		return diagnosticError("TRL-SEL-0001", "empty selector segment")
	}
	if strings.HasPrefix(value, "kind:") {
		return diagnosticError("TRL-SEL-0001", "unsupported reserved selector prefix")
	}
	if strings.HasPrefix(value, "id:") {
		if !stableIDAllowed {
			return diagnosticError("TRL-SEL-0001", "stable ID is not allowed here")
		}
		if strings.ContainsAny(value, "*") || len(value) == 3 {
			return diagnosticError("TRL-SEL-0001", "invalid stable ID")
		}
		return validateEncoded(value[3:], false)
	}
	if host && strings.ContainsAny(value, "*") {
		return diagnosticError("TRL-SEL-0001", "host cannot contain globs")
	}
	if err := validateEncoded(value, host); err != nil {
		return err
	}
	// Names must be UTF-8; stable IDs are opaque bytes and skip this check.
	if decoded, err := url.PathUnescape(value); err != nil || !utf8.ValidString(decoded) {
		return diagnosticError("TRL-SEL-0001", "percent escapes must decode to UTF-8")
	}
	return nil
}

func validateEncoded(value string, host bool) error {
	for i := 0; i < len(value); {
		if value[i] == '%' {
			if host {
				return diagnosticError("TRL-SEL-0001", "percent escapes are not valid in a host")
			}
			if i+2 >= len(value) || !isHex(value[i+1]) || !isHex(value[i+2]) {
				return diagnosticError("TRL-SEL-0001", "malformed percent escape")
			}
			i += 3
			continue
		}
		if value[i] >= utf8.RuneSelf {
			return diagnosticError("TRL-SEL-0001", "non-ASCII selector text must be encoded")
		}
		b := value[i]
		if b == '*' {
			if strings.Contains(value[i+1:], "**") && !strings.HasPrefix(value[i:], "**") {
				return diagnosticError("TRL-SEL-0001", "invalid glob")
			}
			i++
			continue
		}
		if b == ':' && host {
			i++
			continue
		}
		if !isUnreserved(b) {
			return diagnosticError("TRL-SEL-0001", "invalid selector character")
		}
		i++
	}
	if strings.Contains(value, "**") && value != "**" {
		return diagnosticError("TRL-SEL-0001", "invalid glob")
	}
	return nil
}

func stableID(value string) string {
	if strings.HasPrefix(value, "id:") {
		return decodeID(value[3:])
	}
	return ""
}

func decode(value string) string {
	decoded, _ := url.PathUnescape(value)
	return norm.NFC.String(decoded)
}

func decodeID(value string) string {
	decoded, _ := url.PathUnescape(value)
	return decoded
}

func isUnreserved(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || strings.ContainsRune("-._~", rune(b))
}

func isHex(b byte) bool { return b >= '0' && b <= '9' || b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F' }

func uppercasePercentEscapes(value string) string {
	bytes := []byte(value)
	for i := 0; i+2 < len(bytes); i++ {
		if bytes[i] == '%' {
			if bytes[i+1] >= 'a' && bytes[i+1] <= 'f' {
				bytes[i+1] -= 'a' - 'A'
			}
			if bytes[i+2] >= 'a' && bytes[i+2] <= 'f' {
				bytes[i+2] -= 'a' - 'A'
			}
			i += 2
		}
	}
	return string(bytes)
}

func diagnosticError(code, message string) error {
	d, err := diag.New(code, diag.WithMessage(message))
	if err != nil {
		return err
	}
	return &diag.Error{Finding: d}
}

func readFile(path string) ([]string, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- the caller explicitly supplies selection files.
	if err != nil || len(data) > maxFileBytes {
		return nil, errors.New("unreadable or exceeds 4 MiB")
	}
	if !utf8.Valid(data) {
		return nil, errors.New("not valid UTF-8")
	}
	for i, b := range data {
		if b == '\r' && (i+1 == len(data) || data[i+1] != '\n') {
			return nil, errors.New("lone carriage return is not a line separator")
		}
	}
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	scanner.Buffer(make([]byte, 4096), maxFileBytes+1)
	var lines []string
	physicalLines := 0
	for scanner.Scan() {
		physicalLines++
		if physicalLines > maxFileLines {
			return nil, errors.New("exceeds 100000 physical lines")
		}
		line := strings.Trim(scanner.Text(), " \t\r\n\v\f")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		lines = append(lines, line)
	}
	return lines, scanner.Err()
}

func hasInclude(values []Selector) bool {
	for _, value := range values {
		if !value.Exclude {
			return true
		}
	}
	return false
}

func containsInt(values []int, want int) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
func repositoryID(r Repository) string { return r.Platform + "\x00" + r.Host + "\x00" + r.ID }
func repoKey(r Repository) string      { return repositoryID(r) }

func unitKey(u Unit) string {
	pipeline := ""
	if u.Pipeline != nil {
		pipeline = u.Pipeline.ID
	}
	return repoKey(u.Repository) + "\x00" + pipeline
}

func pipelineID(u Unit) string {
	if u.Pipeline == nil {
		return ""
	}
	return u.Pipeline.ID
}

func render(s Selector) string {
	value := ""
	if s.Exclude {
		value = "!"
	}
	value += s.Platform + "://"
	if s.Platform == "ghes" {
		value += s.Host + "/"
	}
	value += s.Organization + "/"
	if s.Platform == "ado" {
		value += s.Project + "/"
	}
	value += s.Repository
	if s.Pipeline != "" {
		value += "#" + s.Pipeline
	}
	return value
}

func canonical(u Unit) string {
	r := u.Repository
	host := ""
	if r.Platform == "ghes" {
		host = encodeSegment(r.Host, true) + "/"
	}
	value := r.Platform + "://" + host + encodeSegment(r.Organization, false) + "/"
	if r.Platform == "ado" {
		value += encodeSegment(r.Project, false) + "/"
	}
	value += encodeSegment(r.Name, false)
	if u.Pipeline != nil {
		value += "#" + encodeSegment(u.Pipeline.Name, false)
	}
	return value
}

func encodeSegment(value string, host bool) string {
	const hex = "0123456789ABCDEF"
	var encoded strings.Builder
	for i := 0; i < len(value); i++ {
		b := value[i]
		if isUnreserved(b) || host && b == ':' {
			encoded.WriteByte(b)
			continue
		}
		encoded.WriteByte('%')
		encoded.WriteByte(hex[b>>4])
		encoded.WriteByte(hex[b&0x0F])
	}
	return encoded.String()
}

func match(s Selector, inventory []Repository) []Unit {
	var result []Unit
	for _, r := range inventory {
		if !matchesRepository(s, r) {
			continue
		}
		if s.RepositoryID != "" && s.RepositoryID != r.ID {
			continue
		}
		if s.Pipeline == "" {
			for i := range r.Pipelines {
				p := r.Pipelines[i]
				result = append(result, Unit{Repository: r, Pipeline: &p})
			}
			if len(r.Pipelines) == 0 {
				result = append(result, Unit{Repository: r})
			}
			continue
		}
		for i := range r.Pipelines {
			p := r.Pipelines[i]
			if (s.PipelineID != "" && p.ID == s.PipelineID) || (s.PipelineID == "" && glob(s.Pipeline, p.Name, p.ID, r.Platform == "ado")) {
				result = append(result, Unit{Repository: r, Pipeline: &p})
			}
		}
	}
	return result
}

func repositoryMatches(s Selector, inventory []Repository) []Repository {
	var result []Repository
	for _, r := range inventory {
		if matchesRepository(s, r) {
			result = append(result, r)
		}
	}
	return result
}

func matchesRepository(s Selector, r Repository) bool {
	return r.Platform == s.Platform && same(r.Host, s.Host, r.Platform == "ghes") && glob(s.Organization, r.Organization, "", r.Platform == "ado") && (s.Platform != "ado" || glob(s.Project, r.Project, "", true)) && glob(s.Repository, r.Name, r.ID, r.Platform == "ado") && (s.RepositoryID == "" || s.RepositoryID == r.ID)
}

func same(a, b string, ascii bool) bool {
	if ascii {
		return asciiEqualFold(a, b)
	}
	return strings.EqualFold(a, b)
}

func glob(pattern, name, id string, ado bool) bool {
	if strings.HasPrefix(pattern, "id:") {
		return decodeID(pattern[3:]) == id
	}
	parts := make([]string, 0, strings.Count(pattern, "*")+1)
	for _, part := range strings.Split(pattern, "*") {
		parts = append(parts, decode(part))
	}
	n := norm.NFC.String(name)
	fold := asciiLower
	if ado {
		fold = simpleFold
	}
	for i := range parts {
		parts[i] = fold(norm.NFC.String(parts[i]))
	}
	n = fold(n)
	if len(parts) == 1 {
		return parts[0] == n
	}
	prefix, suffix := parts[0], parts[len(parts)-1]
	if len(n) < len(prefix)+len(suffix) || !strings.HasPrefix(n, prefix) || !strings.HasSuffix(n, suffix) {
		return false
	}
	// The middle literals must fit between the prefix and the suffix without overlapping either.
	rest := n[len(prefix) : len(n)-len(suffix)]
	for _, part := range parts[1 : len(parts)-1] {
		i := strings.Index(rest, part)
		if i < 0 {
			return false
		}
		rest = rest[i+len(part):]
	}
	return true
}

// simpleFold maps each rune to the smallest member of its Unicode simple folding orbit.
func simpleFold(value string) string {
	return strings.Map(func(r rune) rune {
		folded := r
		for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
			folded = min(folded, next)
		}
		return folded
	}, value)
}

func asciiEqualFold(a, b string) bool { return asciiLower(a) == asciiLower(b) }

func asciiLower(value string) string {
	bytes := []byte(value)
	for i, b := range bytes {
		if b >= 'A' && b <= 'Z' {
			bytes[i] += 'a' - 'A'
		}
	}
	return string(bytes)
}

func contained(s Selector, endpoint Endpoint) bool {
	if endpoint.Platform == "" {
		return true
	}
	if s.Platform != endpoint.Platform {
		return false
	}
	parsed, err := url.Parse(endpoint.URL)
	if err != nil {
		return false
	}
	switch s.Platform {
	case "github":
		return parsed.Host == "" || asciiEqualFold(parsed.Host, "github.com")
	case "ghes":
		return parsed.Host == "" || asciiEqualFold(effectiveHost(parsed.Host, parsed.Scheme), effectiveHost(decode(s.Host), parsed.Scheme))
	case "ado":
		organization := decode(s.Organization)
		if same(organization, endpoint.Organization, false) {
			return true
		}
		for _, alias := range endpoint.Aliases {
			if same(organization, alias, false) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func effectiveHost(host, scheme string) string {
	host = asciiLower(host)
	if strings.HasSuffix(host, ":80") && scheme == "http" {
		return strings.TrimSuffix(host, ":80")
	}
	return canonicalGHESHost(host)
}

func canonicalGHESHost(host string) string {
	host = asciiLower(host)
	if strings.HasSuffix(host, ":443") {
		return host[:len(host)-4]
	}
	return host
}
