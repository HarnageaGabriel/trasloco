package mapping

import (
	"time"

	"github.com/HarnageaGabriel/trasloco/internal/dialect/githubactions/emit/model"
	"github.com/HarnageaGabriel/trasloco/internal/ir"
)

func init() { Register(stepOptionsMapper{}) }

// stepOptionsMapper owns the StepOptions concern (emit-gha.md sections 5.6,
// 5.11). The job and step nodes are already claimed by the Runners and Steps
// concerns, so this mapper never claims an ID: it only decorates the fragment
// of an emitted node with timeout-minutes and continue-on-error, keyed by the
// same qualified node ID so the fragment merge keeps one step or job.
//
// A zero or absent duration is omitted, never turned into an Azure or GitHub
// default (section 5.11, T6). The reader-materialized hosted 60-minute default
// therefore arrives as an ordinary 1h duration and becomes timeout-minutes:
// 60. A remainder rounds up to whole minutes (the approximation is recorded by
// the concern that owns the node disposition).
type stepOptionsMapper struct{}

func (stepOptionsMapper) Concern() Concern { return StepOptions }

func (stepOptionsMapper) Map(pipeline *ir.Pipeline, claimed func(string) bool) Result {
	var result Result
	for _, job := range pipeline.Jobs {
		jobID := QualifyID("job", job.ID)
		// Decorating a placeholder job is harmless: the emitter drops every
		// fragment inside a placeholder job body (issue #121).
		if claimed(jobID) {
			if minutes := timeoutMinutes(job.Timeout); minutes != 0 || job.AllowFailure {
				result.Fragment.Jobs = append(result.Fragment.Jobs, JobFragment{
					Node:  jobID,
					JobID: job.ID,
					Job:   modelJobOptions(minutes, job.AllowFailure),
				})
			}
		}
		for _, step := range job.Steps {
			id := QualifyID("step", job.ID, step.ID)
			// An unclaimed step stays the emitter's placeholder; decorating it
			// would render a step with no run or uses.
			if !claimed(id) {
				continue
			}
			if minutes := timeoutMinutes(step.Timeout); minutes != 0 || step.ContinueOnError {
				result.Fragment.Steps = append(result.Fragment.Steps, StepFragment{
					Node:   id,
					JobID:  job.ID,
					StepID: step.ID,
					Step:   modelStepOptions(minutes, step.ContinueOnError),
				})
			}
		}
	}
	return result
}

// timeoutMinutes turns an IR duration into whole GitHub minutes, rounding a
// positive remainder up (emit-gha.md 5.11). A zero or absent duration is
// omitted so the emitter never invents an Azure or GitHub default.
func timeoutMinutes(duration *ir.Duration) int {
	if duration == nil || duration.Duration <= 0 {
		return 0
	}
	return int((duration.Duration + time.Minute - 1) / time.Minute)
}

// modelJobOptions renders the job-level option scalars. AllowFailure is the
// Azure spelling of GitHub's continue-on-error.
func modelJobOptions(minutes int, allowFailure bool) model.Job {
	return model.Job{TimeoutMinutes: minutes, ContinueOnError: allowFailure}
}

// modelStepOptions renders the step-level option scalars.
func modelStepOptions(minutes int, continueOnError bool) model.Step {
	return model.Step{TimeoutMinutes: minutes, ContinueOnError: continueOnError}
}
