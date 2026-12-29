package plan

import (
	"strings"
	"testing"
)

const validPlan = `{"schemaVersion":1,"toolVersion":"1.4.2","catalogVersion":"2026.10.0","namePolicyVersion":"trasloco-name-v1","configurationDigest":"sha256:c","sourceSnapshot":{"objects":[{"resourceRef":"s","stableId":"1","revision":"r","contentDigest":"sha256:o"}]},"targetPreconditions":[{"resourceRef":"t","existence":"present","etag":"e","branch":"main","branchSha":"sha"}]}`

func TestParseRejectsDuplicatesUnknownAndTrailing(t *testing.T) {
	for _, input := range []string{`{"schemaVersion":1,"schemaVersion":1}`, strings.Replace(validPlan, `"toolVersion":"1.4.2"`, `"toolVersion":"1.4.2","extra":1`, 1), validPlan + ` {}`} {
		if _, err := Parse([]byte(input)); err == nil {
			t.Fatalf("Parse(%q) accepted", input)
		}
	}
}

func TestDigestIsJCS(t *testing.T) {
	a := validPlan
	b := strings.Replace(a, `{"schemaVersion":1,`, "{\n  \"targetPreconditions\":", 1)
	_ = b
	da, err := DigestJSON([]byte(a))
	if err != nil {
		t.Fatal(err)
	}
	formatted := `{
 "targetPreconditions":[{"resourceRef":"t","existence":"present","etag":"e","branch":"main","branchSha":"sha"}],
 "sourceSnapshot":{"objects":[{"resourceRef":"s","stableId":"1","revision":"r","contentDigest":"sha256:o"}]},
 "configurationDigest":"sha256:c","namePolicyVersion":"trasloco-name-v1","catalogVersion":"2026.10.0","toolVersion":"1.4.2","schemaVersion":1}`
	db, err := DigestJSON([]byte(formatted))
	if err != nil {
		t.Fatal(err)
	}
	if da != db {
		t.Fatalf("digests differ: %s %s", da, db)
	}
}

func TestDigestSortsUnorderedPreconditions(t *testing.T) {
	a, err := Parse([]byte(validPlan))
	if err != nil {
		t.Fatal(err)
	}
	b := a
	b.SourceSnapshot.Objects = append([]SourceObject(nil), a.SourceSnapshot.Objects...)
	b.TargetPreconditions = append([]TargetPrecondition(nil), a.TargetPreconditions...)
	a.SourceSnapshot.Objects = append(a.SourceSnapshot.Objects, SourceObject{ResourceRef: "a", StableID: "1", Revision: "r", ContentDigest: "sha256:a"})
	b.SourceSnapshot.Objects = append(b.SourceSnapshot.Objects, SourceObject{ResourceRef: "a", StableID: "1", Revision: "r", ContentDigest: "sha256:a"})
	da, err := a.Digest()
	if err != nil {
		t.Fatal(err)
	}
	db, err := b.Digest()
	if err != nil {
		t.Fatal(err)
	}
	if da != db {
		t.Fatalf("equivalent plans differ: %s %s", da, db)
	}
	b.SourceSnapshot.Objects[0], b.SourceSnapshot.Objects[1] = b.SourceSnapshot.Objects[1], b.SourceSnapshot.Objects[0]
	db2, err := b.Digest()
	if err != nil {
		t.Fatal(err)
	}
	if da != db2 {
		t.Fatalf("source order changed digest: %s %s", da, db2)
	}
}

func TestComparePreconditions(t *testing.T) {
	a, err := Parse([]byte(validPlan))
	if err != nil {
		t.Fatal(err)
	}
	b := a
	b.TargetPreconditions = append([]TargetPrecondition(nil), a.TargetPreconditions...)
	b.TargetPreconditions[0].BranchSHA = "changed"
	d := ComparePreconditions(a, b)
	if len(d) != 1 || d[0].Code != "TRL-PLAN-0002" {
		t.Fatalf("unexpected drift: %#v", d)
	}
}
