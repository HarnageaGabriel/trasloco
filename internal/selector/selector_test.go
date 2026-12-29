package selector

import (
	"errors"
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

func TestSelectionFileLimitDiagnostic(t *testing.T) {
	_, err := Resolve(nil, []string{"missing-selection-file"}, nil)
	var finding *diag.Error
	if !errors.As(err, &finding) || finding.Finding.Code != "TRL-SEL-0007" {
		t.Fatalf("err=%v", err)
	}
}
