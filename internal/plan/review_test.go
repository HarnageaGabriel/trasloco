package plan

import "testing"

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
