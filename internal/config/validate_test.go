package config

import (
	"strings"
	"testing"
)

func TestValidateSemantic(t *testing.T) {
	tests := []struct {
		name string
		edit func(*Config)
		path string
	}{
		{
			name: "duplicate credential",
			edit: func(c *Config) {
				c.Credentials = []Credential{
					{Name: "pool", Auth: Auth{Method: "oidc"}},
					{Name: "pool", Auth: Auth{Method: "oidc"}},
				}
			},
			path: "credentials.1.name",
		},
		{
			name: "file source needs path",
			edit: func(c *Config) {
				c.Secrets.From = []SecretSource{{Kind: "file"}}
			},
			path: "secrets.from.0.path",
		},
		{
			name: "encryptCache requires key",
			edit: func(c *Config) { c.Output.EncryptCache = true },
			path: "output.encryptCache",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := Defaults()
			tt.edit(&cfg)
			err := Validate(&cfg)
			if err == nil || !strings.Contains(err.Error(), tt.path) {
				t.Fatalf("Validate() error = %v, want path %q", err, tt.path)
			}
		})
	}
}

func TestValidateEncryptedCacheWithKey(t *testing.T) {
	t.Setenv("TRASLOCO_CACHE_KEY", "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=")
	cfg := Defaults()
	cfg.Output.EncryptCache = true
	if err := Validate(&cfg); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
}

func TestDuplicateCredentialDiagnosticDoesNotLeakName(t *testing.T) {
	const credentialName = "credential-name-must-not-leak"
	cfg := Defaults()
	cfg.Credentials = []Credential{
		{Name: credentialName, Auth: Auth{Method: "oidc"}},
		{Name: credentialName, Auth: Auth{Method: "oidc"}},
	}
	err := Validate(&cfg)
	if err == nil || !strings.Contains(err.Error(), "credentials.1.name") {
		t.Fatalf("Validate() error = %v, want duplicate field path", err)
	}
	if strings.Contains(err.Error(), credentialName) {
		t.Fatalf("Validate() leaked credential name: %v", err)
	}
}

func TestPooledCredentialRequiresIdentityFields(t *testing.T) {
	doc := map[string]any{
		"version": 1,
		"credentials": []any{map[string]any{
			"name": "pool", "auth": map[string]any{"method": "oidc"},
		}},
	}
	err := ValidateDocument(doc)
	if err == nil || !strings.Contains(err.Error(), "actor") || !strings.Contains(err.Error(), "targetScope") {
		t.Fatalf("ValidateDocument() error = %v", err)
	}
}
