package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf16"

	"github.com/spf13/cobra"

	catalogdata "github.com/HarnageaGabriel/trasloco/catalog"
	"github.com/HarnageaGabriel/trasloco/internal/catalog"
	"github.com/HarnageaGabriel/trasloco/internal/diag"
	"github.com/HarnageaGabriel/trasloco/internal/dialect/azurepipelines/modernize"
)

const retirementURL = "https://learn.microsoft.com/en-us/azure/devops/pipelines/tasks/task-retirement"

type modernizeOptions struct {
	write           bool
	check           bool
	diff            bool
	strict          bool
	format          string
	reposFile       string
	githubOrg       string
	adoOrg          string
	adoProject      string
	includeForks    bool
	includeArchived bool
	maxRepos        int
}

func newModernizeCmd(a *app) *cobra.Command {
	options := modernizeOptions{}
	cmd := &cobra.Command{
		Use:   "modernize [paths...]",
		Short: "Report or rewrite retired Azure Pipelines task versions with fail-closed guards",
		Long: `Find references to Azure Pipelines tasks that Microsoft retired on 2026-11-24
(removed 2027-03-15) in the YAML files under the given paths (default: the
current directory). Nothing is modified unless --write is given.

--write rewrites class A/B tasks with the specification's fail-closed guards;
class C/D tasks are never edited. Rejected rewrites need manual migration.
Unchanged files are not touched.
--diff prints a unified diff of exactly the rewrites --write would make and
touches no files. It is mutually exclusive with --write and reuses the same
rewrite engine, so the preview and a later --write agree.
Symbolic links are skipped. UTF-16 files are reported but not rewritten.
Files are checked for size, mtime and content changes before replacement, but
a race window remains: do not run concurrently with other tools that edit the same files.
Replacement preserves permission bits and attempts uid/gid preservation on Unix
(permission-denied ownership changes are ignored). Unix directories are synced
after rename. ACLs, extended attributes and Windows alternate data streams (ADS)
are not preserved. Windows uses rename because portable in-place writes are not atomic.
Use --write --check to return exit 5 if actionable findings remain afterward.
With --write, every reported line and column refers to the file as it is on
disk after the run: the rewritten file when it was written, the original when
it was not. A step that could not be rewritten and is still reported as a
finding is listed once, with the reason as a note on that finding. If the
rewrite self-check fails, the original file is left untouched and the exit
code is 1.
All report formats, including SARIF, support --write.

Only files that look like Azure Pipelines files are examined; GitHub
workflows, Kubernetes manifests and other YAML are skipped silently.
Directory scans skip .git, node_modules and vendor directories.

UTF-16 files are decoded when they start with a byte order mark, or without
one when their first characters are in the Latin range.

Exit codes: 0 nothing to fix (or --check not given), 5 retired tasks found
with --check (after rewriting with --write), 64 usage error, 1 an I/O or
rewrite self-check failure (or, with
--strict, an Azure Pipelines file has parser errors, including constructs the
parser rejects).

Precedence: exit 1 wins over exit 5. With --check or --write, a discovered file
that cannot be read, decoded, or is too large to scan, or an unreadable
directory, makes the scan incomplete and exits 1. The report still lists every
finding produced.`,
		Args: usageArgs(cobra.ArbitraryArgs),
		RunE: func(cmd *cobra.Command, args []string) error {
			for _, flag := range []string{"github-org", "ado-org", "ado-project"} {
				if cmd.Flags().Changed(flag) && cmd.Flag(flag).Value.String() == "" {
					return usageError(fmt.Errorf("--%s must not be empty", flag))
				}
			}
			switch {
			case options.enumeratesOrg():
				if len(args) != 0 {
					return usageError(errors.New("organization flags cannot be combined with paths"))
				}
				if options.reposFile != "" {
					return usageError(errors.New("organization flags cannot be combined with --repos-file"))
				}
			case options.reposFile != "":
				if len(args) != 0 {
					return usageError(errors.New("--repos-file cannot be combined with paths"))
				}
			case len(args) == 0:
				args = []string{"."}
			}
			return runModernize(cmd.Context(), a, options, args)
		},
	}
	cmd.Flags().BoolVar(&options.check, "check", false, "return exit code 5 when retired tasks are found")
	cmd.Flags().BoolVar(&options.write, "write", false, "rewrite class A/B tasks with fail-closed guards; report steps needing manual migration")
	cmd.Flags().BoolVar(&options.diff, "diff", false, "print a unified diff of the rewrites --write would make; never writes files")
	cmd.Flags().BoolVar(&options.strict, "strict", false, "return exit code 1 when an Azure Pipelines file cannot be parsed")
	cmd.Flags().StringVar(&options.format, "format", "text", "report format: text, json or sarif")
	cmd.Flags().StringVar(&options.reposFile, "repos-file", "", "check repositories listed in a file (one clone URL or GitHub owner/repo per line); read-only")
	cmd.Flags().StringVar(&options.githubOrg, "github-org", "", "check every repository of a GitHub organization (token from GH_TOKEN or GITHUB_TOKEN); read-only")
	cmd.Flags().StringVar(&options.adoOrg, "ado-org", "", "check every Git repository of an Azure DevOps project (token from AZURE_DEVOPS_EXT_PAT); read-only")
	cmd.Flags().StringVar(&options.adoProject, "ado-project", "", "Azure DevOps project for --ado-org")
	cmd.Flags().BoolVar(&options.includeArchived, "include-archived", false, "include archived GitHub repositories")
	cmd.Flags().BoolVar(&options.includeForks, "include-forks", false, "include forked GitHub repositories")
	cmd.Flags().IntVar(&options.maxRepos, "max-repos", 200, "maximum repositories to enumerate per organization")
	return cmd
}

func (o modernizeOptions) enumeratesOrg() bool {
	return o.githubOrg != "" || o.adoOrg != ""
}

// modernizeWarning is a parse problem in an Azure Pipelines file. It never
// changes the exit code unless --strict is given.
type modernizeWarning struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Path     string `json:"path"`
	Line     int    `json:"line"`
	Column   int    `json:"column"`
	Message  string `json:"message"`
}

type modernizeResult struct {
	diagnostics []diag.Diagnostic
	summary     *modernizeSummary
	findings    []modernize.Finding
	warnings    []modernizeWarning
	diffs       [][]byte
	roots       []modernizeRoot
	scanned     int
	skipped     int
}

func (r modernizeResult) actionable() int {
	count := 0
	for _, finding := range r.findings {
		if finding.Actionable() {
			count++
		}
	}
	return count
}

func runModernize(ctx context.Context, a *app, options modernizeOptions, paths []string) error {
	if options.format != "text" && options.format != "json" && options.format != "sarif" {
		return usageError(fmt.Errorf("invalid --format %q (want text, json or sarif)", options.format))
	}
	if options.maxRepos <= 0 {
		return usageError(errors.New("--max-repos must be positive"))
	}
	for flag, value := range map[string]string{"--github-org": options.githubOrg, "--ado-org": options.adoOrg, "--ado-project": options.adoProject} {
		if value != "" {
			if err := validateModernizeOrgValue(value); err != nil {
				return usageError(fmt.Errorf("%s: %w", flag, err))
			}
		}
	}
	if options.githubOrg != "" && options.adoOrg != "" {
		return usageError(errors.New("--github-org cannot be combined with --ado-org"))
	}
	if options.adoOrg != "" && options.adoProject == "" {
		return usageError(errors.New("--ado-org requires --ado-project"))
	}
	if options.adoProject != "" && options.adoOrg == "" {
		return usageError(errors.New("--ado-project requires --ado-org"))
	}
	if options.enumeratesOrg() {
		if options.reposFile != "" {
			return usageError(errors.New("organization flags cannot be combined with --repos-file"))
		}
		if len(paths) != 0 {
			return usageError(errors.New("organization flags cannot be combined with paths"))
		}
		if options.write {
			return usageError(errors.New("--write cannot be used with --github-org or --ado-org"))
		}
		if options.diff {
			return usageError(errors.New("--diff cannot be used with --github-org or --ado-org"))
		}
		return runModernizeRepos(ctx, a, options)
	}
	if options.reposFile != "" {
		if options.write {
			return usageError(errors.New("--write cannot be used with --repos-file"))
		}
		if options.diff {
			return usageError(errors.New("--diff cannot be used with --repos-file"))
		}
		return runModernizeRepos(ctx, a, options)
	}
	if options.diff && options.write {
		return usageError(errors.New("--diff cannot be used with --write"))
	}
	collector := diag.NewCollector(diag.WithRedactor(a.io.Redactor))
	cat, err := catalog.Load(ctx, catalogdata.FS, collector)
	if err != nil {
		return fmt.Errorf("load catalog: %w", err)
	}

	files, notices, pathFailures, failedRoots := pipelineFiles(paths, options.check || options.write || options.diff)
	for _, notice := range notices {
		_, _ = fmt.Fprintf(a.io.Err, "trasloco: warning: %s\n", notice)
	}
	if len(files) == 0 {
		_, _ = fmt.Fprintln(a.io.Err, "trasloco: warning: 0 YAML files scanned")
	}

	var result modernizeResult
	rootStats, rootIndex := modernizeRoots(paths)
	result.roots = rootStats
	for _, root := range failedRoots {
		if index, ok := rootIndex[root]; ok {
			result.roots[index].Unscanned = true
		}
	}
	if options.write {
		result.summary = &modernizeSummary{}
	}
	result, ioFailed, strictFailed, rewriteFailed := scanModernizeFiles(ctx, a, options, cat, files, result, rootIndex, pathFailures)
	if err := ctx.Err(); err != nil {
		return err
	}
	return finishModernize(a, options, result, ioFailed, strictFailed, rewriteFailed)
}

// scanModernizeFiles scans files sequentially and returns the accumulated
// result plus the I/O, strict-mode and rewrite failure counts.
func scanModernizeFiles(ctx context.Context, a *app, options modernizeOptions, cat *catalog.Catalog, files []scanFile, result modernizeResult, rootIndex map[string]int, ioFailed int) (modernizeResult, int, bool, bool) {
	strictFailed := false
	rewriteFailed := false
	countScanned := func(file scanFile) {
		for _, root := range file.roots {
			if index, ok := rootIndex[root]; ok {
				result.roots[index].FilesScanned++
			}
		}
	}
	countActionable := func(file scanFile, found []modernize.Finding) {
		for _, root := range file.roots {
			index, ok := rootIndex[root]
			if !ok {
				continue
			}
			for _, finding := range found {
				if finding.Actionable() {
					result.roots[index].Findings++
				}
			}
		}
	}
	markUnscanned := func(file scanFile) {
		for _, root := range file.roots {
			if index, ok := rootIndex[root]; ok {
				result.roots[index].Unscanned = true
			}
		}
	}
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return result, ioFailed, strictFailed, rewriteFailed
		}
		if options.write {
			if err := modernizeNoSymlinks(file.path); err != nil {
				_, _ = fmt.Fprintf(a.io.Err, "trasloco: warning: skipped %s: %v\n", file.display, err)
				if !errors.Is(err, errModernizeSymlink) {
					ioFailed++
				}
				continue
			}
		}
		var data []byte
		var initial os.FileInfo
		var readErr error
		data, initial, readErr = readModernizeWriteSource(file.path)
		if readErr != nil {
			var sizeErr *modernizeSizeError
			if errors.As(readErr, &sizeErr) {
				d := sizeErr.diagnostic(file.display)
				result.scanned++
				countScanned(file)
				markUnscanned(file)
				strictFailed = true
				result.warnings = append(result.warnings, modernizeWarning{Code: d.Code, Severity: string(d.Severity), Path: file.display, Line: 1, Column: 1, Message: d.Message})
				_, _ = fmt.Fprintf(a.io.Err, "warning: %s:1:1: %s: %s\n", file.display, d.Code, d.Message)
				if file.explicit || options.check || options.write {
					ioFailed++
				}
				continue
			}
			_, _ = fmt.Fprintf(a.io.Err, "trasloco: %s: %v\n", file.display, readErr)
			markUnscanned(file)
			if file.explicit || options.check || options.write {
				ioFailed++
			}
			continue
		}
		original := data
		data, readErr = decodeModernizeData(data)
		if readErr != nil {
			_, _ = fmt.Fprintf(a.io.Err, "trasloco: warning: skipped %s: %v\n", file.display, readErr)
			markUnscanned(file)
			if file.explicit || options.check || options.write {
				ioFailed++
			}
			continue
		}
		result.scanned++
		countScanned(file)
		if !modernize.IsCandidate(file.display, data) {
			result.skipped++
			continue
		}
		if options.diff {
			if !bytes.Equal(original, data) {
				warning := modernizeWarning{Code: "UTF16", Severity: "warning", Path: file.display, Line: 1, Column: 1, Message: "UTF-16 file not rewritten"}
				result.warnings = append(result.warnings, warning)
				_, _ = fmt.Fprintf(a.io.Err, "warning: %s: %s\n", file.display, warning.Message)
			} else {
				out, diagnostics, changed, err := modernize.Rewrite(ctx, data, file.display, cat)
				failed := hasSelfCheckFailure(diagnostics)
				switch {
				case err != nil:
					ioFailed++
					_, _ = fmt.Fprintf(a.io.Err, "trasloco: %s: %v\n", file.display, err)
				case failed:
					rewriteFailed = true
				case changed:
					result.diffs = append(result.diffs, unifiedModernizeDiff(file.display, data, out))
				}
			}
		}
		if options.write {
			if !bytes.Equal(original, data) {
				warning := modernizeWarning{Code: "UTF16", Severity: "warning", Path: file.display, Line: 1, Column: 1, Message: "UTF-16 file not rewritten"}
				result.warnings = append(result.warnings, warning)
				_, _ = fmt.Fprintf(a.io.Err, "warning: %s: %s\n", file.display, warning.Message)
			} else {
				out, diagnostics, changed, err := modernize.Rewrite(ctx, data, file.display, cat)
				selfCheckFailed := hasSelfCheckFailure(diagnostics)
				if err == nil && changed && !selfCheckFailed {
					err = writeModernizeFile(file.path, original, out, initial)
					if err == nil {
						data = out
						result.summary.FilesRewritten++
						for _, d := range diagnostics {
							if d.Code == "TRL-MOD-0001" || d.Code == "TRL-MOD-0002" {
								result.summary.StepsRewritten++
							}
						}
					}
				}
				if err != nil {
					ioFailed++
					_, _ = fmt.Fprintf(a.io.Err, "trasloco: %s: %v\n", file.display, err)
					// Do not report planned rewrites as completed when the write failed.
				} else {
					result.diagnostics = append(result.diagnostics, diagnostics...)
				}
				rewriteFailed = rewriteFailed || selfCheckFailed
			}
		}
		found, diagnostics := modernize.Scan(file.display, data, cat)
		result.findings = append(result.findings, found...)
		countActionable(file, found)
		for _, diagnostic := range diagnostics {
			if diagnostic.Severity == diag.SeverityError {
				strictFailed = true
				markUnscanned(file)
			}
			warning := modernizeWarning{Code: diagnostic.Code, Severity: string(diagnostic.Severity), Path: file.display, Line: 1, Column: 1, Message: diagnostic.Message}
			if diagnostic.Source != nil {
				warning.Path, warning.Line, warning.Column = diagnostic.Source.File, diagnostic.Source.Line, diagnostic.Source.Col
			}
			result.warnings = append(result.warnings, warning)
			_, _ = fmt.Fprintf(a.io.Err, "warning: %s:%d:%d: %s: %s\n", warning.Path, warning.Line, warning.Column, warning.Code, warning.Message)
		}
	}
	return result, ioFailed, strictFailed, rewriteFailed
}

func finishModernize(a *app, options modernizeOptions, result modernizeResult, ioFailed int, strictFailed, rewriteFailed bool) error {
	// Repositories keep the order of --repos-file; path runs sort by path.
	if options.reposFile == "" {
		sort.SliceStable(result.findings, func(i, j int) bool {
			x, y := result.findings[i], result.findings[j]
			if x.Path != y.Path {
				return x.Path < y.Path
			}
			if x.Line != y.Line {
				return x.Line < y.Line
			}
			if x.Column != y.Column {
				return x.Column < y.Column
			}
			return x.Code < y.Code
		})
	}
	mergeRewriteDiagnostics(&result)
	for index := range result.roots {
		result.roots[index].Pass = result.roots[index].Findings == 0 && !result.roots[index].Unscanned
	}
	if result.summary != nil {
		result.summary.ManualSteps = result.actionable()
	}
	if options.diff {
		for _, diff := range result.diffs {
			if _, err := a.io.Out.Write(diff); err != nil {
				return err
			}
		}
	} else if err := writeModernizeReport(a, options.format, result, !strictFailed && !rewriteFailed && ioFailed == 0); err != nil {
		return err
	}
	if ioFailed > 0 {
		return WithExitCode(ExitError, fmt.Errorf("%d file operation(s) failed", ioFailed))
	}
	if rewriteFailed {
		return WithExitCode(ExitError, errors.New("modernization self-check failed (TRL-INT-0002)"))
	}
	if options.strict && strictFailed {
		return WithExitCode(ExitError, errors.New("an Azure Pipelines file could not be parsed (--strict)"))
	}
	if (options.check || options.diff) && result.actionable() > 0 {
		return WithExitCode(ExitPolicy, errors.New(""))
	}
	return nil
}

type scanFile struct {
	path, display string
	roots         []string
	explicit      bool
}

// modernizeRoots returns one entry per distinct input path, in input order,
// keyed by absolute path so scanned files can be attributed to their root.
func modernizeRoots(paths []string) ([]modernizeRoot, map[string]int) {
	cwd, _ := os.Getwd()
	roots := make([]modernizeRoot, 0, len(paths))
	index := make(map[string]int, len(paths))
	for _, path := range paths {
		absolute, err := filepath.Abs(path)
		if err != nil {
			continue
		}
		if _, ok := index[absolute]; ok {
			continue
		}
		index[absolute] = len(roots)
		roots = append(roots, modernizeRoot{Path: displayPath(cwd, absolute)})
	}
	return roots, index
}

// pipelineFiles lists the YAML files under paths. Notices are problems with
// single paths that do not stop the scan; failures counts unreadable named
// paths (and traversal failures in fail-closed modes) for exit 1 after the
// report; failedRoots lists roots that could not be fully scanned.
func pipelineFiles(paths []string, failClosed bool) ([]scanFile, []string, int, []string) {
	cwd, _ := os.Getwd()
	seen := make(map[string]int)
	var files []scanFile
	var notices, failedRoots []string
	failures := 0
	add := func(path, root string, explicit bool) {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return
		}
		if index, ok := seen[absolute]; ok {
			files[index].roots = appendRoot(files[index].roots, root)
			files[index].explicit = files[index].explicit || explicit
			return
		}
		seen[absolute] = len(files)
		files = append(files, scanFile{path: absolute, display: displayPath(cwd, absolute), roots: []string{root}, explicit: explicit})
	}
	for _, root := range paths {
		rootAbs, err := filepath.Abs(root)
		if err != nil {
			rootAbs = root
		}
		if err := modernizeNoSymlinks(root); errors.Is(err, errModernizeSymlink) {
			notices = append(notices, fmt.Sprintf("skipped %s: symbolic links are not followed", root))
			continue
		}
		info, err := os.Lstat(root)
		if err != nil {
			notices = append(notices, fmt.Sprintf("cannot read %s: %v", root, err))
			failedRoots = append(failedRoots, rootAbs)
			failures++
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 {
			notices = append(notices, fmt.Sprintf("skipped %s: symbolic links are not followed", root))
			continue
		}
		if !info.IsDir() {
			if pipelineExtension(root) {
				add(root, rootAbs, true)
			} else {
				notices = append(notices, fmt.Sprintf("skipped %s: not a .yml or .yaml file", root))
			}
			continue
		}
		err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				notices = append(notices, fmt.Sprintf("cannot read %s: %v", path, walkErr))
				failedRoots = append(failedRoots, rootAbs)
				if failClosed {
					failures++
				}
				return nil
			}
			if entry.IsDir() && path != root {
				switch strings.ToLower(entry.Name()) {
				case ".git", "node_modules", "vendor":
					return filepath.SkipDir
				}
			}
			if entry.Type()&os.ModeSymlink != 0 {
				notices = append(notices, fmt.Sprintf("skipped %s: symbolic links are not followed", path))
				if entry.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if !entry.IsDir() && pipelineExtension(path) {
				add(path, rootAbs, false)
			}
			return nil
		})
		if err != nil {
			notices = append(notices, fmt.Sprintf("cannot read %s: %v", root, err))
			failedRoots = append(failedRoots, rootAbs)
			failures++
		}
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].display != files[j].display {
			return files[i].display < files[j].display
		}
		return files[i].path < files[j].path
	})
	return files, notices, failures, failedRoots
}

func appendRoot(roots []string, root string) []string {
	for _, existing := range roots {
		if existing == root {
			return roots
		}
	}
	return append(roots, root)
}

func decodeModernizeData(data []byte) ([]byte, error) {
	if len(data) < 2 {
		return data, nil
	}
	littleEndian := data[0] == 0xff && data[1] == 0xfe
	bigEndian := data[0] == 0xfe && data[1] == 0xff
	start := 2
	if !littleEndian && !bigEndian {
		littleEndian, bigEndian = sniffBOMlessUTF16(data)
		if (!littleEndian && !bigEndian) || len(data)%2 != 0 {
			// Not recognisably UTF-16: leave it to the normal (skipped) path.
			return data, nil
		}
		start = 0
	}
	if (len(data)-start)%2 != 0 {
		return nil, errors.New("malformed UTF-16 file")
	}
	units := make([]uint16, 0, (len(data)-start)/2)
	for offset := start; offset < len(data); offset += 2 {
		value := uint16(data[offset])<<8 | uint16(data[offset+1])
		if littleEndian {
			value = uint16(data[offset+1])<<8 | uint16(data[offset])
		}
		units = append(units, value)
	}
	return []byte(string(utf16.Decode(units))), nil
}

// sniffBOMlessUTF16 recognises the common BOM-less UTF-16 case: Latin-range
// text where, within the first 64 bytes, every byte at one parity is 0x00 and
// the bytes at the other parity are not all zero. Text using characters above
// U+00FF is not detected and is left to the normal (skipped) path.
func sniffBOMlessUTF16(data []byte) (littleEndian, bigEndian bool) {
	window := len(data)
	if window > 64 {
		window = 64
	}
	window -= window % 2
	if window < 4 {
		return false, false
	}
	oddZero, evenZero, oddAny, evenAny := true, true, false, false
	for i := 0; i < window; i++ {
		if i%2 == 0 {
			if data[i] != 0 {
				evenAny = true
				evenZero = false
			}
		} else if data[i] != 0 {
			oddAny = true
			oddZero = false
		}
	}
	// Little-endian ASCII has zero high (odd) bytes; big-endian has zero even bytes.
	return oddZero && evenAny, evenZero && oddAny
}

// displayPath is the path shown in reports: relative to the current
// directory with forward slashes, or absolute when no relative path exists.
func displayPath(cwd, absolute string) string {
	if cwd != "" {
		if relative, err := filepath.Rel(cwd, absolute); err == nil {
			return filepath.ToSlash(relative)
		}
	}
	return filepath.ToSlash(absolute)
}

func pipelineExtension(path string) bool {
	extension := strings.ToLower(filepath.Ext(path))
	return extension == ".yml" || extension == ".yaml"
}
