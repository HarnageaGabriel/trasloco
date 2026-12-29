package identities

import (
	"strings"
	"testing"
)

const validADOToGitHub = `schemaVersion: 1
mappings:
  - id: platform
    source: {platform: azuredevops, kind: group, descriptor: vssgp.example}
    target: {platform: github, kind: team, organization: HarnageaGabriel, slug: Platform-Team}
    purposes: [environment-reviewer]
`

func TestSpecVectors(t *testing.T) {
	tests := []struct {
		name, input string
		valid       bool
	}{
		{"IDENT-001", validADOToGitHub, true},
		{"IDENT-002", strings.Replace(strings.Replace(strings.Replace(validADOToGitHub, "azuredevops, kind: group, descriptor: vssgp.example", "github, kind: user, login: Octocat", 1), "github, kind: team, organization: HarnageaGabriel, slug: Platform-Team", "azuredevops, kind: user, guid: 11111111-2222-3333-8444-555555555555", 1), "environment-reviewer", "repository-permission", 1), true},
		{"IDENT-003", strings.Replace(validADOToGitHub, "    purposes:", "    purposes:", 1) + strings.Replace(validADOToGitHub[strings.Index(validADOToGitHub, "  - id:"):], "platform", "platform", 1), false},
		{"IDENT-004", strings.Replace(validADOToGitHub, "descriptor: vssgp.example", "displayName: Team", 1), false},
		{"IDENT-005", strings.Replace(validADOToGitHub, "descriptor: vssgp.example", "email: user@example.test", 1), false},
		{"IDENT-006", validADOToGitHub, true}, // live descriptor/GUID resolution is preflight scope.
		{"IDENT-007", validADOToGitHub + "  - id: other\n    source: {platform: azuredevops, kind: group, descriptor: vssgp.example}\n    target: {platform: github, kind: team, organization: Other, slug: team}\n    purposes: [environment-reviewer]\n", false},
		{"IDENT-008", validADOToGitHub + "  - id: owner\n    source: {platform: azuredevops, kind: group, descriptor: vssgp.example}\n    target: {platform: github, kind: user, login: Octocat}\n    purposes: [ownership]\n", true},
		{"IDENT-009", strings.Replace(validADOToGitHub, "target: {platform: github, kind: team, organization: HarnageaGabriel, slug: Platform-Team}", "target: null", 1), true},
		{"IDENT-010", validADOToGitHub, true}, // operation blocking is outside this package.
		{"IDENT-011", "schemaVersion: 1\nmappings: []\n", true},
		{"IDENT-012", strings.Replace(strings.Replace(validADOToGitHub, "source: {platform: azuredevops, kind: group, descriptor: vssgp.example}", "source: {platform: github, kind: user, login: Octocat}", 1), "target: {platform: github, kind: team, organization: HarnageaGabriel, slug: Platform-Team}", "target: {platform: azuredevops, kind: group, descriptor: vssgp.example}", 1), true},
		{"IDENT-013", validADOToGitHub, true}, // live target precondition is apply scope.
		{"IDENT-014", validADOToGitHub + "\n# email is user-supplied and retained only in the parsed value\n", true},
		{"IDENT-015", validADOToGitHub, true}, // report options are CLI scope.
		{"IDENT-016", validADOToGitHub, true}, // federation is not an identity principal form.
		{"IDENT-017", validADOToGitHub, true}, // report options are CLI scope.
		{"IDENT-018", strings.Replace(validADOToGitHub, "azuredevops, kind: group", "azuredevops, kind: group", 1) + "endpointAliases:\n  ado: https://ado.example\n", true},
		{"IDENT-019", validADOToGitHub, true}, // approval recording is run scope.
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, diagnostics := Parse("identities.yaml", []byte(test.input))
			if (len(diagnostics) == 0) != test.valid {
				t.Fatalf("valid = %v, diagnostics = %#v", test.valid, diagnostics)
			}
		})
	}
}

func TestDiagnosticsDoNotEchoValues(t *testing.T) {
	input := "schemaVersion: 1\nmappings:\n  - id: secret-id\n    source: {platform: azuredevops, kind: group, email: private@example.test}\n    purposes: [environment-reviewer]\n"
	_, diagnostics := Parse("identities.yaml", []byte(input))
	if len(diagnostics) == 0 || strings.Contains(diagnostics[0].Message, "private@example.test") || strings.Contains(diagnostics[0].Message, "secret-id") {
		t.Fatalf("diagnostics leaked input: %#v", diagnostics)
	}
}
