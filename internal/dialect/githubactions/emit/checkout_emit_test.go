package emit

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"strings"
	"testing"

	goyaml "go.yaml.in/yaml/v3"

	shippedcatalog "github.com/HarnageaGabriel/trasloco/catalog"
	"github.com/HarnageaGabriel/trasloco/internal/catalog"
	"github.com/HarnageaGabriel/trasloco/internal/diag"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/azurepipelines/normalize"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/azurepipelines/parse"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/githubactions/emit/mapping"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/githubactions/emit/model"
	"github.com/HarnageaGabriel/trasloco/internal/ir"
	"github.com/google/go-cmp/cmp"
)

// checkoutEmitSpecPath locates the specification from the package directory.
const checkoutEmitSpecPath = "../../../../docs/spec/emit-gha.md"

// checkoutEmitVector is one checkout EMITV body of section 7.4.
type checkoutEmitVector struct {
	id  string
	ado string
	gha string
}

// loadCheckoutEmitVectors loads the EMITV-045/046/047 bodies of section 7.4.
func loadCheckoutEmitVectors(t *testing.T) []checkoutEmitVector {
	t.Helper()
	data, err := os.ReadFile(checkoutEmitSpecPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	start := strings.Index(text, "### 7.4 Steps, shells and checkout")
	end := strings.Index(text, "### 7.5 ")
	if start < 0 || end < 0 || end <= start {
		t.Fatal("checkout vector section not found in emit-gha.md")
	}
	var vectors []checkoutEmitVector
	for _, block := range strings.Split(text[start:end], "#### EMITV-")[1:] {
		id := "EMITV-" + block[:3]
		if id != "EMITV-045" && id != "EMITV-046" && id != "EMITV-047" {
			continue
		}
		ado := checkoutEmitFence(t, block, "yaml ado")
		gha := checkoutEmitFence(t, block, "yaml gha fragment")
		if ado == "" || gha == "" {
			t.Fatalf("%s: missing ado or gha body", id)
		}
		vectors = append(vectors, checkoutEmitVector{id: id, ado: ado, gha: gha})
	}
	if len(vectors) != 3 {
		t.Fatalf("loaded %d checkout vectors, want 3", len(vectors))
	}
	return vectors
}

// checkoutEmitFence returns the content of the first fenced block with the
// given info string, or "" when the body has none.
func checkoutEmitFence(t *testing.T, body, info string) string {
	t.Helper()
	marker := "```" + info + "\n"
	start := strings.Index(body, marker)
	if start < 0 {
		return ""
	}
	rest := body[start+len(marker):]
	end := strings.Index(rest, "\n```")
	if end < 0 {
		t.Fatalf("unterminated %s block", info)
	}
	return rest[:end]
}

// loadCheckoutEmitLock reads the repository lock the vectors run against
// (emit-gha.md 7.1).
func loadCheckoutEmitLock(t *testing.T) catalog.ActionsLock {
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

// checkoutEmitVersion finds the actions/checkout pin version of the lock,
// case-insensitively in lock slice order (INV-01, INV-03).
func checkoutEmitVersion(t *testing.T, lock catalog.ActionsLock) string {
	t.Helper()
	for _, action := range lock.Actions {
		if strings.EqualFold(action.Name, "actions/checkout") {
			return action.Version
		}
	}
	t.Fatal("repository lock has no actions/checkout entry")
	return ""
}

// TestEmitCheckoutVectorBytes runs the checkout EMITV inputs through the
// reader and the real emit path: the registered mappers (mapping.Dispatch)
// with the checkout mapper pinned to the repository lock. The final emitted
// bytes of every checkout step compare exactly against the normative fragment
// bodies (placeholder pseudo-keys expand to the section 2.5 step, !absent keys
// drop out, uses carries the lock version comment of INV-03). Steps of other
// concerns stay out of the comparison; their keys are not mapped yet.
func TestEmitCheckoutVectorBytes(t *testing.T) {
	lock := loadCheckoutEmitLock(t)
	version := checkoutEmitVersion(t, lock)
	// Checkout diagnostic codes per the vector rows of emit-gha.md 7.4:
	// EMITV-046 documents none, EMITV-047 two TRL-CONV-0003.
	wantCodes := map[string][]string{
		"EMITV-047": {"TRL-CONV-0003", "TRL-CONV-0003"},
	}
	for _, vector := range loadCheckoutEmitVectors(t) {
		t.Run(vector.id, func(t *testing.T) {
			got, pipeline := checkoutEmitRun(t, vector.ado, lock, Options{})
			if len(got.Files) != 1 {
				t.Fatalf("files = %d, want 1 (diagnostics: %v)", len(got.Files), got.Diagnostics)
			}
			data := got.Files[0].Data

			var root goyaml.Node
			if err := goyaml.Unmarshal(data, &root); err != nil {
				t.Fatal(err)
			}
			wantRoot := checkoutEmitYAML(t, vector.gha)
			wantJobs := checkoutEmitLookup(t, wantRoot, "jobs")
			jobKey := wantJobs.Content[0].Value
			gotSteps := checkoutEmitLookup(t, checkoutEmitLookup(t, checkoutEmitLookup(t,
				root.Content[0], "jobs"), jobKey), "steps")
			wantSteps := checkoutEmitLookup(t, checkoutEmitLookup(t, wantJobs, jobKey), "steps")
			irSteps := pipeline.Jobs[0].Steps
			if len(gotSteps.Content) != len(irSteps) || len(wantSteps.Content) != len(irSteps) {
				t.Fatalf("step counts: emitted %d, fragment %d, IR %d",
					len(gotSteps.Content), len(wantSteps.Content), len(irSteps))
			}

			checkouts, wantCheckouts := 0, 0
			checkoutIDs := map[string]bool{}
			for i, step := range irSteps {
				wantStep := wantSteps.Content[i]
				uses := checkoutEmitLookup(t, wantStep, "uses")
				if checkoutEmitLookup(t, wantStep, "placeholder") != nil ||
					(uses != nil && uses.Tag != "!absent") {
					wantCheckouts++
				}
				if step.Kind != ir.StepCheckout {
					continue
				}
				checkouts++
				checkoutIDs[mapping.QualifyID("step", pipeline.Jobs[0].ID, step.ID)] = true
				want := checkoutEmitWantStep(t, wantStep, version)
				wantBytes := checkoutEmitIndent(t, want)
				gotBytes := checkoutEmitRawItem(data, gotSteps, i)
				if !bytes.Equal(gotBytes, wantBytes) {
					t.Errorf("step %d final bytes mismatch:\ngot:\n%s\nwant:\n%s", i, gotBytes, wantBytes)
				}
			}
			if checkouts != wantCheckouts {
				t.Errorf("mapped %d checkout steps, fragment expects %d", checkouts, wantCheckouts)
			}

			var codes []string
			for _, finding := range got.Diagnostics {
				if finding.Resource != nil && finding.Resource.Kind == "step" && checkoutIDs[finding.Resource.Key] {
					codes = append(codes, finding.Code)
				}
			}
			if diff := cmp.Diff(wantCodes[vector.id], codes); diff != "" {
				t.Errorf("checkout diagnostic codes mismatch (-want +got):\n%s", diff)
			}

			if checkoutEmitLookup(t, wantRoot, "permissions") != nil &&
				!bytes.Contains(data, []byte("\npermissions: {}\n")) {
				t.Errorf("top-level deny-all permissions missing from final bytes:\n%s", data)
			}
			for i, wantStep := range wantSteps.Content {
				uses := checkoutEmitLookup(t, wantStep, "uses")
				if uses == nil || uses.Tag != "!absent" {
					continue
				}
				if checkoutEmitLookup(t, gotSteps.Content[i], "uses") != nil {
					t.Errorf("step %d emits uses, fragment asserts !absent:\n%s", i, data)
				}
			}
		})
	}
}

// checkoutEmitRun reads one vector input, runs the registered mappers with the
// checkout mapper pinned to lock, and emits with options.
func checkoutEmitRun(t *testing.T, ado string, lock catalog.ActionsLock, options Options) (Result, *ir.Pipeline) {
	t.Helper()
	parsed := parse.Source("azure-pipelines.yml", []byte(ado), diag.NewCollector())
	pipeline, err := normalize.Pipeline(context.Background(), parsed, normalize.Options{
		RepositoryType: normalize.RepositoryGitHub,
	})
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if len(pipeline.Jobs) != 1 {
		t.Fatalf("jobs = %d, want the single __default job", len(pipeline.Jobs))
	}
	dispatch := func(p *ir.Pipeline) (mapping.Output, error) {
		return mapping.Dispatch(p, lock)
	}
	return emitMapped(pipeline, stubNaming{}, options, nil, dispatch), pipeline
}

func TestEmitDockerCredentialedCommandsFinalWorkflow(t *testing.T) {
	dockerStep := func(id, command string) ir.Step {
		var inputs ir.OrderedMapBuilder[ir.Expr]
		for _, input := range [][2]string{{"command", command}, {"containerRegistry", "acr-service-connection"}, {"repository", "contoso/web"}, {"Dockerfile", "Dockerfile"}, {"tags", "latest"}} {
			inputs.Set(input[0], ir.StringLiteral(input[1]))
		}
		return ir.Step{ID: id, Kind: ir.StepAction, Action: &ir.ActionStep{Provider: "azure-pipelines", Name: "Docker", Version: "2", With: inputs.Build()}}
	}
	pipeline := &ir.Pipeline{
		ID: "ci", Name: "ci", SchemaVersion: ir.SchemaVersion,
		Triggers: []ir.Trigger{{ID: "push", Kind: ir.TriggerPush}}, Stages: []ir.Stage{{ID: "build", Jobs: []string{"build"}}}, Jobs: []ir.Job{{ID: "build", Name: "build", Runner: ir.RunnerReq{Image: "ubuntu-24.04"}, Steps: []ir.Step{
			dockerStep("login", "login"), dockerStep("push", "push"), dockerStep("build-and-push", "buildAndPush"),
		}}},
	}
	result := Emit(pipeline, loadCheckoutEmitLock(t), stubNaming{}, Options{}, nil)
	if len(result.Files) != 1 {
		t.Fatalf("files = %d (diagnostics: %v)", len(result.Files), result.Diagnostics)
	}
	workflow := string(result.Files[0].Data)
	for _, want := range []string{"docker login", "docker push", "docker build", "github.event_name != 'pull_request' && github.event_name != 'pull_request_target'", "DOCKER_PASSWORD: '${{ secrets.", "DOCKER_USERNAME: '${{ secrets."} {
		if !strings.Contains(workflow, want) {
			t.Errorf("final workflow missing %q:\n%s", want, workflow)
		}
	}
	if strings.Contains(workflow, "run: secrets.") || strings.Contains(workflow, "docker login secrets.") {
		t.Errorf("final workflow exposes a secret in run:\n%s", workflow)
	}
}

// TestEmitCheckoutMissingLock covers the EMITV-081 property: a lock without
// actions/checkout turns the checkout step into a TRL-CAT-0003 placeholder, so
// no uses line is written, and the file is still produced unless Strict.
func TestEmitCheckoutMissingLock(t *testing.T) {
	var ado string
	for _, vector := range loadCheckoutEmitVectors(t) {
		if vector.id == "EMITV-046" {
			ado = vector.ado
		}
	}
	if ado == "" {
		t.Fatal("EMITV-046 vector not found")
	}
	got, pipeline := checkoutEmitRun(t, ado, catalog.ActionsLock{}, Options{})
	if len(got.Files) != 1 {
		t.Fatalf("files = %d, want 1 without Strict (diagnostics: %v)", len(got.Files), got.Diagnostics)
	}
	checkoutID := ""
	for _, job := range pipeline.Jobs {
		for _, step := range job.Steps {
			if step.Kind == ir.StepCheckout {
				checkoutID = mapping.QualifyID("step", job.ID, step.ID)
			}
		}
	}
	if checkoutID == "" {
		t.Fatal("EMITV-046 has no checkout step")
	}
	missing := false
	for _, finding := range got.Diagnostics {
		if finding.Resource != nil && finding.Resource.Key == checkoutID && finding.Code == "TRL-CAT-0003" {
			missing = true
		}
	}
	if !missing {
		t.Errorf("no TRL-CAT-0003 for %s (diagnostics: %v)", checkoutID, got.Diagnostics)
	}
	placeholder := false
	for _, disposition := range got.Dispositions {
		if disposition.ID == checkoutID && disposition.Kind == DispositionPlaceholder {
			placeholder = true
		}
	}
	if !placeholder {
		t.Errorf("checkout disposition is not a placeholder: %+v", got.Dispositions)
	}
	data := got.Files[0].Data
	if bytes.Contains(data, []byte("uses: actions/checkout")) {
		t.Errorf("missing lock still emits a uses line:\n%s", data)
	}
	if !bytes.Contains(data, []byte("manual conversion required (TRL-CAT-0003)")) {
		t.Errorf("placeholder step missing:\n%s", data)
	}

	strict, _ := checkoutEmitRun(t, ado, catalog.ActionsLock{}, Options{Strict: true})
	if len(strict.Files) != 0 {
		t.Errorf("Strict files = %d, want none", len(strict.Files))
	}
}

// TestEmitCheckoutWithoutPayload covers a checkout step whose IR payload is
// missing: the checkout mapper neither panics nor drops it, so the emitter
// renders the section 2.5 placeholder with TRL-CONV-0003.
func TestEmitCheckoutWithoutPayload(t *testing.T) {
	pipeline := &ir.Pipeline{
		ID:            "ci",
		Name:          "ci",
		SchemaVersion: ir.SchemaVersion,
		Jobs: []ir.Job{{
			ID:     "build",
			Name:   "build",
			Runner: ir.RunnerReq{Image: "ubuntu-24.04"},
			Steps:  []ir.Step{{ID: "co", Name: "co", Kind: ir.StepCheckout}},
		}},
	}
	got := Emit(pipeline, loadCheckoutEmitLock(t), stubNaming{}, Options{}, nil)
	if len(got.Files) != 1 {
		t.Fatalf("files = %d, want 1 (diagnostics: %v)", len(got.Files), got.Diagnostics)
	}
	if !bytes.Contains(got.Files[0].Data, []byte("manual conversion required (TRL-CONV-0003)")) {
		t.Errorf("checkout without payload did not become a placeholder:\n%s", got.Files[0].Data)
	}
	id := mapping.QualifyID("step", "build", "co")
	placeholder := false
	for _, disposition := range got.Dispositions {
		if disposition.ID == id && disposition.Kind == DispositionPlaceholder {
			placeholder = true
		}
	}
	if !placeholder {
		t.Errorf("step %s is not a placeholder: %+v", id, got.Dispositions)
	}
	finding := false
	for _, diagnostic := range got.Diagnostics {
		if diagnostic.Resource != nil && diagnostic.Resource.Key == id && diagnostic.Code == "TRL-CONV-0003" {
			finding = true
		}
	}
	if !finding {
		t.Errorf("no TRL-CONV-0003 for %s (diagnostics: %v)", id, got.Diagnostics)
	}
}

// checkoutEmitYAML parses one YAML document into its root mapping node.
func checkoutEmitYAML(t *testing.T, text string) *goyaml.Node {
	t.Helper()
	var doc goyaml.Node
	if err := goyaml.Unmarshal([]byte(text), &doc); err != nil {
		t.Fatalf("parse YAML: %v", err)
	}
	return doc.Content[0]
}

// checkoutEmitLookup returns the value of one mapping key, or nil.
func checkoutEmitLookup(t *testing.T, node *goyaml.Node, key string) *goyaml.Node {
	t.Helper()
	if node == nil || node.Kind != goyaml.MappingNode {
		t.Fatalf("lookup %q on a non-mapping node", key)
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}
	return nil
}

// checkoutEmitWantStep builds the expected step node of one checkout fragment
// step: a placeholder pseudo-key expands to the section 2.5 step with the
// fragment code; otherwise the fragment keys stay in order, !absent keys drop
// out and uses carries the lock version comment (INV-03).
func checkoutEmitWantStep(t *testing.T, wantStep *goyaml.Node, version string) *goyaml.Node {
	t.Helper()
	if code := checkoutEmitLookup(t, wantStep, "placeholder"); code != nil {
		step := model.Step{
			Shell: "bash",
			Run: "echo \"::error::trasloco: manual conversion required (" + code.Value + ")\"\n" +
				"exit 1\n",
		}
		if name := checkoutEmitLookup(t, wantStep, "name"); name != nil && name.Tag != "!absent" {
			step.Name = name.Value
		}
		node, err := encodeStruct(step)
		if err != nil {
			t.Fatal(err)
		}
		return node
	}
	kept := checkoutEmitStripAbsent(wantStep)
	for i := 0; i+1 < len(kept.Content); i += 2 {
		if kept.Content[i].Value == "uses" {
			kept.Content[i+1].LineComment = version
		}
	}
	return kept
}

// checkoutEmitStripAbsent copies one fragment node without the !absent keys
// (emit-gha.md 7.1) at any depth.
func checkoutEmitStripAbsent(node *goyaml.Node) *goyaml.Node {
	switch node.Kind {
	case goyaml.MappingNode:
		kept := &goyaml.Node{Kind: goyaml.MappingNode, Tag: node.Tag}
		for i := 0; i+1 < len(node.Content); i += 2 {
			key, value := node.Content[i], node.Content[i+1]
			if value.Tag == "!absent" {
				continue
			}
			kept.Content = append(kept.Content, key, checkoutEmitStripAbsent(value))
		}
		return kept
	case goyaml.SequenceNode:
		kept := &goyaml.Node{Kind: goyaml.SequenceNode, Tag: node.Tag}
		for _, item := range node.Content {
			kept.Content = append(kept.Content, checkoutEmitStripAbsent(item))
		}
		return kept
	default:
		return node
	}
}

// checkoutEmitIndent renders one expected step with the emitter's own encoder
// and shifts it to the step item indentation of the final file (steps of the
// single job sit six spaces deep).
func checkoutEmitIndent(t *testing.T, step *goyaml.Node) []byte {
	t.Helper()
	data, err := encodeDocument(model.Seq(step))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(data), "\n")
	for i, line := range lines {
		if line != "" {
			lines[i] = "      " + line
		}
	}
	return []byte(strings.Join(lines, "\n"))
}

// checkoutEmitRawItem cuts the exact bytes of one emitted step item out of the
// final file. Steps are the last block of these vectors, so the last item runs
// to the end of the file.
func checkoutEmitRawItem(data []byte, steps *goyaml.Node, index int) []byte {
	lines := strings.Split(string(data), "\n")
	start := steps.Content[index].Line - 1
	end := len(lines)
	if index+1 < len(steps.Content) {
		end = steps.Content[index+1].Line - 1
	}
	raw := strings.Join(lines[start:end], "\n")
	if end != len(lines) {
		raw += "\n"
	}
	return []byte(raw)
}
