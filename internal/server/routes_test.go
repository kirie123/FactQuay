package server

import (
	"regexp"
	"strings"
	"testing"

	"github.com/kirie123/FactQuay/internal/client"
)

// Run against a fresh database and the full integration suite only.
func verifyAuditRoutes(t *testing.T, ops []string) {
	t.Helper()
	patterns := map[string]bool{"POST /v1/proposals/{id}/confirmations": true, "POST /v1/proposals/{id}/decisions": true}
	for _, route := range client.Routes() {
		patterns[route] = true
	}
	t.Logf("checking %d distinct API routes against committed requests", len(patterns))
	for pattern := range patterns {
		match := regexp.MustCompile("^" + strings.ReplaceAll(pattern, "{id}", "[^/]+") + "$")
		found := false
		for _, op := range ops {
			if match.MatchString(op) {
				found = true
				break
			}
		}
		if !found {
			t.Error("no successful audited request for", pattern)
		}
	}
}
