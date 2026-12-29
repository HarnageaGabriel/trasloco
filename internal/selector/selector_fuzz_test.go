package selector

import "testing"

func FuzzParse(f *testing.F) {
	for _, seed := range []string{
		"ado://Acme/Payments/API",
		"ado://Acme/Payments/API#Build",
		"ado://Acme/Payments/API#id:13",
		"ado://Acme/Payments/id:repo-7",
		"github://Acme/API",
		"github://acme/api",
		"ghes://git.acme.test/Core/API",
		"ghes://GIT.ACME.TEST/Core/API",
		"github://Acme/*",
		"github://Acme/api*",
		"ado://Acme/*/API",
		"ado://*/Payments/*",
		"ado://**/Payments/API",
		"github://Acme/a**",
		"!github://Acme/API",
		"!ado://Acme/Payments/API#Deploy",
		"ado://Acme/Payments/API#*",
		"github://Acme/My%20Repo",
		"github://Acme/A%2FB",
		"github://Acme/API/",
		"github://Acme//API",
		"gitlab://Acme/API",
		"https://token@github.com/HarnageaGabriel/trasloco",
		"github://Acme/API?x=1",
		"github://Acme/API#",
		"github://Acme/id:*",
		"# full line comment",
		"github://Acme/API # comment",
		"github://Acme/API#Build#x",
		"kind:environment/...",
		"github://Acme/Missing",
		"github://Acme/id:missing",
		"github://Acme/caf%C3%A9",
		"ghes://other.test/Core/API",
		"ado://Acme/Payments/API#Build#x",
		"github://Acme/%ZZ",
		"github://id:owner/API",
		"ado://Acme/id:project/API",
		"\r",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(_ *testing.T, input string) {
		_, _ = Parse(input)
	})
}
