package emit

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	goyaml "go.yaml.in/yaml/v3"

	"github.com/HarnageaGabriel/trasloco/internal/catalog"
	"github.com/HarnageaGabriel/trasloco/internal/diag"
	"github.com/HarnageaGabriel/trasloco/internal/ir"
	"github.com/google/go-cmp/cmp"
)

// secretsEmitCanary is the value an invalid secret declaration carries: the
// emitter must never read it (INV-04), so it may not surface in any output.
const secretsEmitCanary = "s3cr3t-canary-e7-0001"

// secretsEmitSecret builds a declared secret Variable whose Value carries the
// canary, exactly like the invalid-IR guard of the Secrets concern unit tests.
// The SecretRef mirrors the variable name and scope, like the reader.
func secretsEmitSecret(name string, scope ir.VariableScope, scopeID, canary string) ir.Variable {
	value := ir.StringLiteral(canary)
	return ir.Variable{
		Metadata:  ir.DefaultMetadata(),
		Name:      name,
		Scope:     scope,
		ScopeID:   scopeID,
		Secret:    true,
		SecretRef: &ir.SecretRef{Name: name, Scope: scope, ScopeID: scopeID},
		Value:     &value,
	}
}

// secretsEmitPipeline holds secret declarations at pipeline, stage and job
// scope in unsorted order with same-scope duplicates, plus one literal
// non-secret variable. Every secret Value is the canary.
func secretsEmitPipeline(canary string) *ir.Pipeline {
	plain := ir.StringLiteral("plain-value")
	return &ir.Pipeline{
		ID:            "ci",
		Name:          "Secrets canary",
		SchemaVersion: ir.SchemaVersion,
		Variables: []ir.Variable{
			secretsEmitSecret("zeta.token", ir.ScopePipeline, "", canary),
			secretsEmitSecret("db.password", ir.ScopePipeline, "", canary),
			secretsEmitSecret("db.password", ir.ScopePipeline, "", canary),
			{Metadata: ir.DefaultMetadata(), Name: "plain.var", Scope: ir.ScopePipeline, Value: &plain},
		},
		Stages: []ir.Stage{{
			ID: "st1", Name: "Stage one", Jobs: []string{"build"},
			Variables: []ir.Variable{
				secretsEmitSecret("alpha.key", ir.ScopeStage, "st1", canary),
				secretsEmitSecret("alpha.key", ir.ScopeStage, "st1", canary),
			},
		}},
		Jobs: []ir.Job{{
			ID: "build", Name: "build",
			Variables: []ir.Variable{secretsEmitSecret("9lives", ir.ScopeJob, "build", canary)},
			Steps:     []ir.Step{{ID: "step-1", Name: "step-1", Kind: ir.StepRun}},
		}},
	}
}

// secretsEmitCheckCanary fails when the encoded output carries the canary in
// its original or upper-case form.
func secretsEmitCheckCanary(t *testing.T, label string, encoded []byte, canary string) {
	t.Helper()
	for _, form := range []string{canary, strings.ToUpper(canary)} {
		if bytes.Contains(encoded, []byte(form)) {
			t.Errorf("%s carries the canary form %q", label, form)
		}
	}
}

// TestEmitSecretsCanaryAndRequiredSecrets runs the real emit path end to end:
// Emit dispatches the registered mappers (mapping.Dispatch), so the Variables
// and Secrets concerns both run without injection. The canary value of every
// secret declaration stays out of the file bytes, the diagnostics and their
// params, the dispositions and the collector; RequiredSecrets is exactly the
// sorted, de-duplicated normalized names; no env entry carries a secret, and
// the literal variable stays in the workflow env.
func TestEmitSecretsCanaryAndRequiredSecrets(t *testing.T) {
	collector := diag.NewCollector()
	got := Emit(secretsEmitPipeline(secretsEmitCanary), catalog.ActionsLock{}, stubNaming{}, Options{}, collector)
	if len(got.Files) != 1 {
		t.Fatalf("files = %d, want 1 (diagnostics: %v)", len(got.Files), got.Diagnostics)
	}
	for _, file := range got.Files {
		secretsEmitCheckCanary(t, "file "+file.Path, file.Data, secretsEmitCanary)
	}
	checks := []struct {
		label string
		value any
	}{
		{"diagnostics", got.Diagnostics},
		{"collector findings", collector.List()},
		{"dispositions", got.Dispositions},
		{"output elements", got.OutputElements},
		{"requiredSecrets", got.RequiredSecrets},
	}
	for _, check := range checks {
		encoded, err := json.Marshal(check.value)
		if err != nil {
			t.Fatal(err)
		}
		secretsEmitCheckCanary(t, check.label, encoded, secretsEmitCanary)
	}

	want := []string{"ALPHA_KEY", "DB_PASSWORD", "N_9LIVES", "ZETA_TOKEN"}
	if diff := cmp.Diff(want, got.RequiredSecrets); diff != "" {
		t.Errorf("requiredSecrets mismatch (-want +got):\n%s", diff)
	}

	var root goyaml.Node
	if err := goyaml.Unmarshal(got.Files[0].Data, &root); err != nil {
		t.Fatal(err)
	}
	workflowEnv := checkoutEmitLookup(t, root.Content[0], "env")
	if workflowEnv == nil {
		t.Fatalf("workflow env missing; the literal variable must stay in env:\n%s", got.Files[0].Data)
	}
	plain := checkoutEmitLookup(t, workflowEnv, "PLAIN_VAR")
	if plain == nil || plain.Value != "plain-value" {
		t.Errorf("literal variable env entry = %+v, want PLAIN_VAR: plain-value", plain)
	}
	secretNames := map[string]bool{
		"ALPHA_KEY": true, "DB_PASSWORD": true, "N_9LIVES": true, "ZETA_TOKEN": true,
		"alpha.key": true, "db.password": true, "9lives": true, "zeta.token": true,
	}
	jobEnv := checkoutEmitLookup(t, checkoutEmitLookup(t, checkoutEmitLookup(t,
		root.Content[0], "jobs"), "build"), "env")
	for _, env := range []*goyaml.Node{workflowEnv, jobEnv} {
		if env == nil {
			continue
		}
		for i := 0; i+1 < len(env.Content); i += 2 {
			if key := env.Content[i].Value; secretNames[key] {
				t.Errorf("env entry %q renders a secret variable (AZ-SEC):\n%s", key, got.Files[0].Data)
			}
		}
	}
}
