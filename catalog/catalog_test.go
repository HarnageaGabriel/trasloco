package catalog_test

import (
	"context"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strings"
	"testing"

	shippedcatalog "github.com/HarnageaGabriel/trasloco/catalog"
	catalogmodel "github.com/HarnageaGabriel/trasloco/internal/catalog"
	"go.yaml.in/yaml/v3"
)

func TestCommittedCatalogLoadsAndIsSane(t *testing.T) {
	loaded, err := catalogmodel.Load(context.Background(), shippedcatalog.FS, nil)
	if err != nil {
		t.Fatalf("load committed catalog with schema validation: %v", err)
	}
	if len(loaded.Tasks) == 0 {
		t.Fatal("committed task catalog is empty")
	}
	for _, task := range loaded.Tasks {
		if task.Name == "" || task.ID == "" || len(task.Versions) == 0 {
			t.Errorf("invalid generated task entry: %#v", task)
		}
	}
	for _, retirement := range loaded.Retirements {
		if _, ok := loaded.Retirement(retirement.Name, retirement.Major); !ok && retirement.ReplacementKind != "external" {
			t.Errorf("retirement %s does not resolve by task major and is not explicitly external", retirement.Task)
		}
	}
	for _, name := range []string{"AzureCLI", "DotNetCoreCLI", "NuGetCommand", "Npm", "PowerShell"} {
		major, ok := loaded.LatestMajor(name)
		if !ok {
			t.Errorf("LatestMajor(%q) not found", name)
			continue
		}
		task, _ := loaded.ResolveTask(name)
		version, ok := task.Version(major)
		if !ok || version.Deprecated || version.Preview {
			t.Errorf("LatestMajor(%q) selected unusable major %d: %#v", name, major, version)
		}
		if _, retired := loaded.Retirement(name, major); retired {
			t.Errorf("LatestMajor(%q) selected retired major %d", name, major)
		}
	}

	data, err := fs.ReadFile(shippedcatalog.FS, "github-actions/actions.lock.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var lock catalogmodel.ActionsLock
	if err := yaml.Unmarshal(data, &lock); err != nil {
		t.Fatal(err)
	}
	if len(lock.Actions) < 40 {
		t.Fatalf("usable actions = %d, want at least 40", len(lock.Actions))
	}
	sha := regexp.MustCompile(`^[0-9a-f]{40}$`)
	usable := make(map[string]struct{}, len(lock.Actions))
	for _, action := range lock.Actions {
		if !sha.MatchString(action.SHA) {
			t.Errorf("action %s has invalid SHA %q", action.Name, action.SHA)
		}
		if !catalogmodel.RuntimeAllowed(action.RunsUsing) {
			t.Errorf("action %s has rejected runtime %q", action.Name, action.RunsUsing)
		}
		usable[action.Name] = struct{}{}
	}
	for _, rejected := range lock.Rejected {
		if _, ok := usable[rejected.Name]; ok {
			t.Errorf("rejected action %s is also usable", rejected.Name)
		}
	}
}

// deprecatedWithoutRetirement lists majors marked deprecated in tasks.generated
// that the official retirement page does not (yet) enumerate. Keep it explicit
// so a newly deprecated upstream major fails this test instead of passing silently.
var deprecatedWithoutRetirement = map[string]struct{}{
	"apachejmeterloadtest@1":       {},
	"azurecli@1":                   {},
	"azurecontainerapps@0":         {},
	"azurefilecopy@1":              {},
	"azurefilecopy@2":              {},
	"azurefilecopy@3":              {},
	"azurefunctiononkubernetes@0":  {},
	"azurekeyvault@1":              {},
	"azuremysqldeployment@1":       {},
	"azurepowershell@2":            {},
	"azurepowershell@3":            {},
	"azurermwebappdeployment@3":    {},
	"cloudloadtest@1":              {},
	"condaenvironment@0":           {},
	"containerstructuretest@0":     {},
	"docker@0":                     {},
	"dockercompose@0":              {},
	"downloadgithubnugetpackage@1": {},
	"downloadgithubnpmpackage@1":   {},
	"filetransform@1":              {},
	"gradle@2":                     {},
	"helminstaller@0":              {},
	"iiswebappdeployment@1":        {},
	"kubernetes@0":                 {},
	"kubernetesmanifest@0":         {},
	"maven@3":                      {},
	"nodetool@0":                   {},
	"nugetauthenticate@0":          {},
	"powershellontargetmachines@2": {},
	"publishcodecoverageresults@1": {},
	"publishtestresults@1":         {},
	"sqlserverdacpacdeployment@1":  {},
	"vstest@1":                     {},
}

func TestDeprecatedMajorsAreRetired(t *testing.T) {
	loaded, err := catalogmodel.Load(context.Background(), shippedcatalog.FS, nil)
	if err != nil {
		t.Fatalf("load committed catalog: %v", err)
	}
	var missing []string
	for _, task := range loaded.Tasks {
		for _, version := range task.Versions {
			if !version.Deprecated {
				continue
			}
			if _, ok := loaded.Retirement(task.Name, version.Major); ok {
				continue
			}
			ref := fmt.Sprintf("%s@%d", task.Name, version.Major)
			if _, allowed := deprecatedWithoutRetirement[strings.ToLower(ref)]; allowed {
				continue
			}
			missing = append(missing, ref)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("deprecated majors missing retirement (add to task-retirement catalog or the allowlist): %s", strings.Join(missing, ", "))
	}
}
