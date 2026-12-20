package database

import (
	"slices"
	"testing"
)

func TestCollationEquivalent(t *testing.T) {
	mariadb106 := func(c string) bool {
		return slices.Contains([]string{"utf8mb4_unicode_520_ci", "utf8mb4_unicode_520_nopad_ci", "utf8mb4_bin", "utf8mb4_nopad_bin", "utf8mb4_unicode_ci"}, c)
	}
	mariadb11 := func(c string) bool { return mariadb106(c) || c == "utf8mb4_uca1400_nopad_ai_ci" }
	cases := []struct {
		in        string
		supported func(string) bool
		want      string
	}{
		{"utf8mb4_0900_ai_ci", mariadb106, "utf8mb4_unicode_520_nopad_ci"},
		{"UTF8MB4_0900_AI_CI", mariadb106, "utf8mb4_unicode_520_nopad_ci"},
		// The closest even where UCA 14 exists (it merges more characters).
		{"utf8mb4_0900_ai_ci", mariadb11, "utf8mb4_unicode_520_nopad_ci"},
		{"utf8mb4_0900_bin", mariadb106, "utf8mb4_nopad_bin"},
		// Never a PAD SPACE collation: 'a' and 'a ' would collide.
		{"utf8mb4_0900_ai_ci", func(c string) bool { return c == "utf8mb4_unicode_520_ci" }, ""},
		// No faithful equivalent.
		{"utf8mb4_0900_as_cs", mariadb11, ""},
		{"utf8mb4_de_pb_0900_ai_ci", mariadb11, ""},
	}
	for _, c := range cases {
		if got := CollationEquivalent(c.in, c.supported); got != c.want {
			t.Errorf("CollationEquivalent(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
