package modernize

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strings"

	"github.com/HarnageaGabriel/trasloco/internal/catalog"
	"github.com/HarnageaGabriel/trasloco/internal/diag"
)

// Vector is one modernization specification vector.
type Vector struct {
	ID, Input, Output string
	Diagnostics       []VectorDiagnostic
	Task              string
}

// VectorDiagnostic is the stable diagnostic projection in a vector report.
type VectorDiagnostic struct {
	Code   string         `json:"code"`
	At     string         `json:"at"`
	Params map[string]any `json:"params"`
}

// VectorFailure identifies a vector that did not match the specification.
type VectorFailure struct {
	Task    string `json:"task"`
	Vector  string `json:"vector"`
	Message string `json:"message"`
}

// VectorReport summarizes a vector run.
type VectorReport struct {
	Valid    bool            `json:"valid"`
	Total    int             `json:"total"`
	Passed   int             `json:"passed"`
	Failures []VectorFailure `json:"failures"`
}

// LoadVectors parses the MODV table in the modernization specification.
func LoadVectors(data []byte) ([]Vector, error) {
	_, section, found := strings.Cut(string(data), "## 10. Test vectors\n")
	if !found {
		return nil, fmt.Errorf("modernization specification has no test vectors")
	}
	section = strings.SplitN(section, "## 11.", 2)[0]
	row := regexp.MustCompile("(?m)^\\| (MODV-[0-9]+) \\| `([^`]+)` \\| (.*?)<br>diags: (.*?) \\| ")
	decode := strings.NewReplacer(`\n`, "\n", `\r`, "\r", `\|`, "|")
	vectors := make([]Vector, 0, 95)
	seen := make(map[string]bool)
	for _, match := range row.FindAllStringSubmatch(section, -1) {
		id := match[1]
		if seen[id] {
			return nil, fmt.Errorf("duplicate vector %s", id)
		}
		seen[id] = true
		input := decode.Replace(match[2])
		output := input
		if match[3] != "unchanged" {
			if !strings.HasPrefix(match[3], "`") || !strings.HasSuffix(match[3], "`") {
				return nil, fmt.Errorf("%s invalid output cell", id)
			}
			output = decode.Replace(strings.Trim(match[3], "`"))
		}
		var diagnostics []VectorDiagnostic
		if err := json.Unmarshal([]byte(strings.ReplaceAll(match[4], "`", "")), &diagnostics); err != nil {
			return nil, fmt.Errorf("%s: %w", id, err)
		}
		task := ""
		if taskMatch := regexp.MustCompile(`(?m)^\s*- task: ['"]?([^'"\s]+)`).FindStringSubmatch(input); len(taskMatch) == 2 {
			task = taskMatch[1]
		}
		vectors = append(vectors, Vector{ID: id, Input: input, Output: output, Diagnostics: diagnostics, Task: task})
	}
	for i := 1; i <= 95; i++ {
		id := fmt.Sprintf("MODV-%03d", i)
		if !seen[id] {
			return nil, fmt.Errorf("missing vector %s", id)
		}
	}
	return vectors, nil
}

// RunVectors executes vectors through the production rewrite engine.
func RunVectors(ctx context.Context, cat *catalog.Catalog, vectors []Vector) VectorReport {
	report := VectorReport{Total: len(vectors), Failures: []VectorFailure{}}
	for _, vector := range vectors {
		out, gotDiagnostics, _, err := Rewrite(ctx, []byte(vector.Input), "vector.yml", cat)
		message := ""
		if err != nil {
			message = err.Error()
		} else if !bytes.Equal(out, []byte(vector.Output)) {
			message = fmt.Sprintf("output mismatch: got %q", out)
		} else if got := projectVectorDiagnostics(gotDiagnostics); !equalVectors(got, vector.Diagnostics) {
			message = fmt.Sprintf("diagnostics mismatch: got %v", got)
		}
		if message == "" {
			report.Passed++
		} else {
			report.Failures = append(report.Failures, VectorFailure{Task: vector.Task, Vector: vector.ID, Message: message})
		}
	}
	report.Valid = len(report.Failures) == 0
	return report
}

func projectVectorDiagnostics(ds []diag.Diagnostic) []VectorDiagnostic {
	result := make([]VectorDiagnostic, 0, len(ds))
	for _, d := range ds {
		at := ""
		if d.Source != nil {
			at = fmt.Sprintf("%d:%d", d.Source.Line, d.Source.Col)
		}
		result = append(result, VectorDiagnostic{Code: d.Code, At: at, Params: d.Params})
	}
	return result
}

func equalVectors(left, right []VectorDiagnostic) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i].Code != right[i].Code || left[i].At != right[i].At || !reflect.DeepEqual(left[i].Params, right[i].Params) {
			return false
		}
	}
	return true
}
