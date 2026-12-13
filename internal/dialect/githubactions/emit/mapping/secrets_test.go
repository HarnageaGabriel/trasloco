package mapping

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/HarnageaGabriel/trasloco/internal/diag"
	"github.com/HarnageaGabriel/trasloco/internal/ir"
)

// secretVariable builds a valid declared secret Variable of one scope. The
// SecretRef mirrors the variable name and scope, exactly like the reader.
func secretVariable(name string, scope ir.VariableScope, scopeID string) ir.Variable {
	return ir.Variable{
		Metadata:  ir.DefaultMetadata(),
		Name:      name,
		Scope:     scope,
		ScopeID:   scopeID,
		Secret:    true,
		SecretRef: &ir.SecretRef{Name: name, Scope: scope, ScopeID: scopeID},
	}
}

// outcomeCodes returns the diagnostic codes of one outcome in emission order.
func outcomeCodes(outcome Outcome) []string {
	codes := make([]string, 0, len(outcome.Diagnostics))
	for _, finding := range outcome.Diagnostics {
		codes = append(codes, finding.Code)
	}
	return codes
}

// TestSecretVariableNormalization covers the naming rows the Secrets concern
// owns (emit-gha.md 5.9 rule 5, naming.md NAME-001..NAME-008): the normalized
// GitHub secret name is collected and TRL-NAME-0001 is recorded exactly when
// normalization changed the source spelling.
func TestSecretVariableNormalization(t *testing.T) {
	cases := []struct {
		name    string
		source  string
		want    string
		changed bool
	}{
		{"canonical", "DB_PASSWORD", "DB_PASSWORD", false},
		{"dotted lower case", "db.password", "DB_PASSWORD", true},
		{"spaces", "Db Password", "DB_PASSWORD", true},
		{"leading digit", "9lives", "N_9LIVES", true},
		{"reserved prefix", "github_token2", "T_GITHUB_TOKEN2", true},
		{"unicode", "café", "CAFE", true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			pipeline := newPipeline("ci").withJob("build").build()
			pipeline.Variables = []ir.Variable{secretVariable(testCase.source, ir.ScopePipeline, "")}

			out, err := Run(pipeline, secretsMapper{})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if len(out.Outcomes) != 1 {
				t.Fatalf("outcomes = %d, want 1", len(out.Outcomes))
			}
			outcome := out.Outcomes[0]
			wantID := QualifyID("variable", "pipeline:ci", "0", testCase.source)
			if outcome.Disposition.ID != wantID {
				t.Errorf("ID = %q, want %q", outcome.Disposition.ID, wantID)
			}
			if outcome.Disposition.Kind != "default" || outcome.Disposition.Fidelity != diag.FidelityExact {
				t.Errorf("disposition = %+v, want default/exact", outcome.Disposition)
			}
			wantCodes := []string{}
			if testCase.changed {
				wantCodes = []string{"TRL-NAME-0001"}
			}
			if diff := cmp.Diff(wantCodes, outcomeCodes(outcome)); diff != "" {
				t.Errorf("codes mismatch (-want +got):\n%s", diff)
			}
			if len(out.Fragments) != 1 {
				t.Fatalf("fragments = %d, want 1", len(out.Fragments))
			}
			want := []string{testCase.want}
			if diff := cmp.Diff(want, out.Fragments[0].RequiredSecrets); diff != "" {
				t.Errorf("requiredSecrets mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// TestSecretVariablesAllScopes checks that pipeline, stage and job declarations
// all reach requiredSecrets, in declaration order (emit-gha.md 5.9 rule 5).
func TestSecretVariablesAllScopes(t *testing.T) {
	pipeline := newPipeline("ci").withJob("build").build()
	pipeline.Variables = []ir.Variable{secretVariable("alpha", ir.ScopePipeline, "")}
	pipeline.Stages[0].Variables = []ir.Variable{secretVariable("beta", ir.ScopeStage, pipeline.Stages[0].ID)}
	pipeline.Jobs[0].Variables = []ir.Variable{secretVariable("gamma", ir.ScopeJob, "build")}

	out, err := Run(pipeline, secretsMapper{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(out.Outcomes) != 3 {
		t.Fatalf("outcomes = %d, want the 3 secret declarations", len(out.Outcomes))
	}
	want := []string{"ALPHA", "BETA", "GAMMA"}
	if diff := cmp.Diff(want, out.Fragments[0].RequiredSecrets); diff != "" {
		t.Errorf("requiredSecrets mismatch (-want +got):\n%s", diff)
	}
}

// TestSecretVariablesRawDuplicates documents the split of work: the mapper
// collects one name per declaration, and the emitter sorts and de-duplicates
// the merged list (emit-gha.md 2.2 rule 5).
func TestSecretVariablesRawDuplicates(t *testing.T) {
	pipeline := newPipeline("ci").withJob("build").build()
	pipeline.Variables = []ir.Variable{
		secretVariable("db.password", ir.ScopePipeline, ""),
		secretVariable("db.password", ir.ScopePipeline, ""),
	}

	out, err := Run(pipeline, secretsMapper{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := []string{"DB_PASSWORD", "DB_PASSWORD"}
	if diff := cmp.Diff(want, out.Fragments[0].RequiredSecrets); diff != "" {
		t.Errorf("raw requiredSecrets mismatch (-want +got):\n%s", diff)
	}
}

// TestSecretVariablesIgnoreNonSecrets keeps the Variables concern's nodes out
// of this mapper: a literal variable claims nothing and leaves no secret.
func TestSecretVariablesIgnoreNonSecrets(t *testing.T) {
	value := ir.StringLiteral("plain")
	pipeline := newPipeline("ci").withJob("build").build()
	pipeline.Variables = []ir.Variable{{
		Metadata: ir.DefaultMetadata(),
		Name:     "FOO",
		Scope:    ir.ScopePipeline,
		Value:    &value,
	}}

	out, err := Run(pipeline, secretsMapper{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(out.Outcomes) != 0 {
		t.Errorf("outcomes = %v, want none", out.Outcomes)
	}
	if len(out.Fragments[0].RequiredSecrets) != 0 {
		t.Errorf("requiredSecrets = %v, want none", out.Fragments[0].RequiredSecrets)
	}
}

// TestSecretsMapperSkipsClaimedIDs honours the dispatch contract: an earlier
// mapper keeps its outcome and the secret is not collected twice.
func TestSecretsMapperSkipsClaimedIDs(t *testing.T) {
	pipeline := newPipeline("ci").withJob("build").build()
	pipeline.Variables = []ir.Variable{
		secretVariable("db.password", ir.ScopePipeline, ""),
		secretVariable("api.token", ir.ScopePipeline, ""),
	}
	claimedID := QualifyID("variable", "pipeline:ci", "0", "db.password")

	out, err := Run(pipeline, fakeMapper{concern: Variables, ids: []string{claimedID}}, secretsMapper{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(out.Outcomes) != 2 {
		t.Fatalf("outcomes = %d, want the earlier claim and the unclaimed secret", len(out.Outcomes))
	}
	want := []string{"API_TOKEN"}
	for _, fragment := range out.Fragments {
		if diff := cmp.Diff(want, fragment.RequiredSecrets); diff != "" && len(fragment.RequiredSecrets) > 0 {
			t.Errorf("requiredSecrets mismatch (-want +got):\n%s", diff)
		}
	}
}

// TestSecretVariablesNamingFailureIsPlaceholder covers the defensive path: a
// declaration the naming inventory cannot resolve becomes a reviewable
// placeholder instead of an invented name (emit-gha.md 2.5).
func TestSecretVariablesNamingFailureIsPlaceholder(t *testing.T) {
	pipeline := newPipeline("ci").withJob("build").build()
	pipeline.Variables = []ir.Variable{secretVariable("\xff\xfe", ir.ScopePipeline, "")}

	out, err := Run(pipeline, secretsMapper{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(out.Outcomes) != 1 {
		t.Fatalf("outcomes = %d, want 1", len(out.Outcomes))
	}
	outcome := out.Outcomes[0]
	if outcome.Disposition.Kind != "placeholder" || outcome.Disposition.Fidelity != diag.FidelityNeedsManual {
		t.Errorf("disposition = %+v, want placeholder/needs-manual", outcome.Disposition)
	}
	if diff := cmp.Diff([]string{manualConversionCode}, outcomeCodes(outcome)); diff != "" {
		t.Errorf("codes mismatch (-want +got):\n%s", diff)
	}
	if len(out.Fragments[0].RequiredSecrets) != 0 {
		t.Errorf("requiredSecrets = %v, want none", out.Fragments[0].RequiredSecrets)
	}
}

// TestSecretVariableFindingAttribution checks ADR 0003 and INV-04: the finding
// names the node and its origin and carries no value or parameter.
func TestSecretVariableFindingAttribution(t *testing.T) {
	source := diag.Source{Platform: "azure-pipelines", File: "azure-pipelines.yml", Line: 7, Col: 3}
	pipeline := newPipeline("ci").withJob("build").build()
	variable := secretVariable("db.password", ir.ScopePipeline, "")
	variable.Origin = &ir.Origin{Source: source}
	pipeline.Variables = []ir.Variable{variable}

	out, err := Run(pipeline, secretsMapper{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(out.Outcomes[0].Diagnostics) != 1 {
		t.Fatalf("diagnostics = %v, want one TRL-NAME-0001", out.Outcomes[0].Diagnostics)
	}
	finding := out.Outcomes[0].Diagnostics[0]
	wantID := QualifyID("variable", "pipeline:ci", "0", "db.password")
	if finding.Resource == nil || finding.Resource.Kind != "variable" || finding.Resource.Key != wantID {
		t.Errorf("resource = %+v, want variable/%q", finding.Resource, wantID)
	}
	if finding.Source == nil || *finding.Source != source {
		t.Errorf("source = %+v, want %+v", finding.Source, source)
	}
	if len(finding.Params) != 0 {
		t.Errorf("params = %v, want none", finding.Params)
	}
}

// TestSecretVariableIgnoresInvalidValue guards INV-04: even an invalid IR that
// carries a value next to a SecretRef never reaches the requiredSecrets name or
// a diagnostic. The mapper reads only the reference.
func TestSecretVariableIgnoresInvalidValue(t *testing.T) {
	const canary = "s3cr3t-canary-0001"
	value := ir.StringLiteral(canary)
	pipeline := newPipeline("ci").withJob("build").build()
	variable := secretVariable("db.password", ir.ScopePipeline, "")
	variable.Value = &value
	pipeline.Variables = []ir.Variable{variable}

	out, err := Run(pipeline, secretsMapper{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, form := range []string{canary, strings.ToUpper(canary)} {
		if strings.Contains(string(encoded), form) {
			t.Errorf("mapper result carries the canary form %q", form)
		}
	}
}
