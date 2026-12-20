package database

import "strings"

// CollationEquivalent returns the collation to use on a destination that
// lacks the MySQL 8 collation c, or "" when there is no faithful one (F25,
// F28). supported reports whether the destination knows a collation.
//
// MySQL's *_0900_* collations are NO PAD: trailing spaces count. MariaDB's
// usual utf8mb4_unicode_520_ci and utf8mb4_bin are PAD SPACE, so 'a' and 'a '
// would become equal and collide in a unique index; only NO PAD collations
// are used.
//
// utf8mb4_unicode_520_nopad_ci was chosen by comparing the collation weight
// of all 63,454 BMP characters with utf8mb4_0900_ai_ci (SP-08 finding 29):
// only 2 characters become equal to one MySQL keeps apart, against 43 for
// utf8mb4_unicode_nopad_ci and 159 for MariaDB 11's utf8mb4_uca1400_nopad_ai_ci.
func CollationEquivalent(c string, supported func(string) bool) string {
	var to string
	switch strings.ToLower(c) {
	case "utf8mb4_0900_ai_ci":
		to = "utf8mb4_unicode_520_nopad_ci"
	case "utf8mb4_0900_bin":
		to = "utf8mb4_nopad_bin"
	}
	if to == "" || !supported(to) {
		return ""
	}
	return to
}
