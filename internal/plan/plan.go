// Package plan models the immutable, secret-free plan preconditions.
package plan

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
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
	Objects []SourceObject `json:"objects"`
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
func Parse(data []byte) (Plan, error) {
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
	if err := validateRequired(raw); err != nil {
		return p, err
	}
	d = json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&p); err != nil {
		return p, fmt.Errorf("plan: invalid fields: %w", err)
	}
	if p.SchemaVersion != CurrentSchemaVersion {
		return p, fmt.Errorf("plan: unsupported schemaVersion %d", p.SchemaVersion)
	}
	if p.ToolVersion == "" || p.CatalogVersion == "" || p.NamePolicyVersion == "" || p.ConfigurationDigest == "" {
		return p, errors.New("plan: required metadata is missing")
	}
	for i, o := range p.SourceSnapshot.Objects {
		if o.ResourceRef == "" || o.StableID == "" || o.Revision == "" || o.ContentDigest == "" {
			return p, fmt.Errorf("plan: sourceSnapshot.objects[%d] is incomplete", i)
		}
	}
	for i, t := range p.TargetPreconditions {
		if t.ResourceRef == "" || (t.Existence != "present" && t.Existence != "absent") {
			return p, fmt.Errorf("plan: targetPreconditions[%d] is invalid", i)
		}
		if t.PreconditionKind != "" && t.PreconditionKind != "etag" && t.PreconditionKind != "digest" {
			return p, fmt.Errorf("plan: targetPreconditions[%d] has invalid preconditionKind", i)
		}
	}
	return p, nil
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
	if planned.CatalogVersion != actual.CatalogVersion || planned.NamePolicyVersion != actual.NamePolicyVersion || !sameToolMajorMinor(planned.ToolVersion, actual.ToolVersion) {
		out = append(out, Drift{"TRL-PLAN-0003", "", "plan metadata"})
	}
	pm, am := sourceMap(planned.SourceSnapshot.Objects), sourceMap(actual.SourceSnapshot.Objects)
	for k, p := range pm {
		a, ok := am[k]
		if !ok || p != a {
			out = append(out, Drift{"TRL-PLAN-0001", k, "source"})
		}
	}
	for k := range am {
		if _, ok := pm[k]; !ok {
			out = append(out, Drift{"TRL-PLAN-0001", k, "source"})
		}
	}
	pt, at := targetMap(planned.TargetPreconditions), targetMap(actual.TargetPreconditions)
	for k, p := range pt {
		a, ok := at[k]
		if !ok || p != a {
			out = append(out, Drift{"TRL-PLAN-0002", k, "target"})
		}
	}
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
	pa := strings.Split(strings.TrimPrefix(a, "v"), ".")
	pb := strings.Split(strings.TrimPrefix(b, "v"), ".")
	return len(pa) >= 2 && len(pb) >= 2 && pa[0] == pb[0] && pa[1] == pb[1]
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
	switch x := v.(type) {
	case nil:
		return []byte("null"), nil
	case bool:
		if x {
			return []byte("true"), nil
		}
		return []byte("false"), nil
	case string:
		return jsonString(x), nil
	case json.Number:
		return []byte(jcsNumber(x)), nil
	case []any:
		var b bytes.Buffer
		b.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				b.WriteByte(',')
			}
			c, err := canonical(e)
			if err != nil {
				return nil, err
			}
			b.Write(c)
		}
		b.WriteByte(']')
		return b.Bytes(), nil
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return utf16Less(keys[i], keys[j]) })
		var b bytes.Buffer
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			b.Write(jsonString(k))
			b.WriteByte(':')
			c, err := canonical(x[k])
			if err != nil {
				return nil, err
			}
			b.Write(c)
		}
		b.WriteByte('}')
		return b.Bytes(), nil
	default:
		data, err := json.Marshal(x)
		if err != nil {
			return nil, err
		}
		d := json.NewDecoder(bytes.NewReader(data))
		d.UseNumber()
		var y any
		if err = d.Decode(&y); err != nil {
			return nil, err
		}
		return canonical(y)
	}
}

func jsonString(s string) []byte {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	_ = e.Encode(s)
	return bytes.TrimSuffix(b.Bytes(), []byte{'\n'})
}

func utf16Less(a, b string) bool {
	x, y := utf16.Encode([]rune(a)), utf16.Encode([]rune(b))
	for i := 0; i < len(x) && i < len(y); i++ {
		if x[i] != y[i] {
			return x[i] < y[i]
		}
	}
	return len(x) < len(y)
}

func jcsNumber(n json.Number) string {
	f, err := strconv.ParseFloat(string(n), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return string(n)
	}
	if f == 0 {
		return "0"
	}
	s := strconv.FormatFloat(f, 'e', -1, 64)
	parts := strings.Split(s, "e")
	mant := parts[0]
	exp, _ := strconv.Atoi(parts[1])
	sign := ""
	if strings.HasPrefix(mant, "-") {
		sign, mant = "-", mant[1:]
	}
	digits := strings.ReplaceAll(mant, ".", "")
	point := strings.Index(mant, ".")
	if point < 0 {
		point = len(mant)
	}
	point += exp
	if point >= -6 && point < 21 {
		if point <= 0 {
			return sign + "0." + strings.Repeat("0", -point) + digits
		}
		if point >= len(digits) {
			return sign + digits + strings.Repeat("0", point-len(digits))
		}
		return sign + digits[:point] + "." + digits[point:]
	}
	return sign + mant + "e" + func() string {
		if exp >= 0 {
			return "+" + strconv.Itoa(exp)
		}
		return strconv.Itoa(exp)
	}()
}
