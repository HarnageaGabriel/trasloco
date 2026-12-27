package mapping

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	goyaml "go.yaml.in/yaml/v3"

	shippedcatalog "github.com/HarnageaGabriel/trasloco/catalog"
	"github.com/HarnageaGabriel/trasloco/internal/catalog"
	"github.com/HarnageaGabriel/trasloco/internal/diag"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/azurepipelines/normalize"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/azurepipelines/parse"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/githubactions/emit/model"
	"github.com/HarnageaGabriel/trasloco/internal/ir"
)

// loadCheckoutVectors loads the checkout EMITV bodies of section 7.4.
func loadCheckoutVectors(t *testing.T) []triggerVector {
	t.Helper()
	data, err := os.ReadFile(emitSpecPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	start := strings.Index(text, "### 7.4 Steps, shells and checkout")
	end := strings.Index(text, "### 7.5 ")
	if start < 0 || end < 0 || end <= start {
		t.Fatal("checkout vector section not found in emit-gha.md")
	}
	var vectors []triggerVector
	for _, block := range strings.Split(text[start:end], "#### EMITV-")[1:] {
		id := "EMITV-" + block[:3]
		if id != "EMITV-045" && id != "EMITV-046" && id != "EMITV-047" {
			continue
		}
		ado := fencedBlock(t, block, "yaml ado")
		gha := fencedBlock(t, block, "yaml gha fragment")
		if ado == "" || gha == "" {
			t.Fatalf("%s: missing ado or gha body", id)
		}
		vectors = append(vectors, triggerVector{id: id, ado: ado, gha: gha})
	}
	if len(vectors) != 3 {
		t.Fatalf("loaded %d checkout vectors, want 3", len(vectors))
	}
	return vectors
}

// loadCheckoutLock reads the repository lock the vectors run against
// (emit-gha.md 7.1).
func loadCheckoutLock(t *testing.T) catalog.ActionsLock {
	t.Helper()
	data, err := fs.ReadFile(shippedcatalog.FS, "github-actions/actions.lock.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var lock catalog.ActionsLock
	if err := goyaml.Unmarshal(data, &lock); err != nil {
		t.Fatal(err)
	}
	return lock
}

// TestCheckoutVectors runs the checkout EMITV inputs through the reader and
// the checkout mapper and compares the step mapping against the normative
// fragments. Keys of other concerns (shell, run) reduce to the fragment
// wildcard; the checkout concern owns name, uses, with and the placeholder.
func TestCheckoutVectors(t *testing.T) {
	lock := loadCheckoutLock(t)
	entry, ok := checkoutMapper{lock: lock}.lockedCheckout()
	if !ok {
		t.Fatal("repository lock has no actions/checkout entry")
	}
	wantCodes := map[string][]string{
		"EMITV-047": {"TRL-CONV-0003", "TRL-CONV-0003"},
	}
	for _, vector := range loadCheckoutVectors(t) {
		t.Run(vector.id, func(t *testing.T) {
			parsed := parse.Source("azure-pipelines.yml", []byte(vector.ado), diag.NewCollector())
			pipeline, err := normalize.Pipeline(context.Background(), parsed, normalize.Options{
				RepositoryType: normalize.RepositoryGitHub,
			})
			if err != nil {
				t.Fatalf("normalize: %v", err)
			}
			out, err := Run(pipeline, checkoutMapper{lock: lock})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			checkouts := 0
			for _, job := range pipeline.Jobs {
				for _, step := range job.Steps {
					if step.Kind == ir.StepCheckout {
						checkouts++
					}
				}
			}
			if len(out.Outcomes) != checkouts {
				t.Fatalf("claimed %d steps, want the %d checkout steps", len(out.Outcomes), checkouts)
			}
			got := model.Seq(checkoutGotSteps(pipeline, out)...)
			want := model.Seq(checkoutWantSteps(t, vector.gha)...)
			compareFragment(t, got, want)
			var codes []string
			for _, outcome := range out.Outcomes {
				for _, finding := range outcome.Diagnostics {
					codes = append(codes, finding.Code)
				}
			}
			if diff := cmp.Diff(wantCodes[vector.id], codes); diff != "" {
				t.Errorf("emit-stage codes mismatch (-want +got):\n%s", diff)
			}
			for _, fragment := range out.Fragments {
				for _, step := range fragment.Steps {
					if step.Kind == StepCode && step.Step.Uses != "" && step.UsesComment != entry.Version {
						t.Errorf("uses comment = %q, want the lock version %q", step.UsesComment, entry.Version)
					}
				}
			}
		})
	}
}

// checkoutGotSteps renders the mapper fragments in IR step order; a step
// without a fragment becomes the empty mapping wildcard of emit-gha.md 7.1.
func checkoutGotSteps(pipeline *ir.Pipeline, out Output) []*goyaml.Node {
	fragments := make(map[string]StepFragment)
	for _, fragment := range out.Fragments {
		for _, step := range fragment.Steps {
			fragments[step.JobID+"/"+step.StepID] = step
		}
	}
	var items []*goyaml.Node
	for _, job := range pipeline.Jobs {
		for _, step := range job.Steps {
			fragment, ok := fragments[job.ID+"/"+step.ID]
			switch {
			case !ok:
				items = append(items, model.EmptyMap())
			case fragment.Kind == StepPlaceholder:
				items = append(items, model.Map(model.Pair{Key: "placeholder", Value: model.String(fragment.Code)}))
			default:
				var pairs []model.Pair
				if fragment.Step.Name != "" {
					pairs = append(pairs, model.Pair{Key: "name", Value: model.String(fragment.Step.Name)})
				}
				if fragment.Step.Uses != "" {
					pairs = append(pairs, model.Pair{Key: "uses", Value: model.String(fragment.Step.Uses)})
				}
				if len(fragment.With) > 0 {
					pairs = append(pairs, model.Pair{Key: "with", Value: withNode(fragment)})
				}
				items = append(items, model.Map(pairs...))
			}
		}
	}
	return items
}

// checkoutWantSteps keeps only the checkout-owned keys of each expected step
// so steps of other concerns compare as wildcards, preserving uses: !absent.
func checkoutWantSteps(t *testing.T, gha string) []*goyaml.Node {
	t.Helper()
	jobs := lookupKey(yamlNode(t, gha), "jobs")
	if jobs == nil {
		t.Fatal("vector output has no jobs mapping")
	}
	var items []*goyaml.Node
	for i := 0; i+1 < len(jobs.Content); i += 2 {
		steps := lookupKey(jobs.Content[i+1], "steps")
		if steps == nil {
			t.Fatal("vector job has no steps")
		}
		for _, item := range steps.Content {
			kept := &goyaml.Node{Kind: goyaml.MappingNode, Tag: "!!map"}
			for j := 0; j+1 < len(item.Content); j += 2 {
				switch item.Content[j].Value {
				case "name", "uses", "with", "placeholder":
					kept.Content = append(kept.Content, item.Content[j], item.Content[j+1])
				}
			}
			items = append(items, kept)
		}
	}
	return items
}

func withNode(fragment StepFragment) *goyaml.Node {
	pairs := make([]model.Pair, 0, len(fragment.With))
	for _, entry := range fragment.With {
		pairs = append(pairs, model.Pair{Key: entry.Key, Value: entry.Value})
	}
	return model.Map(pairs...)
}

func checkoutPipeline(step ir.Step) *ir.Pipeline {
	pipeline := newPipeline("ci").withJob("build").build()
	pipeline.Jobs[0].Steps = []ir.Step{step}
	return pipeline
}

func checkoutStep(checkout *ir.CheckoutStep) ir.Step {
	return ir.Step{Metadata: ir.DefaultMetadata(), ID: "step-1", Name: "step-1", Kind: ir.StepCheckout, Checkout: checkout}
}

func selfCheckout() *ir.CheckoutStep {
	return &ir.CheckoutStep{Repository: "self", Ref: ir.StringLiteral(""), RefSource: ir.CheckoutRefSourceVersion}
}

func runCheckout(t *testing.T, pipeline *ir.Pipeline, lock catalog.ActionsLock) Output {
	t.Helper()
	out, err := Run(pipeline, checkoutMapper{lock: lock})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(out.Outcomes) != 1 {
		t.Fatalf("outcomes = %d, want 1", len(out.Outcomes))
	}
	return out
}

// TestCheckoutWithVariants covers the with rules of emit-gha.md 5.8 and the
// EMITV-046 prose: depth zero written, unset depth omitted, ref by refSource
// only, and the fixed with key order (4.1 rule 3).
func TestCheckoutWithVariants(t *testing.T) {
	lock := loadCheckoutLock(t)
	cases := []struct {
		name     string
		mutate   func(*ir.CheckoutStep)
		wantWith string
	}{
		{
			"depth zero written", func(c *ir.CheckoutStep) { c.FetchDepthSet = true; c.FetchDepth = 0 },
			"fetch-depth: 0\npersist-credentials: false\n",
		},
		{
			"depth unset omitted", func(c *ir.CheckoutStep) { c.FetchDepth = 5 },
			"persist-credentials: false\n",
		},
		{
			"literal ref written", func(c *ir.CheckoutStep) {
				c.RefSource = ir.CheckoutRefLiteral
				c.Ref = ir.StringLiteral("refs/heads/main")
			},
			"ref: refs/heads/main\npersist-credentials: false\n",
		},
		{
			"absent refSource writes literal", func(c *ir.CheckoutStep) { c.RefSource = ""; c.Ref = ir.StringLiteral("v1") },
			"ref: v1\npersist-credentials: false\n",
		},
		{
			"sourceVersion ignores legacy literal", func(c *ir.CheckoutStep) { c.Ref = ir.StringLiteral("$(Build.SourceVersion)") },
			"persist-credentials: false\n",
		},
		{
			"macro spelling stays a literal", func(c *ir.CheckoutStep) {
				c.RefSource = ir.CheckoutRefLiteral
				c.Ref = ir.StringLiteral("$(Build.SourceVersion)")
			},
			"ref: $(Build.SourceVersion)\npersist-credentials: false\n",
		},
		{
			"submodules and lfs false omitted", func(c *ir.CheckoutStep) { c.Submodules = false; c.LFS = false },
			"persist-credentials: false\n",
		},
		{
			"persist credentials true", func(c *ir.CheckoutStep) { c.PersistCredentials = true },
			"persist-credentials: true\n",
		},
		{"fixed with key order", func(c *ir.CheckoutStep) {
			c.RefSource = ir.CheckoutRefLiteral
			c.Ref = ir.StringLiteral("main")
			c.FetchDepthSet = true
			c.FetchDepth = 1
			c.Submodules = true
			c.LFS = true
			c.PersistCredentials = true
		}, "ref: main\nfetch-depth: 1\nsubmodules: true\nlfs: true\npersist-credentials: true\n"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			checkout := selfCheckout()
			testCase.mutate(checkout)
			out := runCheckout(t, checkoutPipeline(checkoutStep(checkout)), lock)
			disposition := out.Outcomes[0].Disposition
			if disposition.Kind != "emitted" || disposition.Fidelity != diag.FidelityExact {
				t.Errorf("disposition = %+v, want emitted/exact", disposition)
			}
			if len(out.Outcomes[0].Diagnostics) != 0 {
				t.Errorf("diagnostics = %v, want none", out.Outcomes[0].Diagnostics)
			}
			fragment := out.Fragments[0].Steps[0]
			assertYAML(t, withNode(fragment), testCase.wantWith)
		})
	}
}

// TestCheckoutPlaceholders covers the placeholder rules of emit-gha.md 5.8,
// 5.13 and INV-03. canary asserts INV-05: no source literal reaches the
// diagnostic message or params.
func TestCheckoutPlaceholders(t *testing.T) {
	lock := loadCheckoutLock(t)
	missingLock := catalog.ActionsLock{}
	badRuntime := catalog.ActionsLock{Actions: []catalog.LockedAction{
		{Name: checkoutAction, Version: "v7.0.1", SHA: strings.Repeat("a", 40), RunsUsing: "node20"},
	}}
	cases := []struct {
		name   string
		mutate func(*ir.Step)
		lock   catalog.ActionsLock
		code   string
		params map[string]any
		canary string
	}{
		{
			"other repository", func(s *ir.Step) { s.Checkout.Repository = "tools" }, lock,
			"TRL-CONV-0003", nil, "",
		},
		{
			"path", func(s *ir.Step) { s.Checkout.Path = "src" }, lock,
			"TRL-CONV-0003", nil, "",
		},
		{"macro ref", func(s *ir.Step) {
			s.Checkout.RefSource = ir.CheckoutRefLiteral
			s.Checkout.Ref = ir.Expr{Kind: ir.ExprMacro, Macro: &ir.MacroExpr{Name: "SecretTwo"}}
		}, lock, "TRL-CONV-0003", nil, "SecretTwo"},
		{"ref expression", func(s *ir.Step) {
			s.Checkout.RefSource = ir.CheckoutRefLiteral
			s.Checkout.Ref = ir.Expr{Kind: ir.ExprRef, Ref: &ir.RefExpr{Context: ir.RefVariables, Path: []string{"x"}}}
		}, lock, "TRL-CONV-0003", nil, ""},
		{"call expression", func(s *ir.Step) {
			s.Checkout.RefSource = ir.CheckoutRefLiteral
			s.Checkout.Ref = ir.Expr{Kind: ir.ExprCall, Call: &ir.CallExpr{Function: "foo"}}
		}, lock, "TRL-CONV-0003", nil, ""},
		{"number literal ref", func(s *ir.Step) {
			s.Checkout.RefSource = ir.CheckoutRefLiteral
			s.Checkout.Ref = ir.Expr{Kind: ir.ExprLiteral, Literal: &ir.Literal{Type: ir.LiteralNumber, Number: "1"}}
		}, lock, "TRL-CONV-0003", nil, ""},
		{"delimiter in ref", func(s *ir.Step) {
			s.Checkout.RefSource = ir.CheckoutRefLiteral
			s.Checkout.Ref = ir.StringLiteral("refs/heads/${{ github.head_ref }}")
		}, lock, "TRL-EMIT-0006", map[string]any{"field": "ref"}, "${{ github.head_ref }}"},
		{
			"delimiter in name", func(s *ir.Step) { s.Name = "deploy ${{ vars.TARGET }}" }, lock,
			"TRL-EMIT-0006",
			map[string]any{"field": "name"},
			"${{ vars.TARGET }}",
		},
		{
			"missing lock entry", func(*ir.Step) {}, missingLock,
			"TRL-CAT-0003",
			map[string]any{"action": "actions/checkout"},
			"",
		},
		{
			"disallowed runtime", func(*ir.Step) {}, badRuntime,
			"TRL-CAT-0004",
			map[string]any{"action": "actions/checkout", "runtime": "node20"},
			"",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			step := checkoutStep(selfCheckout())
			testCase.mutate(&step)
			out := runCheckout(t, checkoutPipeline(step), testCase.lock)
			disposition := out.Outcomes[0].Disposition
			if disposition.Kind != "placeholder" || disposition.Fidelity != diag.FidelityNeedsManual {
				t.Errorf("disposition = %+v, want placeholder/needs-manual", disposition)
			}
			findings := out.Outcomes[0].Diagnostics
			if len(findings) != 1 || findings[0].Code != testCase.code {
				t.Fatalf("findings = %v, want one %s", findings, testCase.code)
			}
			if diff := cmp.Diff(testCase.params, findings[0].Params); diff != "" {
				t.Errorf("params mismatch (-want +got):\n%s", diff)
			}
			if testCase.canary != "" {
				if strings.Contains(findings[0].Message, testCase.canary) {
					t.Errorf("message leaks the source literal %q", testCase.canary)
				}
				encoded, err := json.Marshal(findings[0].Params)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(string(encoded), testCase.canary) {
					t.Errorf("params leak the source literal %q", testCase.canary)
				}
			}
			fragment := out.Fragments[0].Steps[0]
			if fragment.Kind != StepPlaceholder || fragment.Code != testCase.code {
				t.Errorf("fragment = %+v, want placeholder %s", fragment, testCase.code)
			}
			if fragment.Step.Uses != "" || len(fragment.With) != 0 {
				t.Errorf("placeholder fragment carries uses/with: %+v", fragment)
			}
		})
	}
}

// TestCheckoutUsesPin asserts INV-03: the uses value and version comment come
// from the lock entry, found case-insensitively.
func TestCheckoutUsesPin(t *testing.T) {
	lock := catalog.ActionsLock{Actions: []catalog.LockedAction{
		{Name: "Actions/Checkout", Version: "v9.9.9", SHA: strings.Repeat("b", 40), RunsUsing: "node24"},
	}}
	out := runCheckout(t, checkoutPipeline(checkoutStep(selfCheckout())), lock)
	fragment := out.Fragments[0].Steps[0]
	if fragment.Step.Uses != "Actions/Checkout@"+strings.Repeat("b", 40) {
		t.Errorf("uses = %q, want the lock pin", fragment.Step.Uses)
	}
	if fragment.UsesComment != "v9.9.9" {
		t.Errorf("uses comment = %q, want v9.9.9", fragment.UsesComment)
	}
}

// TestCheckoutNameRule asserts 4.1 rule 5: the display name is emitted only
// when it differs from the step ID (the reader's implicit checkout).
func TestCheckoutNameRule(t *testing.T) {
	lock := loadCheckoutLock(t)
	cases := []struct {
		id, name, want string
	}{
		{"implicit-checkout", "Checkout self", "Checkout self"},
		{"step-1", "step-1", ""},
	}
	for _, testCase := range cases {
		t.Run(testCase.id, func(t *testing.T) {
			step := checkoutStep(selfCheckout())
			step.ID, step.Name = testCase.id, testCase.name
			out := runCheckout(t, checkoutPipeline(step), lock)
			if got := out.Fragments[0].Steps[0].Step.Name; got != testCase.want {
				t.Errorf("name = %q, want %q", got, testCase.want)
			}
		})
	}
}

func TestCheckoutPlaceholderKeepsName(t *testing.T) {
	cases := []struct {
		name, want string
	}{
		{"Checkout tools", "Checkout tools"},
		{"deploy ${{ vars.TARGET }}", ""},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			checkout := selfCheckout()
			checkout.Path = "src"
			step := checkoutStep(checkout)
			step.Name = testCase.name
			out := runCheckout(t, checkoutPipeline(step), loadCheckoutLock(t))
			fragment := out.Fragments[0].Steps[0]
			if fragment.Kind != StepPlaceholder {
				t.Fatalf("kind = %v, want a placeholder", fragment.Kind)
			}
			if fragment.Name != testCase.want {
				t.Errorf("placeholder name = %q, want %q", fragment.Name, testCase.want)
			}
		})
	}
}

func TestCheckoutCarriesReaderFidelity(t *testing.T) {
	step := checkoutStep(selfCheckout())
	step.Fidelity = diag.FidelityApproximated
	out := runCheckout(t, checkoutPipeline(step), loadCheckoutLock(t))
	disposition := out.Outcomes[0].Disposition
	if disposition.Kind != "emitted" || disposition.Fidelity != diag.FidelityApproximated {
		t.Errorf("disposition = %+v, want emitted/approximated", disposition)
	}
	if len(out.Outcomes[0].Diagnostics) != 0 {
		t.Errorf("diagnostics = %v, want none (the reader recorded the loss)", out.Outcomes[0].Diagnostics)
	}
}

func TestCheckoutSkipsClaimedIDs(t *testing.T) {
	pipeline := checkoutPipeline(checkoutStep(selfCheckout()))
	id := QualifyID("step", "build", "step-1")
	out, err := Run(pipeline, fakeMapper{concern: Checkout, ids: []string{id}}, checkoutMapper{lock: loadCheckoutLock(t)})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(out.Outcomes) != 1 || out.Outcomes[0].Disposition.Kind != "dropped" {
		t.Errorf("outcomes = %v, want the earlier claim only", out.Outcomes)
	}
	for _, fragment := range out.Fragments {
		if len(fragment.Steps) != 0 {
			t.Errorf("claimed step contributed a fragment: %v", fragment)
		}
	}
}

func TestCheckoutIgnoresOtherSteps(t *testing.T) {
	out, err := Run(newPipeline("ci").withJob("build", "s1").build(), checkoutMapper{lock: loadCheckoutLock(t)})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(out.Outcomes) != 0 || len(out.Fragments[0].Steps) != 0 {
		t.Errorf("run step claimed: %v", out)
	}
}
