package database

import (
	"slices"
	"strings"
)

// routinePrivileges let a user see every stored routine of a database in
// information_schema.ROUTINES. Without one of them the list is silently
// empty: MySQL 8 and MariaDB both filter it by privilege (F23).
var routinePrivileges = []string{"ALL PRIVILEGES", "ALL", "EXECUTE", "CREATE ROUTINE", "ALTER ROUTINE", "SHOW_ROUTINE", "SHOW CREATE ROUTINE"}

// GrantCoversRoutines reports whether one SHOW GRANTS line lets its user see
// the routines of db.
func GrantCoversRoutines(grant, db string) bool {
	up := strings.ToUpper(grant)
	if !strings.HasPrefix(up, "GRANT ") {
		return false
	}
	on := strings.Index(up, " ON ")
	if on < 0 {
		return false // a role grant: GRANT role TO user
	}
	rest := grant[on+4:]
	to := strings.Index(strings.ToUpper(rest), " TO ")
	if to < 0 {
		return false
	}
	target := strings.TrimSpace(rest[:to])
	global := target == "*.*"
	if !global {
		schema, ok := strings.CutSuffix(target, ".*")
		if !ok {
			return false // a table or routine grant
		}
		schema = strings.Trim(schema, "`")
		schema = strings.ReplaceAll(schema, "``", "`")
		if !likeMatch(schema, db) {
			return false
		}
	}
	for _, p := range strings.Split(up[6:on], ",") {
		p = strings.TrimSpace(p)
		if slices.Contains(routinePrivileges, p) || (global && p == "SELECT") {
			return true
		}
	}
	return false
}

// likeMatch matches a database name against a grant pattern: % and _ are
// wildcards, \_ and \% are literal.
func likeMatch(pattern, s string) bool {
	if pattern == "" {
		return s == ""
	}
	switch c := pattern[0]; c {
	case '%':
		for i := 0; i <= len(s); i++ {
			if likeMatch(pattern[1:], s[i:]) {
				return true
			}
		}
		return false
	case '_':
		return s != "" && likeMatch(pattern[1:], s[1:])
	case '\\':
		if len(pattern) > 1 {
			return s != "" && s[0] == pattern[1] && likeMatch(pattern[2:], s[1:])
		}
	}
	return s != "" && s[0] == pattern[0] && likeMatch(pattern[1:], s[1:])
}
