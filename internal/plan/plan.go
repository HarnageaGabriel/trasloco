// Package plan models the immutable, secret-free plan preconditions.
package plan

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/HarnageaGabriel/trasloco/internal/ir"
	"github.com/HarnageaGabriel/trasloco/internal/redact"
	"golang.org/x/mod/semver"
)

const (
	// CurrentSchemaVersion is the only plan schema accepted by this package.
	CurrentSchemaVersion = 1
	// MaxInputSize bounds untrusted plan input before parsing.
	MaxInputSize = 1 << 20
)

// Plan is the immutable, secret-free declaration of planned preconditions.
type Plan struct {
	SchemaVersion       int                  `json:"schemaVersion"`
	ToolVersion         string               `json:"toolVersion"`
	CatalogVersion      string               `json:"catalogVersion"`
	NamePolicyVersion   string               `json:"namePolicyVersion"`
	ConfigurationDigest string               `json:"configurationDigest"`
	SourceSnapshot      SourceSnapshot       `json:"sourceSnapshot"`
	TargetPreconditions []TargetPrecondition `json:"targetPreconditions"`
}

// SourceSnapshot contains the source objects used to produce a plan.
type SourceSnapshot struct {
	Algorithm string         `json:"algorithm"`
	Digest    string         `json:"digest"`
	Objects   []SourceObject `json:"objects"`
}

// SourceObject is the stable source tuple used for staleness checks.
type SourceObject struct {
	ResourceRef   string `json:"resourceRef"`
	StableID      string `json:"stableId"`
	Revision      string `json:"revision"`
	ContentDigest string `json:"contentDigest"`
}

// TargetPrecondition records the target state required before mutation.
type TargetPrecondition struct {
	ResourceRef      string `json:"resourceRef"`
	Existence        string `json:"existence"`
	ETag             string `json:"etag,omitempty"`
	Branch           string `json:"branch,omitempty"`
	BranchSHA        string `json:"branchSha,omitempty"`
	PreconditionKind string `json:"preconditionKind,omitempty"`
}

// Drift describes one source, target, or plan-metadata mismatch.
type Drift struct{ Code, ResourceRef, Field string }

// Parse strictly parses a current-version plan JSON document.
func Parse(data []byte, secretValues ...string) (Plan, error) {
	var p Plan
	if len(data) == 0 || len(data) > MaxInputSize {
		return p, fmt.Errorf("plan: input exceeds %d bytes", MaxInputSize)
	}
	if !utf8.Valid(data) {
		return p, errors.New("plan: invalid UTF-8")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	raw, err := decodeStrict(d)
	if err != nil {
		return p, fmt.Errorf("plan: invalid JSON: %w", err)
	}
	if err := ensureEOF(d); err != nil {
		return p, err
	}
	// Match decoded strings, so that JSON escapes cannot hide a secret.
	redactor := redact.New()
	for _, secret := range secretValues {
		redactor.Add(secret)
	}
	if containsSecret(raw, redactor, secretValues) {
		return p, errors.New("TRL-PLAN-0006: plan contains forbidden content")
	}
	if err := validateRequired(raw); err != nil {
		return p, err
	}
	d = json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&p); err != nil {
		return p, fmt.Errorf("plan: invalid fields: %w", err)
	}
	if p.SchemaVersion != CurrentSchemaVersion {
		return p, fmt.Errorf("TRL-PLAN-0004: unsupported schemaVersion %d; re-create the plan with this version of trasloco", p.SchemaVersion)
	}
	if p.ToolVersion == "" || p.CatalogVersion == "" || p.NamePolicyVersion == "" || !isSHA256Digest(p.ConfigurationDigest) {
		return p, errors.New("plan: required metadata is missing")
	}
	if !semver.IsValid(normalizeSemver(p.ToolVersion)) {
		return p, errors.New("plan: toolVersion must be semantic-version text")
	}
	if p.SourceSnapshot.Algorithm != "sha256" || !isSHA256Digest(p.SourceSnapshot.Digest) {
		return p, errors.New("plan: sourceSnapshot has invalid SHA-256 algorithm or digest")
	}
	seen := map[[2]string]bool{}
	for i, o := range p.SourceSnapshot.Objects {
		key := [2]string{o.ResourceRef, o.StableID}
		if seen[key] {
			return p, fmt.Errorf("plan: sourceSnapshot.objects[%d] is a duplicate", i)
		}
		seen[key] = true
		if o.ResourceRef == "" || o.StableID == "" || o.Revision == "" || !isSHA256Digest(o.ContentDigest) {
			return p, fmt.Errorf("plan: sourceSnapshot.objects[%d] is incomplete", i)
		}
	}
	targets := map[string]bool{}
	for i, t := range p.TargetPreconditions {
		if targets[t.ResourceRef] {
			return p, fmt.Errorf("plan: targetPreconditions[%d] is a duplicate", i)
		}
		targets[t.ResourceRef] = true
		if t.ResourceRef == "" || (t.Existence != "present" && t.Existence != "absent") {
			return p, fmt.Errorf("plan: targetPreconditions[%d] is invalid", i)
		}
		if t.PreconditionKind != "" && t.PreconditionKind != "etag" && t.PreconditionKind != "digest" {
			return p, fmt.Errorf("plan: targetPreconditions[%d] has invalid preconditionKind", i)
		}
	}
	return p, nil
}

func containsSecret(value any, redactor *redact.Redactor, secrets []string) bool {
	switch v := value.(type) {
	case string:
		for _, secret := range secrets {
			if secret != "" && strings.Contains(v, secret) {
				return true
			}
		}
		return redactor.Contains(v)
	case []any:
		for _, item := range v {
			if containsSecret(item, redactor, secrets) {
				return true
			}
		}
	case map[string]any:
		//trasloco:unordered-ok only a boolean result depends on it
		for key, item := range v {
			if containsSecret(key, redactor, secrets) || containsSecret(item, redactor, secrets) {
				return true
			}
		}
	}
	return false
}

// CanonicalJSON returns the RFC 8785 JSON representation of the plan.
func (p Plan) CanonicalJSON() ([]byte, error) {
	p.SourceSnapshot.Objects = append([]SourceObject(nil), p.SourceSnapshot.Objects...)
	p.TargetPreconditions = append([]TargetPrecondition(nil), p.TargetPreconditions...)
	sort.Slice(p.SourceSnapshot.Objects, func(i, j int) bool {
		a, b := p.SourceSnapshot.Objects[i], p.SourceSnapshot.Objects[j]
		if a.ResourceRef != b.ResourceRef {
			return a.ResourceRef < b.ResourceRef
		}
		return a.StableID < b.StableID
	})
	sort.Slice(p.TargetPreconditions, func(i, j int) bool {
		return p.TargetPreconditions[i].ResourceRef < p.TargetPreconditions[j].ResourceRef
	})
	return canonical(p)
}

// Digest returns the SHA-256 digest of the plan's RFC 8785 representation.
func (p Plan) Digest() (string, error) {
	b, err := p.CanonicalJSON()
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(b)
	return "sha256:" + fmt.Sprintf("%x", h[:]), nil
}

// DigestJSON parses data and returns its canonical plan digest.
func DigestJSON(data []byte) (string, error) {
	p, err := Parse(data)
	if err != nil {
		return "", err
	}
	return p.Digest()
}

// ComparePreconditions returns deterministic drift diagnostics for two plans.
func ComparePreconditions(planned, actual Plan) []Drift {
	var out []Drift
	if planned.CatalogVersion != actual.CatalogVersion || planned.NamePolicyVersion != actual.NamePolicyVersion || planned.ConfigurationDigest != actual.ConfigurationDigest || !sameToolMajorMinor(planned.ToolVersion, actual.ToolVersion) {
		out = append(out, Drift{"TRL-PLAN-0003", "", "plan metadata"})
	}
	if planned.SourceSnapshot.Digest != actual.SourceSnapshot.Digest || planned.SourceSnapshot.Algorithm != actual.SourceSnapshot.Algorithm {
		out = append(out, Drift{"TRL-PLAN-0001", "", "source snapshot"})
	}
	pm, am := sourceMap(planned.SourceSnapshot.Objects), sourceMap(actual.SourceSnapshot.Objects)
	//trasloco:unordered-ok the drift list is sorted before return
	for k, p := range pm {
		a, ok := am[k]
		if !ok || p != a {
			out = append(out, Drift{"TRL-PLAN-0001", k, "source"})
		}
	}
	//trasloco:unordered-ok the drift list is sorted before return
	for k := range am {
		if _, ok := pm[k]; !ok {
			out = append(out, Drift{"TRL-PLAN-0001", k, "source"})
		}
	}
	pt, at := targetMap(planned.TargetPreconditions), targetMap(actual.TargetPreconditions)
	//trasloco:unordered-ok the drift list is sorted before return
	for k, p := range pt {
		a, ok := at[k]
		if !ok || p != a {
			out = append(out, Drift{"TRL-PLAN-0002", k, "target"})
		}
	}
	//trasloco:unordered-ok the drift list is sorted before return
	for k := range at {
		if _, ok := pt[k]; !ok {
			out = append(out, Drift{"TRL-PLAN-0002", k, "target"})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Code != out[j].Code {
			return out[i].Code < out[j].Code
		}
		return out[i].ResourceRef < out[j].ResourceRef
	})
	return out
}

func sameToolMajorMinor(a, b string) bool {
	a, b = normalizeSemver(a), normalizeSemver(b)
	return semver.IsValid(a) && semver.IsValid(b) && semver.MajorMinor(a) == semver.MajorMinor(b)
}

func normalizeSemver(value string) string { return "v" + strings.TrimPrefix(value, "v") }

func isSHA256Digest(value string) bool {
	if len(value) != len("sha256:")+64 || !strings.HasPrefix(value, "sha256:") {
		return false
	}
	for _, c := range value[len("sha256:"):] {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func sourceMap(in []SourceObject) map[string]SourceObject {
	m := make(map[string]SourceObject, len(in))
	for _, v := range in {
		m[v.ResourceRef+"\x00"+v.StableID] = v
	}
	return m
}

func targetMap(in []TargetPrecondition) map[string]TargetPrecondition {
	m := make(map[string]TargetPrecondition, len(in))
	for _, v := range in {
		m[v.ResourceRef] = v
	}
	return m
}

func decodeStrict(d *json.Decoder) (any, error) {
	t, err := d.Token()
	if err != nil {
		return nil, err
	}
	switch x := t.(type) {
	case json.Delim:
		if x == '[' {
			var a []any
			for d.More() {
				v, e := decodeStrict(d)
				if e != nil {
					return nil, e
				}
				a = append(a, v)
			}
			_, err = d.Token()
			return a, err
		}
		if x != '{' {
			return nil, errors.New("unexpected delimiter")
		}
		m := map[string]any{}
		for d.More() {
			key, e := d.Token()
			if e != nil {
				return nil, e
			}
			k, ok := key.(string)
			if !ok {
				return nil, errors.New("object key is not a string")
			}
			if _, exists := m[k]; exists {
				return nil, fmt.Errorf("duplicate key %q", k)
			}
			v, e := decodeStrict(d)
			if e != nil {
				return nil, e
			}
			m[k] = v
		}
		_, err = d.Token()
		return m, err
	default:
		return x, nil
	}
}

func ensureEOF(d *json.Decoder) error {
	if _, err := d.Token(); err != io.EOF {
		if err == nil {
			return errors.New("plan: trailing data")
		}
		return fmt.Errorf("plan: trailing data: %w", err)
	}
	return nil
}

func validateRequired(raw any) error {
	m, ok := raw.(map[string]any)
	if !ok {
		return errors.New("plan: top-level value must be an object")
	}
	for _, key := range []string{"schemaVersion", "toolVersion", "catalogVersion", "namePolicyVersion", "configurationDigest", "sourceSnapshot", "targetPreconditions"} {
		if _, ok := m[key]; !ok {
			return fmt.Errorf("plan: missing required field %q", key)
		}
	}
	snapshot, ok := m["sourceSnapshot"].(map[string]any)
	if !ok {
		return errors.New("plan: sourceSnapshot must be an object")
	}
	for _, key := range []string{"algorithm", "digest", "objects"} {
		if _, ok := snapshot[key]; !ok {
			return fmt.Errorf("plan: sourceSnapshot missing %q", key)
		}
	}
	objects, ok := snapshot["objects"].([]any)
	if !ok {
		return errors.New("plan: sourceSnapshot.objects must be an array")
	}
	for i, item := range objects {
		object, ok := item.(map[string]any)
		if !ok {
			return fmt.Errorf("plan: sourceSnapshot.objects[%d] must be an object", i)
		}
		for _, key := range []string{"resourceRef", "stableId", "revision", "contentDigest"} {
			if _, ok := object[key]; !ok {
				return fmt.Errorf("plan: sourceSnapshot.objects[%d] missing %q", i, key)
			}
		}
	}
	if _, ok := m["targetPreconditions"].([]any); !ok {
		return errors.New("plan: targetPreconditions must be an array")
	}
	return nil
}

func canonical(v any) ([]byte, error) {
	return ir.Canonical(v)
}
