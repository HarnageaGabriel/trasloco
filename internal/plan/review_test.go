package plan

import (
	"strings"
	"testing"
)

func TestParseRejectsEscapedSecret(t *testing.T) {
	_, err := Parse([]byte(`{"toolVersion":"\u0063anary-secret-value"}`), "canary-secret-value")
	if err == nil || err.Error() != "TRL-PLAN-0006: plan contains forbidden content" {
		t.Fatalf("err = %v", err)
	}
}

func TestCompareReportsSnapshotDigestDrift(t *testing.T) {
	a := Plan{ToolVersion: "1.0.0", SourceSnapshot: SourceSnapshot{Digest: "sha256:a"}}
	b := Plan{ToolVersion: "1.0.0", SourceSnapshot: SourceSnapshot{Digest: "sha256:b"}}
	drift := ComparePreconditions(a, b)
	if len(drift) != 1 || drift[0].Code != "TRL-PLAN-0001" {
		t.Fatalf("drift = %v", drift)
	}
}

func TestParseRejectsDuplicatesAndUnknownSchema(t *testing.T) {
	object := validPlan[strings.Index(validPlan, `{"resourceRef":"s"`):strings.Index(validPlan, `]},"targetPreconditions"`)]
	//trasloco:unordered-ok each case is independent
	for name, tc := range map[string]struct{ input, want string }{
		"duplicate source": {strings.Replace(validPlan, object, object+","+object, 1), "duplicate"},
		"schema version":   {strings.Replace(validPlan, `"schemaVersion":1`, `"schemaVersion":2`, 1), "TRL-PLAN-0004"},
	} {
		if _, err := Parse([]byte(tc.input)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}
