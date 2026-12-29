package selector

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HarnageaGabriel/trasloco/internal/diag"
)

func TestResolveExclusionWinsAndSorts(t *testing.T) {
	inventory := []Repository{{Platform: "github", Organization: "Acme", Name: "Web", ID: "2"}, {Platform: "github", Organization: "Acme", Name: "API", ID: "1", Pipelines: []Pipeline{{ID: "p", Name: "Build"}}}}
	result, err := Resolve([]string{"github://Acme/*", "!github://Acme/API"}, nil, inventory)
	if err != nil || len(result.Units) != 1 || result.Units[0].Repository.Name != "Web" {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}

func TestResolveReportsNoMatch(t *testing.T) {
	result, err := Resolve([]string{"github://Acme/Missing"}, nil, nil)
	if err != nil || len(result.Diagnostics) != 1 || result.Diagnostics[0].Code != "TRL-SEL-0003" {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}

func TestResolveKeepsRepositoryAfterAllPipelinesExcluded(t *testing.T) {
	inventory := []Repository{{Platform: "github", Organization: "Acme", Name: "API", ID: "1", Pipelines: []Pipeline{{ID: "p", Name: "Build"}}}}
	result, err := Resolve([]string{"github://Acme/API", "!github://Acme/API#id:p"}, nil, inventory)
	if err != nil || len(result.Units) != 1 || result.Units[0].Pipeline != nil {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}

func TestParseRejectsInvalidGlobAndDecodes(t *testing.T) {
	if _, err := Parse("github://Acme/a**"); err == nil {
		t.Fatal("invalid glob accepted")
	}
	s, err := Parse("github://Acme/My%20Repo#id:p")
	if err != nil || s.Repository != "My%20Repo" || s.PipelineID != "p" {
		t.Fatalf("selector=%+v err=%v", s, err)
	}
}

func TestParseRejectsPercentEscapesInGHESHost(t *testing.T) {
	if _, err := Parse("ghes://git%2Eacme.test/Core/API"); err == nil {
		t.Fatal("percent escape accepted in GHES host")
	}
}

func TestParseCanonicalizesPercentEscapeHex(t *testing.T) {
	s, err := Parse("github://Acme/caf%c3%a9#Build%2f42")
	if err != nil || s.Repository != "caf%C3%A9" || s.Pipeline != "Build%2F42" {
		t.Fatalf("selector=%+v err=%v", s, err)
	}
}

func TestADOMatchingUsesUnicodeSimpleCaseFoldInGlobs(t *testing.T) {
	inventory := []Repository{{Platform: "ado", Organization: "Acme", Project: "Payments", Name: "API", ID: "1", Pipelines: []Pipeline{{ID: "p", Name: "Σigma"}}}}
	result, err := Resolve([]string{"ado://acme/pay*/api#%CF%82*"}, nil, inventory)
	if err != nil || len(result.Units) != 1 {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}

func TestSelectionFileLimitDiagnostic(t *testing.T) {
	_, err := Resolve(nil, []string{"missing-selection-file"}, nil)
	var finding *diag.Error
	if !errors.As(err, &finding) || finding.Finding.Code != "TRL-SEL-0007" {
		t.Fatalf("err=%v", err)
	}
}

func TestGitHubMatchingIsASCIICaseInsensitive(t *testing.T) {
	inventory := []Repository{{Platform: "github", Organization: "Acme", Name: "API", ID: "1"}}
	result, err := Resolve([]string{"github://acME/aPi"}, nil, inventory)
	if err != nil || len(result.Units) != 1 {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}

func TestPercentEncodedStarIsLiteral(t *testing.T) {
	inventory := []Repository{{Platform: "github", Organization: "Acme", Name: "*", ID: "literal"}, {Platform: "github", Organization: "Acme", Name: "API", ID: "api"}}
	result, err := Resolve([]string{"github://Acme/%2A"}, nil, inventory)
	if err != nil || len(result.Units) != 1 || result.Units[0].Repository.ID != "literal" {
		t.Fatalf("literal star result=%+v err=%v", result, err)
	}
}

func TestSortsEqualPipelineNamesByStableID(t *testing.T) {
	inventory := []Repository{{Platform: "github", Organization: "Acme", Name: "API", ID: "repo", Pipelines: []Pipeline{{ID: "z", Name: "Build"}, {ID: "a", Name: "Build"}}}}
	result, err := Resolve([]string{"github://Acme/API"}, nil, inventory)
	if err != nil || len(result.Units) != 2 || result.Units[0].Pipeline.ID != "a" || result.Units[1].Pipeline.ID != "z" {
		t.Fatalf("sorted result=%+v err=%v", result, err)
	}
}

func TestStableIDsDoNotNormalizeNFC(t *testing.T) {
	decomposed := "e\u0301"
	inventory := []Repository{{Platform: "github", Organization: "Acme", Name: "API", ID: decomposed}}
	result, err := Resolve([]string{"github://Acme/id:e%CC%81"}, nil, inventory)
	if err != nil || len(result.Units) != 1 {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	result, err = Resolve([]string{"github://Acme/id:%C3%A9"}, nil, inventory)
	if err != nil || len(result.Diagnostics) != 1 || result.Diagnostics[0].Code != "TRL-SEL-0005" {
		t.Fatalf("normalized ID matched: result=%+v err=%v", result, err)
	}
}

func TestSelectionFileLimitCountsPhysicalLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "selection.txt")
	if err := os.WriteFile(path, []byte(strings.Repeat("# comment\n", maxFileLines+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Resolve(nil, []string{path}, nil)
	var finding *diag.Error
	if !errors.As(err, &finding) || finding.Finding.Code != "TRL-SEL-0007" {
		t.Fatalf("err=%v", err)
	}
}

func TestEndpointContainmentAndADOAliases(t *testing.T) {
	inventory := []Repository{{Platform: "ado", Organization: "Acme", Project: "Payments", Name: "API", ID: "1"}}
	result, err := Resolve([]string{"ado://Collection/Payments/API"}, nil, inventory, Endpoint{Platform: "ado", URL: "https://ado.example/tfs/Collection", Organization: "Acme", Aliases: []string{"Collection"}})
	if err != nil || len(result.Units) != 1 || len(result.Units[0].SelectorTexts) != 1 || result.Units[0].SelectorTexts[0] != "ado://Collection/Payments/API" {
		t.Fatalf("alias result=%+v err=%v", result, err)
	}
	_, err = Resolve([]string{"ghes://other.test/Core/API"}, nil, nil, Endpoint{Platform: "ghes", URL: "https://git.acme.test"})
	var finding *diag.Error
	if !errors.As(err, &finding) || finding.Finding.Code != "TRL-SEL-0008" {
		t.Fatalf("containment err=%v", err)
	}
	result, err = Resolve([]string{"ghes://GIT.ACME.TEST:443/Core/API"}, nil, []Repository{{Platform: "ghes", Host: "GIT.ACME.TEST:443", Organization: "Core", Name: "API", ID: "1"}}, Endpoint{Platform: "ghes", URL: "https://git.acme.test:443"})
	if err != nil || len(result.Units) != 1 || result.Units[0].Repository.Host != "git.acme.test" {
		t.Fatalf("default GHES port result=%+v err=%v", result, err)
	}
}

func TestParseCanonicalizesGHESHost(t *testing.T) {
	selector, err := Parse("ghes://GIT.ACME.TEST:443/Core/API")
	if err != nil || selector.Host != "git.acme.test" {
		t.Fatalf("selector=%+v err=%v", selector, err)
	}
}

func TestAdditionalSelectorSpecVectors(t *testing.T) {
	inventory := []Repository{
		{Platform: "github", Organization: "Acme", Name: "API", ID: "1", Pipelines: []Pipeline{{ID: "12", Name: "Build"}, {ID: "13", Name: "Deploy"}}},
		{Platform: "github", Organization: "Acme", Name: "A/B", ID: "2"},
		{Platform: "github", Organization: "Acme", Name: "caf\u00e9", ID: "3"},
	}
	result, err := Resolve([]string{"github://Acme/API", "!github://Acme/API"}, nil, inventory)
	if err != nil || len(result.Units) != 0 {
		t.Fatalf("exclusion result=%+v err=%v", result, err)
	}
	result, err = Resolve([]string{"!github://Acme/API", "github://Acme/API"}, nil, inventory)
	if err != nil || len(result.Units) != 0 {
		t.Fatalf("order-independent exclusion result=%+v err=%v", result, err)
	}
	result, err = Resolve([]string{"github://Acme/API", "!github://Acme/API#id:13"}, nil, inventory)
	if err != nil || len(result.Units) != 1 || result.Units[0].Pipeline == nil || result.Units[0].Pipeline.ID != "12" {
		t.Fatalf("pipeline exclusion result=%+v err=%v", result, err)
	}
	result, err = Resolve([]string{"github://Acme/API", "github://Acme/API"}, nil, inventory)
	if err != nil || len(result.Units) != 2 || len(result.Units[0].SelectorIDs) != 2 {
		t.Fatalf("provenance result=%+v err=%v", result, err)
	}
	result, err = Resolve([]string{"github://Acme/A%2FB"}, nil, inventory)
	if err != nil || len(result.Units) != 1 || result.Units[0].Repository.Name != "A/B" {
		t.Fatalf("encoded slash result=%+v err=%v", result, err)
	}
	decomposed := "e\u0301"
	result, err = Resolve([]string{"github://Acme/cafe%CC%81"}, nil, []Repository{{Platform: "github", Organization: "Acme", Name: "caf" + decomposed, ID: "4"}})
	if err != nil || len(result.Units) != 1 {
		t.Fatalf("NFC name result=%+v err=%v", result, err)
	}

	for _, test := range []struct {
		entry, code string
	}{
		{"github://Acme/Missing", "TRL-SEL-0003"},
		{"github://Acme/id:missing", "TRL-SEL-0005"},
		{"github://Acme/a**", "TRL-SEL-0001"},
		{"github://Acme/API/", "TRL-SEL-0001"},
		{"github://Acme//API", "TRL-SEL-0001"},
		{"gitlab://Acme/API", "TRL-SEL-0002"},
		{"https://token@github.com/A/B", "TRL-SEL-0001"},
		{"github://Acme/API?x=1", "TRL-SEL-0001"},
		{"github://Acme/API#", "TRL-SEL-0001"},
		{"github://Acme/id:*", "TRL-SEL-0001"},
		{"github://Acme/API # comment", "TRL-SEL-0001"},
		{"github://Acme/API#Build#x", "TRL-SEL-0001"},
		{"kind:environment/...", "TRL-SEL-0001"},
	} {
		result, err := Resolve([]string{test.entry}, nil, inventory)
		var finding *diag.Error
		if test.code == "TRL-SEL-0003" || test.code == "TRL-SEL-0005" {
			if err != nil || len(result.Diagnostics) != 1 || result.Diagnostics[0].Code != test.code {
				t.Errorf("%s: result=%+v err=%v", test.entry, result, err)
			}
			continue
		}
		if !errors.As(err, &finding) {
			t.Errorf("%s: err=%v", test.entry, err)
		} else if finding.Finding.Code != test.code {
			t.Errorf("%s: code=%s want=%s", test.entry, finding.Finding.Code, test.code)
		}
	}
	result, err = Resolve([]string{"!github://Acme/Missing", "github://Acme/API"}, nil, inventory)
	if err != nil || len(result.Units) != 2 || len(result.Diagnostics) != 0 {
		t.Fatalf("unmatched exclusion result=%+v err=%v", result, err)
	}
}

func TestSelectorSpecVectors(t *testing.T) {
	inventory := []Repository{
		{Platform: "ado", Organization: "Acme", Project: "Payments", Name: "API", ID: "repo-api", Pipelines: []Pipeline{{ID: "12", Name: "Build"}, {ID: "13", Name: "Deploy"}}},
		{Platform: "ado", Organization: "Acme", Project: "Payments", Name: "Web", ID: "repo-web"},
		{Platform: "github", Organization: "Acme", Name: "API", ID: "gh-api"},
		{Platform: "github", Organization: "Acme", Name: "api-tools", ID: "gh-tools"},
		{Platform: "github", Organization: "Acme", Name: "Web", ID: "gh-web"},
		{Platform: "ghes", Host: "git.acme.test", Organization: "Core", Name: "API", ID: "ghe-api"},
	}
	tests := []struct {
		name  string
		entry string
		units int
	}{
		{"SEL-001", "ado://Acme/Payments/API", 2},
		{"SEL-002", "ado://Acme/Payments/API#Build", 1},
		{"SEL-003", "ado://Acme/Payments/API#id:13", 1},
		{"SEL-005", "github://Acme/API", 1},
		{"SEL-006", "github://acme/api", 1},
		{"SEL-007", "ghes://git.acme.test/Core/API", 1},
		{"SEL-008", "ghes://GIT.ACME.TEST/Core/API", 1},
		{"SEL-009", "github://Acme/*", 3},
		{"SEL-010", "github://Acme/api*", 2},
		{"SEL-011", "ado://Acme/*/API", 2},
		{"SEL-012", "ado://*/Payments/*", 3},
		{"SEL-013", "ado://**/Payments/API", 2},
		{"SEL-019", "github://Acme/API", 1},
		{"SEL-034", "github://Acme/API", 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result, err := Resolve([]string{test.entry}, nil, inventory)
			if err != nil || len(result.Units) != test.units {
				t.Fatalf("result=%+v err=%v", result, err)
			}
		})
	}
	for _, entry := range []string{"github://Acme/a**", "github://Acme/API/", "github://Acme//API", "gitlab://Acme/API", "github://Acme/API?x=1", "github://Acme/API#", "github://Acme/id:*", "github://Acme/API # comment", "github://Acme/API#Build#x", "kind:environment/..."} {
		if _, err := Resolve([]string{entry}, nil, inventory); err == nil {
			t.Errorf("accepted invalid vector %q", entry)
		}
	}
}
