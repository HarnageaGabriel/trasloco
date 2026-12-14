package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestModernizeDiffDoesNotWrite checks that --diff prints the rewrite as a
// unified diff, returns the --check exit code, and leaves the file untouched.
func TestModernizeDiffDoesNotWrite(t *testing.T) {
	root := writeTree(t, map[string]string{"pipeline.yml": retiredCopy})
	t.Chdir(root)
	code, out, stderr := executeModernize(t, "modernize", "--diff", "pipeline.yml")
	if code != ExitPolicy {
		t.Fatalf("exit=%d want=%d stderr=%s", code, ExitPolicy, stderr)
	}
	for _, want := range []string{"--- a/pipeline.yml", "+++ b/pipeline.yml", "- task: CopyFiles@1", "+- task: CopyFiles@2"} {
		if !strings.Contains(out, want) {
			t.Fatalf("diff missing %q: %s", want, out)
		}
	}
	got, err := os.ReadFile(filepath.Join(root, "pipeline.yml"))
	if err != nil || string(got) != retiredCopy {
		t.Fatalf("file changed: %q err=%v", got, err)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 1 {
		t.Fatalf("unexpected files: %v err=%v", entries, err)
	}
}

func TestModernizeDiffCannotCombineWithWrite(t *testing.T) {
	root := writeTree(t, map[string]string{"pipeline.yml": retiredCopy})
	t.Chdir(root)
	code, _, _ := executeModernize(t, "modernize", "--diff", "--write", "pipeline.yml")
	if code != ExitUsage {
		t.Fatalf("exit=%d want=%d", code, ExitUsage)
	}
}

// TestModernizeDiffAppliesLikeWrite applies the --diff output with git apply
// and compares the result with a separate --write run on the same testdata.
func TestModernizeDiffAppliesLikeWrite(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	source := filepath.Join("testdata", "modernize")
	applyRoot := copyModernizeTree(t, source)
	writeRoot := copyModernizeTree(t, source)

	t.Chdir(applyRoot)
	code, diff, stderr := executeModernize(t, "modernize", "--diff", ".")
	if code != ExitPolicy {
		t.Fatalf("diff exit=%d want=%d stderr=%s", code, ExitPolicy, stderr)
	}
	apply := exec.CommandContext(t.Context(), "git", "-c", "core.autocrlf=false", "apply", "-p1")
	apply.Dir = applyRoot
	apply.Stdin = strings.NewReader(diff)
	if output, err := apply.CombinedOutput(); err != nil {
		t.Fatalf("git apply: %v\n%s\n%s", err, output, diff)
	}

	t.Chdir(writeRoot)
	if code, _, stderr := executeModernize(t, "modernize", "--write", "."); code != ExitOK {
		t.Fatalf("write exit=%d stderr=%s", code, stderr)
	}

	walkModernizeTree(t, writeRoot, func(path string) {
		relative, err := filepath.Rel(writeRoot, path)
		if err != nil {
			t.Fatal(err)
		}
		written, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		applied, err := os.ReadFile(filepath.Join(applyRoot, relative))
		if err != nil {
			t.Fatalf("%s: %v", relative, err)
		}
		if !bytes.Equal(written, applied) {
			t.Errorf("%s: applied diff differs from --write", relative)
		}
	})
}

func copyModernizeTree(t *testing.T, source string) string {
	t.Helper()
	root := t.TempDir()
	walkModernizeTree(t, source, func(path string) {
		relative, err := filepath.Rel(source, path)
		if err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		destination := filepath.Join(root, relative)
		if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(destination, data, 0o600); err != nil {
			t.Fatal(err)
		}
	})
	return root
}

func walkModernizeTree(t *testing.T, root string, visit func(string)) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			visit(path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
