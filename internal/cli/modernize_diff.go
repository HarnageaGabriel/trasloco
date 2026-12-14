package cli

import (
	"github.com/HarnageaGabriel/trasloco/internal/diag"
	rudiff "github.com/rogpeppe/go-internal/diff"
)

// hasSelfCheckFailure reports whether a rewrite was rejected by its self-check.
func hasSelfCheckFailure(diagnostics []diag.Diagnostic) bool {
	for _, d := range diagnostics {
		if d.Code == "TRL-INT-0002" {
			return true
		}
	}
	return false
}

// unifiedModernizeDiff renders the rewrite of one file as a git-style unified
// diff with a/ and b/ prefixes so it can be applied with `git apply -p1` from
// the directory the paths are relative to.
func unifiedModernizeDiff(path string, old, updated []byte) []byte {
	return rudiff.Diff("a/"+path, old, "b/"+path, updated)
}
