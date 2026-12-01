package model

import (
	"strings"
	"testing"
)

func TestSafeVersion(t *testing.T) {
	for _, ok := range []string{"19.7.0-pre", "17.3.1-ee", "17.3", "18.0.0-rc1", "1.2.3-ce", "100.200.300"} {
		if SafeVersion(ok) != ok {
			t.Errorf("%q rejected", ok)
		}
	}
	for _, bad := range []string{"", "-1", ".1", "1 2", "0", "a", "alice", "gitlab.acme-internal.corp", "glpat-fake-token-0000", "1234.1", "1.2.3.4", "1.2.3-x", "1.2.3+b", "1.2-rc123", "v1.2.3", "1\n2", "1\n", "1\x1b[2J", "1\u202e", "é", strings.Repeat("1", 40), "1.2\x00"} {
		if SafeVersion(bad) != "" {
			t.Errorf("%q accepted", bad)
		}
	}
}
