package database

import "testing"

func TestGrantCoversRoutines(t *testing.T) {
	cases := []struct {
		grant, db string
		want      bool
	}{
		// The lab's MySQL migration user: sees tables, not routines.
		{"GRANT SELECT, LOCK TABLES, SHOW VIEW, EVENT, TRIGGER ON `shop`.* TO `migrator`@`%`", "shop", false},
		{"GRANT RELOAD, PROCESS, REPLICATION SLAVE, REPLICATION CLIENT ON *.* TO `migrator`@`%`", "shop", false},
		// cPanel: ALL on a prefix pattern with an escaped underscore.
		{"GRANT ALL PRIVILEGES ON `acct\\_%`.* TO `acct_user`@`localhost`", "acct_shop", true},
		{"GRANT ALL PRIVILEGES ON `acct\\_%`.* TO `acct_user`@`localhost`", "acctXshop", false},
		{"GRANT ALL PRIVILEGES ON `acct\\_%`.* TO `acct_user`@`localhost`", "other", false},
		{"GRANT EXECUTE ON `shop`.* TO `u`@`%`", "shop", true},
		{"GRANT EXECUTE ON `shop`.* TO `u`@`%`", "shop2", false},
		{"GRANT SHOW_ROUTINE ON *.* TO `u`@`%`", "shop", true},
		{"GRANT SELECT ON *.* TO `u`@`%`", "shop", true},
		{"GRANT SELECT ON `shop`.* TO `u`@`%`", "shop", false},
		{"GRANT ALL PRIVILEGES ON *.* TO `root`@`localhost` WITH GRANT OPTION", "x", true},
		{"GRANT EXECUTE ON PROCEDURE `shop`.`p` TO `u`@`%`", "shop", false},
		{"GRANT SELECT ON `shop`.`orders` TO `u`@`%`", "shop", false},
		{"GRANT `app_role`@`%` TO `u`@`%`", "shop", false},
		{"GRANT USAGE ON *.* TO `u`@`%` IDENTIFIED BY PASSWORD '*AB'", "shop", false},
		{"GRANT EXECUTE ON `sh_p`.* TO `u`@`%`", "shop", true}, // _ is a wildcard
	}
	for _, c := range cases {
		if got := GrantCoversRoutines(c.grant, c.db); got != c.want {
			t.Errorf("GrantCoversRoutines(%q, %q) = %v, want %v", c.grant, c.db, got, c.want)
		}
	}
}
