// Package engine orchestrates the conversion stages. It performs no file or
// network access: every external input is a parameter or an injected
// interface.
package engine

import (
	"context"
	"errors"
	"fmt"

	"github.com/HarnageaGabriel/trasloco/internal/catalog"
	"github.com/HarnageaGabriel/trasloco/internal/convert"
	"github.com/HarnageaGabriel/trasloco/internal/diag"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/azurepipelines/normalize"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/azurepipelines/parse"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/azurepipelines/resolve"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/githubactions/emit"
	"github.com/HarnageaGabriel/trasloco/internal/ir"
	"github.com/HarnageaGabriel/trasloco/internal/naming"
	"github.com/HarnageaGabriel/trasloco/internal/redact"
)

// ConvertOptions is the caller policy of one conversion.
type ConvertOptions struct {
	// Templates loads template files for the resolver. Nil means every
	// template reference is reported as a diagnostic.
	Templates resolve.Source
	// Actions is the resolved GitHub Actions lock handed to the emitter.
	Actions catalog.ActionsLock
	// Emit is the emitter policy; Emit.Strict is the --strict policy.
	Emit emit.Options
	// RepositoryType selects provider-default triggers.
	RepositoryType normalize.RepositoryType
	// Redactor scrubs diagnostics. Nil disables redaction.
	Redactor *redact.Redactor
}

// ConvertResult is the outcome of one conversion.
type ConvertResult struct {
	// File is the emitted workflow file, or nil when none was produced.
	File *emit.File
	// Report is the conversion report; it is always populated on a nil error.
	Report convert.Report
}

// Convert runs parse, resolve, normalize, validate, emit and report for one
// input. Ordinary input problems are diagnostics in the report; the error is
// only for cancellation or an inconsistent report (an internal defect).
func Convert(ctx context.Context, path string, data []byte, options ConvertOptions) (ConvertResult, error) {
	collector := diag.NewCollector(diag.WithRedactor(options.Redactor))

	pipeline, err := frontEnd(ctx, path, data, options, collector)
	if err != nil {
		return ConvertResult{}, err
	}
	var pre []diag.Diagnostic
	pre = append(pre, collector.List()...)

	var namer emit.Naming
	if pipeline != nil {
		n, nerr := naming.New(pipeline, naming.DefaultPolicy())
		if nerr != nil {
			pre = append(pre, diag.MustNew("TRL-EMIT-0002", diag.WithSource(diag.Source{File: path})))
			pipeline = nil
		} else {
			namer = n
		}
	}
	emitCollector := diag.NewCollector(diag.WithRedactor(options.Redactor))
	result := emit.Emit(pipeline, options.Actions, namer, options.Emit, emitCollector)

	input := convert.Input{
		Path:        path,
		Strict:      options.Emit.Strict && strictSuppressed(result),
		Diagnostics: pre,
		Result:      result,
	}
	out := ConvertResult{}
	if len(result.Files) > 0 {
		file := result.Files[0]
		out.File = &file
		input.Output = file.Path
	}
	report, err := convert.New([]convert.Input{input})
	if err != nil {
		return ConvertResult{}, fmt.Errorf("engine: %w", err)
	}
	out.Report = report
	return out, nil
}

// frontEnd runs parse, resolve, normalize and validate. It returns a nil
// pipeline when any stage reported an error.
func frontEnd(ctx context.Context, path string, data []byte, options ConvertOptions, collector *diag.Collector) (*ir.Pipeline, error) {
	root := parse.Source(path, data, collector)
	if hasError(collector.List()) {
		return nil, nil
	}
	source := options.Templates
	if source == nil {
		source = noTemplates{}
	}
	resolved, err := resolve.Resolve(ctx, root, source, resolve.Options{Collector: collector, RootPath: path})
	if err != nil {
		// The expansion limit is an input problem: TRL-TPL-0003 is already collected.
		if errors.Is(err, resolve.ErrExpansionLimit) {
			return nil, nil
		}
		return nil, fmt.Errorf("engine: resolve: %w", err)
	}
	if resolved == nil || hasError(collector.List()) {
		return nil, nil
	}
	pipeline, err := normalize.Pipeline(ctx, resolved, normalize.Options{
		Collector:      collector,
		RepositoryType: options.RepositoryType,
		SourceText: func(file string) ([]byte, bool) {
			if file == path {
				return data, true
			}
			return nil, false
		},
	})
	if err != nil {
		return nil, fmt.Errorf("engine: normalize: %w", err)
	}
	if pipeline == nil || hasError(collector.List()) {
		return nil, nil
	}
	findings := ir.Validate(pipeline, options.Redactor)
	for _, finding := range findings {
		collector.Add(finding)
	}
	if hasError(findings) {
		return nil, nil
	}
	return pipeline, nil
}

func hasError(diagnostics []diag.Diagnostic) bool {
	for _, d := range diagnostics {
		if d.Severity == diag.SeverityError {
			return true
		}
	}
	return false
}

// strictSuppressed reports that the emitter itself refused the file under
// --strict: its pipeline note is the only outcome that says so. An internal
// defect (TRL-EMIT-0002) or a pipeline without jobs also yields no file, but
// neither is a strict suppression.
func strictSuppressed(result emit.Result) bool {
	for _, d := range result.Diagnostics {
		if d.Code == "TRL-EMIT-0001" && d.Message == "Options.Strict refused the placeholder workflow file" {
			return true
		}
	}
	return false
}

// noTemplates rejects every template load.
type noTemplates struct{}

func (noTemplates) Open(context.Context, string, string) ([]byte, diag.Source, error) {
	return nil, diag.Source{}, errors.New("template loading is not available")
}
