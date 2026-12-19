package database

import "testing"

func TestParseVersion(t *testing.T) {
	tests := []struct {
		raw                 string
		major, minor, patch int
	}{
		{"8.0.36", 8, 0, 36},
		{"8.4.3-log", 8, 4, 3},
		{"10.11.6-MariaDB-0ubuntu0.24.04.1", 10, 11, 6},
		{"5.5.5-10.6.18-MariaDB", 10, 6, 18},
		{"11.4", 11, 4, 0},
	}
	for _, tc := range tests {
		v := ParseVersion(tc.raw)
		if v.Major != tc.major || v.Minor != tc.minor || v.Patch != tc.patch {
			t.Errorf("ParseVersion(%q) = %s", tc.raw, v)
		}
	}
}

func TestHasPrivilege(t *testing.T) {
	inv := Inventory{Privileges: []string{"SELECT", "SHOW VIEW"}}
	if !inv.HasPrivilege("select") || inv.HasPrivilege("INSERT") {
		t.Error("privilege match wrong")
	}
	all := Inventory{Privileges: []string{"ALL PRIVILEGES"}}
	if !all.HasPrivilege("TRIGGER") {
		t.Error("ALL PRIVILEGES should grant everything")
	}
}
