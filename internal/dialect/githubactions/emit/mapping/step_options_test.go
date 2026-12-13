package mapping

import (
	"testing"
	"time"

	"github.com/HarnageaGabriel/trasloco/internal/diag"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/githubactions/emit/model"
	"github.com/HarnageaGabriel/trasloco/internal/ir"
)

// TestStepOptionsMap decorates a claimed job and step with timeout-minutes and
// continue-on-error, rounding a positive remainder up (emit-gha.md 5.11) and
// recording the two approximations as node diagnostics.
func TestStepOptionsMap(t *testing.T) {
	pipeline := newPipeline("ci").withJob("build", "s1").build()
	job := &pipeline.Jobs[0]
	job.Timeout = &ir.Duration{Duration: 90 * time.Second}
	job.AllowFailure = true
	step := &job.Steps[0]
	step.Timeout = &ir.Duration{Duration: 61 * time.Second}
	step.ContinueOnError = true

	result := stepOptionsMapper{}.Map(pipeline, func(string) bool { return true })

	if len(result.Outcomes) != 0 {
		t.Fatalf("outcomes = %d, want none: the concern decorates claimed nodes", len(result.Outcomes))
	}
	if len(result.Fragment.Jobs) != 1 {
		t.Fatalf("job fragments = %d, want 1", len(result.Fragment.Jobs))
	}
	wantJob := model.Job{TimeoutMinutes: 2, ContinueOnError: true}
	if got := result.Fragment.Jobs[0]; got.Node != "job:build" ||
		got.Job.TimeoutMinutes != wantJob.TimeoutMinutes || got.Job.ContinueOnError != wantJob.ContinueOnError {
		t.Errorf("job fragment = %+v, want node job:build and %+v", got, wantJob)
	}
	if len(result.Fragment.Steps) != 1 {
		t.Fatalf("step fragments = %d, want 1", len(result.Fragment.Steps))
	}
	wantStep := model.Step{TimeoutMinutes: 2, ContinueOnError: true}
	if got := result.Fragment.Steps[0]; got.Node != "step:build/s1" || got.Step != wantStep {
		t.Errorf("step fragment = %+v, want node step:build/s1 and %+v", got, wantStep)
	}
	if len(result.NodeDiagnostics) != 2 {
		t.Fatalf("node diagnostics = %+v, want one for job:build and one for step:build/s1", result.NodeDiagnostics)
	}
	// The job carries both the rounding and the allowFailure approximation.
	if got := result.NodeDiagnostics[0]; got.Node != "job:build" || len(got.Diagnostics) != 2 {
		t.Errorf("job diagnostics = %+v, want two TRL-CONV-0001 for job:build", got)
	}
	if got := result.NodeDiagnostics[1]; got.Node != "step:build/s1" || len(got.Diagnostics) != 1 {
		t.Errorf("step diagnostics = %+v, want one TRL-CONV-0001 for step:build/s1", got)
	}
	for _, nodeDiagnostics := range result.NodeDiagnostics {
		for _, finding := range nodeDiagnostics.Diagnostics {
			if finding.Code != approximationCode || finding.Fidelity == nil || *finding.Fidelity != diag.FidelityApproximated {
				t.Errorf("%s finding = %+v, want TRL-CONV-0001 approximated", nodeDiagnostics.Node, finding)
			}
		}
	}
}

// TestStepOptionsExactWithoutDiagnostics checks that whole-minute durations and
// the same-name continue-on-error behavior record no approximation.
func TestStepOptionsExactWithoutDiagnostics(t *testing.T) {
	pipeline := newPipeline("ci").withJob("build", "s1").build()
	pipeline.Jobs[0].Timeout = &ir.Duration{Duration: time.Hour}
	pipeline.Jobs[0].Steps[0].Timeout = &ir.Duration{Duration: 5 * time.Minute}
	pipeline.Jobs[0].Steps[0].ContinueOnError = true

	result := stepOptionsMapper{}.Map(pipeline, func(string) bool { return true })

	if len(result.NodeDiagnostics) != 0 {
		t.Errorf("node diagnostics = %+v, want none for exact whole minutes", result.NodeDiagnostics)
	}
}

// TestStepOptionsSkipsUnclaimed checks that without a claim the concern leaves
// the emitter's placeholder untouched.
func TestStepOptionsSkipsUnclaimed(t *testing.T) {
	pipeline := newPipeline("ci").withJob("build", "s1").build()
	pipeline.Jobs[0].Timeout = &ir.Duration{Duration: time.Hour}
	pipeline.Jobs[0].Steps[0].ContinueOnError = true

	result := stepOptionsMapper{}.Map(pipeline, func(string) bool { return false })

	if len(result.Fragment.Jobs) != 0 || len(result.Fragment.Steps) != 0 {
		t.Errorf("fragments = %+v, want none for unclaimed nodes", result.Fragment)
	}
}

// TestTimeoutMinutes covers the whole-minute rounding of emit-gha.md 5.11.
func TestTimeoutMinutes(t *testing.T) {
	cases := []struct {
		name     string
		duration *ir.Duration
		want     int
	}{
		{"absent", nil, 0},
		{"zero", &ir.Duration{}, 0},
		{"sub-minute rounds up", &ir.Duration{Duration: 30 * time.Second}, 1},
		{"exact minute", &ir.Duration{Duration: time.Minute}, 1},
		{"remainder rounds up", &ir.Duration{Duration: 61 * time.Second}, 2},
		{"whole hour", &ir.Duration{Duration: time.Hour}, 60},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := timeoutMinutes(tc.duration); got != tc.want {
				t.Errorf("timeoutMinutes(%v) = %d, want %d", tc.duration, got, tc.want)
			}
		})
	}
}

// TestStepOptionsNoDoubleClaim runs the option concern after the node owners:
// the decoration must not claim an ID the Runners or Steps concern already own.
func TestStepOptionsNoDoubleClaim(t *testing.T) {
	pipeline := newPipeline("ci").withJob("build", "s1").build()
	pipeline.Jobs[0].Runner = ir.RunnerReq{Image: "ubuntu-22.04"}
	pipeline.Jobs[0].Timeout = &ir.Duration{Duration: time.Hour}
	pipeline.Jobs[0].Steps[0].Run = &ir.RunStep{Script: "echo x", Shell: "bash"}
	pipeline.Jobs[0].Steps[0].Timeout = &ir.Duration{Duration: 5 * time.Minute}

	if _, err := Run(pipeline, runnersMapper{}, stepsMapper{}, stepOptionsMapper{}); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// TestStepOptionsRunAttachesApproximations checks Run merges the decorating
// concern's diagnostics into the outcome of each emitted node it decorates.
func TestStepOptionsRunAttachesApproximations(t *testing.T) {
	pipeline := newPipeline("ci").withJob("build", "s1").build()
	pipeline.Jobs[0].Runner = ir.RunnerReq{Image: "ubuntu-22.04"}
	pipeline.Jobs[0].AllowFailure = true
	pipeline.Jobs[0].Timeout = &ir.Duration{Duration: 90 * time.Second}
	pipeline.Jobs[0].Steps[0].Run = &ir.RunStep{Script: "echo x", Shell: "bash"}
	pipeline.Jobs[0].Steps[0].Timeout = &ir.Duration{Duration: 61 * time.Second}

	out, err := Run(pipeline, runnersMapper{}, stepsMapper{}, stepOptionsMapper{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	counts := map[string]int{}
	for _, outcome := range out.Outcomes {
		for _, finding := range outcome.Diagnostics {
			if finding.Code == approximationCode {
				counts[outcome.Disposition.ID]++
			}
		}
	}
	if counts["job:build"] != 2 {
		t.Errorf("job:build TRL-CONV-0001 = %d, want 2 (rounding and allowFailure): %v", counts["job:build"], out.Outcomes)
	}
	if counts["step:build/s1"] != 1 {
		t.Errorf("step:build/s1 TRL-CONV-0001 = %d, want 1 (rounding): %v", counts["step:build/s1"], out.Outcomes)
	}
}

// TestStepOptionsSkipsPlaceholderDiagnostics checks a placeholder job renders
// none of the decorated fields, so its approximation is not reported.
func TestStepOptionsSkipsPlaceholderDiagnostics(t *testing.T) {
	pipeline := newPipeline("ci").withJob("build", "s1").build()
	pipeline.Jobs[0].AllowFailure = true

	out, err := Run(pipeline, runnersMapper{}, stepsMapper{}, stepOptionsMapper{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	for _, outcome := range out.Outcomes {
		if outcome.Disposition.ID != "job:build" {
			continue
		}
		if outcome.Disposition.Kind != "placeholder" {
			t.Fatalf("job:build kind = %q, want placeholder", outcome.Disposition.Kind)
		}
		for _, finding := range outcome.Diagnostics {
			if finding.Code == approximationCode {
				t.Errorf("placeholder job reported an approximation: %+v", finding)
			}
		}
		return
	}
	t.Fatal("no job:build outcome")
}
