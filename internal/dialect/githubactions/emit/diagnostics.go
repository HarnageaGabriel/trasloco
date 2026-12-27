package emit

import (
	"github.com/HarnageaGabriel/trasloco/internal/diag"
	"github.com/HarnageaGabriel/trasloco/internal/ir"
)

// The unsupported-node matrix assigns every IR job feature and step kind a
// disposition and the diagnostic code that states the loss (emit-gha.md 5.1).
// The switches enumerate the whole IR vocabulary; an unknown value keeps the
// manual-conversion rule, so a node is never dropped silently (2.3).

// jobFeatureKinds is every present out-of-scope job feature of emit-gha.md
// 1.2, in master-table order. The matrix test walks it so a new feature cannot
// be added without a rule.
var jobFeatureKinds = []string{
	"concurrency",
	"container",
	"deployment",
	"matrix",
	"outputs",
	"permissions",
	"services",
	"uses",
}

// stepKinds is every IR step payload kind (internal/ir/types.go). The matrix
// test walks it so a new kind cannot be added without a rule.
var stepKinds = []ir.StepKind{
	ir.StepRun,
	ir.StepCheckout,
	ir.StepArtifactPublish,
	ir.StepArtifactRestore,
	ir.StepCache,
	ir.StepAction,
	ir.StepSetOutput,
	ir.StepSetEnv,
	ir.StepSetPipelineVar,
	ir.StepAddPath,
	ir.StepMask,
	ir.StepAnnotate,
	ir.StepRaw,
}

// jobFeatureRule returns the disposition and diagnostic of one present
// out-of-scope job feature (emit-gha.md 5.1, job features row). A container,
// service, matrix, deployment, output or reusable call changes where, how
// often or how protected the job runs, so it placeholders the job; a token
// grant is dropped (INV-02).
func jobFeatureRule(feature string) featureRule {
	switch feature {
	case "permissions":
		return featureRule{DispositionDropped, permissionWideningCode, diag.FidelityApproximated}
	case "concurrency", "container", "deployment", "matrix", "outputs", "services", "uses":
		return featureRule{DispositionPlaceholder, manualConversionCode, diag.FidelityNeedsManual}
	default:
		return featureRule{DispositionPlaceholder, manualConversionCode, diag.FidelityNeedsManual}
	}
}

// stepKindRule returns the disposition and diagnostic of one IR step kind no
// mapper concern claimed (emit-gha.md 5.1, 5.6 rule 3). An action step needs
// its catalog (TRL-CAT-0001); every other kind is a manual conversion.
func stepKindRule(kind ir.StepKind) featureRule {
	switch kind {
	case ir.StepAction:
		return featureRule{DispositionPlaceholder, actionTaskCode, diag.FidelityNeedsManual}
	case ir.StepRun, ir.StepCheckout, ir.StepArtifactPublish,
		ir.StepArtifactRestore, ir.StepCache, ir.StepSetOutput, ir.StepSetEnv,
		ir.StepSetPipelineVar, ir.StepAddPath, ir.StepMask, ir.StepAnnotate,
		ir.StepRaw:
		return featureRule{DispositionPlaceholder, manualConversionCode, diag.FidelityNeedsManual}
	default:
		return featureRule{DispositionPlaceholder, manualConversionCode, diag.FidelityNeedsManual}
	}
}
