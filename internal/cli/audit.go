package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	catalogdata "github.com/HarnageaGabriel/trasloco/catalog"
	"github.com/HarnageaGabriel/trasloco/internal/catalog"
	"github.com/HarnageaGabriel/trasloco/internal/diag"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/azurepipelines/modernize"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/githubactions/emit"
	"github.com/HarnageaGabriel/trasloco/internal/engine"
	"github.com/HarnageaGabriel/trasloco/internal/source/localfs"
	"github.com/spf13/cobra"
)

type auditFile struct {
	Path      string         `json:"path"`
	Convert   auditConvert   `json:"convert"`
	Modernize auditModernize `json:"modernize"`
	Error     string         `json:"error,omitempty"`
}
type auditConvert struct {
	Emitted         bool     `json:"emitted"`
	Approximated    int      `json:"approximated"`
	Placeholders    int      `json:"placeholders"`
	RequiredSecrets []string `json:"requiredSecrets"`
}
type auditModernize struct {
	RetiredTasks []modernize.Finding `json:"retiredTasks"`
}
type auditTotals struct {
	Files           int      `json:"files"`
	Emitted         int      `json:"emitted"`
	Approximated    int      `json:"approximated"`
	Placeholders    int      `json:"placeholders"`
	RetiredTasks    int      `json:"retiredTasks"`
	Failed          int      `json:"failed"`
	RequiredSecrets []string `json:"requiredSecrets"`
}
type auditReport struct {
	SchemaVersion int         `json:"schemaVersion"`
	Files         []auditFile `json:"files"`
	Totals        auditTotals `json:"totals"`
	Readiness     string      `json:"readiness"`
}

func newAuditCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use: "audit <dir>", Short: "Assess local Azure Pipelines migration readiness offline",
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error { return runAudit(cmd.Context(), a, args[0]) },
	}
}

func runAudit(ctx context.Context, a *app, root string) error {
	files, err := localfs.Scan(ctx, root)
	if err != nil {
		return WithExitCode(ExitError, fmt.Errorf("audit: %w", err))
	}
	collector := diag.NewCollector(diag.WithRedactor(a.io.Redactor))
	cat, err := catalog.Load(ctx, catalogdata.FS, collector)
	if err != nil {
		return fmt.Errorf("load catalog: %w", err)
	}
	report := auditReport{SchemaVersion: 1, Files: make([]auditFile, 0, len(files))}
	secretNames := map[string]bool{}
	allEmitted := true
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if file.Err != nil {
			report.Files = append(report.Files, auditFile{Path: file.Path, Convert: auditConvert{RequiredSecrets: []string{}}, Modernize: auditModernize{RetiredTasks: []modernize.Finding{}}, Error: file.Err.Error()})
			report.Totals.Files++
			report.Totals.Failed++
			allEmitted = false
			continue
		}
		converted, err := engine.Convert(ctx, file.Path, file.Data, engine.ConvertOptions{
			Actions: catalog.ActionsLock{Actions: cat.Actions},
			Emit:    emit.Options{}, Redactor: a.io.Redactor,
		})
		if err != nil {
			report.Files = append(report.Files, auditFile{Path: file.Path, Convert: auditConvert{RequiredSecrets: []string{}}, Modernize: auditModernize{RetiredTasks: []modernize.Finding{}}, Error: err.Error()})
			report.Totals.Files++
			report.Totals.Failed++
			allEmitted = false
			continue
		}
		findings, diagnostics := modernize.Scan(file.Path, file.Data, cat)
		if parseErr := auditParseError(diagnostics); parseErr != "" {
			report.Files = append(report.Files, auditFile{Path: file.Path, Convert: auditConvert{RequiredSecrets: []string{}}, Modernize: auditModernize{RetiredTasks: []modernize.Finding{}}, Error: parseErr})
			report.Totals.Files++
			report.Totals.Failed++
			allEmitted = false
			continue
		}
		secrets := append([]string{}, converted.Report.RequiredSecrets...)
		if findings == nil {
			findings = []modernize.Finding{}
		}
		cf := auditConvert{Emitted: converted.File != nil, Approximated: converted.Report.Totals.Approximated, Placeholders: converted.Report.Totals.Placeholders, RequiredSecrets: secrets}
		if !cf.Emitted {
			allEmitted = false
		}
		for _, name := range secrets {
			secretNames[name] = true
		}
		report.Files = append(report.Files, auditFile{Path: file.Path, Convert: cf, Modernize: auditModernize{RetiredTasks: findings}})
		report.Totals.Files++
		if cf.Emitted {
			report.Totals.Emitted++
		}
		report.Totals.Approximated += cf.Approximated
		report.Totals.Placeholders += cf.Placeholders
		report.Totals.RetiredTasks += len(findings)
	}
	for name := range secretNames {
		report.Totals.RequiredSecrets = append(report.Totals.RequiredSecrets, name)
	}
	if report.Totals.RequiredSecrets == nil {
		report.Totals.RequiredSecrets = []string{}
	}
	// Required secret names are small and deterministic; the per-file report is already sorted.
	sort.Strings(report.Totals.RequiredSecrets)
	report.Readiness = auditReadiness(allEmitted, report.Totals.Placeholders, report.Totals.Approximated, report.Totals.RetiredTasks, len(report.Totals.RequiredSecrets))
	if err := writeAuditReport(a, report); err != nil {
		return err
	}
	if report.Totals.Failed > 0 {
		code := ExitError
		if report.Totals.Failed < report.Totals.Files {
			code = ExitPartial
		}
		return WithExitCode(code, fmt.Errorf("audit: %d file(s) failed", report.Totals.Failed))
	}
	return nil
}

func auditParseError(diagnostics []diag.Diagnostic) string {
	for _, diagnostic := range diagnostics {
		if diagnostic.Severity == diag.SeverityError && strings.Contains(strings.ToUpper(diagnostic.Code), "PARSE") {
			return diagnostic.Code + ": unparsable YAML"
		}
	}
	return ""
}

func auditReadiness(allEmitted bool, placeholders, approximated, retiredTasks, secrets int) string {
	if !allEmitted || placeholders > 0 || secrets > 0 {
		return "blocked"
	}
	if approximated > 0 || retiredTasks > 0 {
		return "needs-review"
	}
	return "ready"
}

func writeAuditReport(a *app, report auditReport) error {
	if a.output == OutputJSON || a.output == OutputJSONL {
		enc := json.NewEncoder(a.io.Out)
		enc.SetEscapeHTML(false)
		if a.output == OutputJSON {
			enc.SetIndent("", "  ")
		}
		return enc.Encode(report)
	}
	_, err := fmt.Fprintf(a.io.Out, "Audit: %s\nFiles: %d; emitted: %d; approximated: %d; placeholders: %d; retired tasks: %d; required secrets: %d\nReadiness: %s\n", report.Readiness, report.Totals.Files, report.Totals.Emitted, report.Totals.Approximated, report.Totals.Placeholders, report.Totals.RetiredTasks, len(report.Totals.RequiredSecrets), report.Readiness)
	if err != nil {
		return err
	}
	for _, file := range report.Files {
		if _, err := fmt.Fprintf(a.io.Out, "%s: emitted=%t approximated=%d placeholders=%d retired=%d secrets=%d\n", file.Path, file.Convert.Emitted, file.Convert.Approximated, file.Convert.Placeholders, len(file.Modernize.RetiredTasks), len(file.Convert.RequiredSecrets)); err != nil {
			return err
		}
	}
	return nil
}
