package cli

import "testing"

func TestAuditReadiness(t *testing.T) {
	tests := []struct {
		name                                              string
		allEmitted                                        bool
		placeholders, approximated, retiredTasks, secrets int
		want                                              string
	}{
		{"ready", true, 0, 0, 0, 0, "ready"},
		{"review approximation", true, 0, 1, 0, 0, "needs-review"},
		{"review retired task", true, 0, 0, 1, 0, "needs-review"},
		{"blocked output", false, 0, 0, 0, 0, "blocked"},
		{"blocked placeholder", true, 1, 0, 0, 0, "blocked"},
		{"blocked secret", true, 0, 0, 0, 1, "blocked"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := auditReadiness(tt.allEmitted, tt.placeholders, tt.approximated, tt.retiredTasks, tt.secrets); got != tt.want {
				t.Fatalf("readiness = %q, want %q", got, tt.want)
			}
		})
	}
}
