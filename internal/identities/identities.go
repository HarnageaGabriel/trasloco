// Package identities parses and validates identities.yaml mappings.
package identities

import (
	"bytes"
	"errors"
	"io"
	"regexp"
	"strings"

	"github.com/HarnageaGabriel/trasloco/internal/diag"
	"github.com/HarnageaGabriel/trasloco/internal/yamlx"
	"go.yaml.in/yaml/v3"
)

const invalidCode = "TRL-IDENT-0003"

var guidPattern = regexp.MustCompile(`^[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[1-8][0-9A-Fa-f]{3}-[89ABab][0-9A-Fa-f]{3}-[0-9A-Fa-f]{12}$`)

// File is a validated identities.yaml document.
type File struct {
	SchemaVersion   int               `yaml:"schemaVersion"`
	EndpointAliases map[string]string `yaml:"endpointAliases,omitempty"`
	Mappings        []Mapping         `yaml:"mappings"`
	Extensions      map[string]any    `yaml:"extensions,omitempty"`
}

// Mapping is a directional identity mapping.
type Mapping struct {
	ID         string         `yaml:"id"`
	Source     *Principal     `yaml:"source"`
	Target     *Principal     `yaml:"target"`
	Purposes   []string       `yaml:"purposes"`
	Verified   bool           `yaml:"verified"`
	Note       string         `yaml:"note,omitempty"`
	Extensions map[string]any `yaml:"extensions,omitempty"`
}

// Principal identifies a user or group without treating corroborating data as identity.
type Principal struct {
	Platform     string         `yaml:"platform"`
	Kind         string         `yaml:"kind"`
	Endpoint     string         `yaml:"endpoint,omitempty"`
	Descriptor   string         `yaml:"descriptor,omitempty"`
	GUID         string         `yaml:"guid,omitempty"`
	Login        string         `yaml:"login,omitempty"`
	Organization string         `yaml:"organization,omitempty"`
	Slug         string         `yaml:"slug,omitempty"`
	DatabaseID   int64          `yaml:"databaseId,omitempty"`
	Email        string         `yaml:"email,omitempty"`
	DisplayName  string         `yaml:"displayName,omitempty"`
	Extensions   map[string]any `yaml:"extensions,omitempty"`
}

var allowedPurposes = map[string]bool{
	"environment-reviewer": true, "repository-permission": true, "team-membership": true,
	"pipeline-permission": true, "variable-group-permission": true,
	"service-connection-permission": true, "ownership": true,
}

// Parse parses and validates an identities.yaml document. The name is used only for source location.
func Parse(name string, data []byte) (*File, []diag.Diagnostic) {
	_, parseDiagnostics := yamlx.Parse(name, data)
	if len(parseDiagnostics) != 0 {
		return nil, sanitize(parseDiagnostics)
	}

	var file File
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&file); err != nil {
		return nil, []diag.Diagnostic{invalid(name, 1, 1)}
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, []diag.Diagnostic{invalid(name, 1, 1)}
	}
	var shape struct {
		Mappings []map[string]yaml.Node `yaml:"mappings"`
	}
	if err := yaml.Unmarshal(data, &shape); err != nil || shape.Mappings == nil {
		return nil, []diag.Diagnostic{invalid(name, 1, 1)}
	}
	for _, mapping := range shape.Mappings {
		for _, field := range []string{"id", "source", "target", "purposes"} {
			if _, ok := mapping[field]; !ok {
				return nil, []diag.Diagnostic{invalid(name, 1, 1)}
			}
		}
	}
	if err := validate(&file); err != nil {
		position := validationError{line: 1, column: 1}
		var validation validationError
		if errors.As(err, &validation) {
			position = validation
		}
		return nil, []diag.Diagnostic{invalid(name, position.line, position.column)}
	}
	return &file, nil
}

// Validate parses and validates an identities.yaml document and returns its diagnostics.
func Validate(name string, data []byte) []diag.Diagnostic {
	_, diagnostics := Parse(name, data)
	return diagnostics
}

type validationError struct {
	line, column int
}

func (e validationError) Error() string { return "invalid identities document" }

func validate(file *File) error {
	if file.SchemaVersion != 1 || file.Mappings == nil {
		return validationError{1, 1}
	}
	for alias, endpoint := range file.EndpointAliases {
		if alias == "" || endpoint == "" || alias == endpoint {
			return validationError{1, 1}
		}
	}
	seenIDs := make(map[string]bool, len(file.Mappings))
	seen := make(map[string]map[string]string)
	for _, mapping := range file.Mappings {
		if mapping.ID == "" || seenIDs[mapping.ID] || mapping.Source == nil || len(mapping.Purposes) == 0 {
			return validationError{1, 1}
		}
		seenIDs[mapping.ID] = true
		if !validPrincipal(mapping.Source, file.EndpointAliases) || (mapping.Target != nil && !validPrincipal(mapping.Target, file.EndpointAliases)) {
			return validationError{1, 1}
		}
		if mapping.Target != nil && mapping.Source.Platform == mapping.Target.Platform {
			return validationError{1, 1}
		}
		purposes := make(map[string]bool, len(mapping.Purposes))
		for _, purpose := range mapping.Purposes {
			if !allowedPurposes[purpose] || purposes[purpose] {
				return validationError{1, 1}
			}
			purposes[purpose] = true
			key := principalKey(mapping.Source)
			if previous, exists := seen[key]; exists && previous[purpose] != "" && previous[purpose] != principalKey(mapping.Target) {
				return validationError{1, 1}
			}
			if seen[key] == nil {
				seen[key] = make(map[string]string)
			}
			seen[key][purpose] = principalKey(mapping.Target)
		}
	}
	return nil
}

func validPrincipal(principal *Principal, aliases map[string]string) bool {
	if principal == nil || (principal.Platform != "github" && principal.Platform != "azuredevops") {
		return false
	}
	if principal.Endpoint != "" && aliases[principal.Endpoint] == "" {
		return false
	}
	switch principal.Platform {
	case "github":
		switch principal.Kind {
		case "user":
			return principal.Login != "" && principal.Organization == "" && principal.Slug == ""
		case "team":
			return principal.Organization != "" && principal.Slug != "" && principal.Login == ""
		}
	case "azuredevops":
		if principal.Kind != "user" && principal.Kind != "group" {
			return false
		}
		return (principal.Descriptor != "" || principal.GUID != "") && (principal.GUID == "" || guidPattern.MatchString(principal.GUID)) && principal.Login == "" && principal.Organization == "" && principal.Slug == ""
	}
	return false
}

func principalKey(principal *Principal) string {
	if principal == nil {
		return "<null>"
	}
	var stable string
	if principal.Platform == "github" {
		stable = principal.Login + ":" + principal.Organization + ":" + principal.Slug
	} else {
		stable = principal.Descriptor + ":" + principal.GUID
	}
	return principal.Platform + ":" + principal.Kind + ":" + asciiFold(stable)
}

func asciiFold(value string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, value)
}

func invalid(name string, line, column int) diag.Diagnostic {
	return diag.MustNew(invalidCode, diag.WithSource(diag.Source{File: name, Line: line, Col: column}))
}

func sanitize(diagnostics []diag.Diagnostic) []diag.Diagnostic {
	result := make([]diag.Diagnostic, 0, len(diagnostics))
	for _, diagnostic := range diagnostics {
		source := diag.Source{}
		if diagnostic.Source != nil {
			source = *diagnostic.Source
		}
		result = append(result, invalid(source.File, source.Line, source.Col))
	}
	return result
}
