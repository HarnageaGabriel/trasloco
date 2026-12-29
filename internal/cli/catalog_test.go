package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	catalogdata "github.com/HarnageaGabriel/trasloco/catalog"
	"github.com/HarnageaGabriel/trasloco/internal/diag"
)

func TestCatalogLintInvalidFixtures(t *testing.T) {
	tests := map[string]func(fstest.MapFS){
		"missing file": func(fsys fstest.MapFS) { delete(fsys, "azure-pipelines/tasks.generated.yaml") },
		"duplicate entry": func(fsys fstest.MapFS) {
			data := string(fsys["azure-pipelines/modernize.yaml"].Data)
			start := strings.Index(data, "  - task:")
			if start < 0 {
				t.Fatal("modernization fixture has no two entries")
			}
			rest := data[start+len("  - task:"):]
			end := strings.Index(rest, "\n  - task:")
			if end < 0 {
				t.Fatal("modernization fixture has no second entry")
			}
			end += start + len("  - task:")
			entry := data[start:end]
			fsys["azure-pipelines/modernize.yaml"] = &fstest.MapFile{Data: []byte(data + entry)}
		},
		"invalid program": func(fsys fstest.MapFS) {
			data := string(fsys["azure-pipelines/modernize.yaml"].Data)
			data = strings.Replace(data, "program: ", "program: \"rename kind mode\" # ", 1)
			fsys["azure-pipelines/modernize.yaml"] = &fstest.MapFile{Data: []byte(data)}
		},
	}
	for name, mutate := range tests {
		for _, format := range []string{OutputText, OutputJSON} {
			t.Run(name+"/"+format, func(t *testing.T) {
				fsys := catalogLintFixture(t)
				mutate(fsys)
				var out, errOut bytes.Buffer
				a := &app{io: IO{Out: &out, Err: &errOut}, output: format}
				err := runCatalogLintFS(context.Background(), a, fsys)
				if got := CodeFor(err); got != ExitError {
					t.Fatalf("exit code = %d, want %d", got, ExitError)
				}
				if format == OutputJSON {
					var report struct {
						Valid       bool              `json:"valid"`
						Diagnostics []diag.Diagnostic `json:"diagnostics"`
					}
					if err := json.Unmarshal(out.Bytes(), &report); err != nil {
						t.Fatalf("invalid JSON output: %v\n%s", err, out.String())
					}
					if report.Valid || !hasCatalogDiagnostic(report.Diagnostics) {
						t.Fatalf("unexpected JSON report: %s", out.String())
					}
				} else if !strings.Contains(errOut.String(), "TRL-CAT-0005") {
					t.Fatalf("text output lacks TRL-CAT-0005: %s", errOut.String())
				}
			})
		}
	}
}

func catalogLintFixture(t *testing.T) fstest.MapFS {
	t.Helper()
	fsys := fstest.MapFS{}
	for _, name := range []string{
		"azure-pipelines/tasks.generated.yaml",
		"azure-pipelines/tasks.retirement.yaml",
		"azure-pipelines/modernize.yaml",
		"github-actions/actions.lock.yaml",
	} {
		data, err := fs.ReadFile(catalogdata.FS, name)
		if err != nil {
			t.Fatal(err)
		}
		fsys[name] = &fstest.MapFile{Data: data}
	}
	return fsys
}

func hasCatalogDiagnostic(diagnostics []diag.Diagnostic) bool {
	for _, diagnostic := range diagnostics {
		if diagnostic.Code == "TRL-CAT-0005" {
			return true
		}
	}
	return false
}

func TestCatalogSearch(t *testing.T) {
	var out, errOut bytes.Buffer
	a := &app{io: IO{Out: &out, Err: &errOut}, output: OutputJSON}
	if err := runCatalogSearch(context.Background(), a, "AndroidSigning@2"); err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), `{"name":"AndroidSigning","id":"80f3f6a0-82a6-4a22-ba7a-e5b8c541b9b9","major":2}`+"\n"; got != want {
		t.Fatalf("JSON output = %q, want %q", got, want)
	}

	out.Reset()
	a.output = OutputText
	if err := runCatalogSearch(context.Background(), a, "80F3F6A0-82A6-4A22-BA7A-E5B8C541B9B9@2"); err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "AndroidSigning@2 (80f3f6a0-82a6-4a22-ba7a-e5b8c541b9b9)\n"; got != want {
		t.Fatalf("text output = %q, want %q", got, want)
	}
}

func TestCatalogSearchNoMatch(t *testing.T) {
	a := &app{io: IO{Out: new(bytes.Buffer), Err: new(bytes.Buffer)}, output: OutputText}
	err := runCatalogSearchFS(context.Background(), a, catalogLintFixture(t), "Missing")
	if CodeFor(err) != ExitError || err.Error() != `catalog search: no task matched "Missing"` {
		t.Fatalf("error = %v, code = %d", err, CodeFor(err))
	}
}

func TestCatalogSearchPreservesContextErrors(t *testing.T) {
	tests := []struct {
		name string
		ctx  context.Context
		want error
	}{
		{name: "canceled", ctx: canceledContext(), want: context.Canceled},
		{name: "deadline exceeded", ctx: deadlineExceededContext(), want: context.DeadlineExceeded},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &app{io: IO{Out: new(bytes.Buffer), Err: new(bytes.Buffer)}, output: OutputText}
			err := runCatalogSearchFS(tt.ctx, a, catalogLintFixture(t), "AndroidSigning@2")
			if !errors.Is(err, tt.want) {
				t.Fatalf("error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestCatalogCoverageFixture(t *testing.T) {
	var out, errOut bytes.Buffer
	a := &app{io: IO{Out: &out, Err: &errOut}, output: OutputJSON}
	if err := runCatalogCoverageFS(context.Background(), a, catalogdata.FS); err != nil {
		t.Fatal(err)
	}
	var report struct {
		Totals struct {
			Total, Convert, Modernize, Manual, Unsupported int
		} `json:"totals"`
		Tasks []struct {
			Name, Disposition string
			Major             int
		} `json:"tasks"`
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if got, want := report.Totals, struct{ Total, Convert, Modernize, Manual, Unsupported int }{224, 10, 10, 24, 180}; got != want {
		t.Fatalf("coverage totals = %#v, want %#v", got, want)
	}
	if got, want := report.Tasks[0], struct {
		Name, Disposition string
		Major             int
	}{"AndroidSigning", "manual", 2}; got != want {
		t.Fatalf("first coverage task = %#v, want %#v", got, want)
	}
	if got, want := report.Tasks[len(report.Tasks)-1], struct {
		Name, Disposition string
		Major             int
	}{"Xcode", "unsupported", 5}; got != want {
		t.Fatalf("last coverage task = %#v, want %#v", got, want)
	}

	out.Reset()
	a.output = OutputText
	if err := runCatalogCoverageFS(context.Background(), a, catalogdata.FS); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "total: 224; convert: 10; modernize: 10; manual: 24; unsupported: 180\nAndroidSigning@2: manual\n") {
		t.Fatalf("unexpected coverage text prefix: %q", out.String()[:min(len(out.String()), 120)])
	}
}

func canceledContext() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

func deadlineExceededContext() context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 0)
	cancel()
	return ctx
}
