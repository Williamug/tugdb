package verify

import (
	"slices"
	"strings"
	"testing"
)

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
		if got := grantCoversRoutines(c.grant, c.db); got != c.want {
			t.Errorf("grantCoversRoutines(%q, %q) = %v, want %v", c.grant, c.db, got, c.want)
		}
	}
}

func TestColumnExpr(t *testing.T) {
	cases := map[string]string{
		"int":       "IFNULL(CAST(`c` AS CHAR), '~')",
		"double":    "IFNULL(CAST(`c` AS CHAR), '~')",
		"timestamp": "IFNULL(CAST(`c` AS CHAR), '~')",
		"bit":       "IFNULL(CAST(`c`+0 AS CHAR), '~')",
		"json":      "IFNULL(MD5(CAST(`c` AS CHAR)), '~')",
		"longtext":  "IFNULL(MD5(`c`), '~')",
		"varbinary": "IFNULL(MD5(`c`), '~')",
		"enum":      "IFNULL(MD5(`c`), '~')",
		"geometry":  "IFNULL(MD5(`c`), '~')",
	}
	for typ, want := range cases {
		if got := columnExpr(column{Name: "c", DataType: typ}); got != want {
			t.Errorf("%s: got %s, want %s", typ, got, want)
		}
	}
	if got := columnExpr(column{Name: "we`ird", DataType: "INT"}); !strings.Contains(got, "`we``ird`") {
		t.Errorf("identifier not quoted: %s", got)
	}
}

// The NULL marker must not be producible by any rendering, or NULL and a
// real value would hash the same.
func TestNullMarkerIsUnambiguous(t *testing.T) {
	for _, s := range []string{"0", "-1.5e+30", "2024-02-29 23:59:59.999999", "838:59:59", "d41d8cd98f00b204e9800998ecf8427e"} {
		if strings.Contains(s, "~") {
			t.Fatalf("rendering %q contains the NULL marker", s)
		}
	}
}

func TestCompareNumeric(t *testing.T) {
	in := []string{"10", "-2", "9", "0", "-10", "100", "1"}
	slices.SortFunc(in, compareNumeric)
	want := []string{"-10", "-2", "0", "1", "9", "10", "100"}
	if !slices.Equal(in, want) {
		t.Fatalf("got %v, want %v", in, want)
	}
}

func TestColumnDiff(t *testing.T) {
	a := []column{{Name: "id"}, {Name: "name"}, {Name: "bio"}}
	if d := columnDiff(a, a); d != "" {
		t.Fatalf("same columns reported: %s", d)
	}
	b := []column{{Name: "id"}, {Name: "name"}, {Name: "notes"}}
	d := columnDiff(a, b)
	if !strings.Contains(d, "missing on the destination: bio") || !strings.Contains(d, "extra column(s) on the destination: notes") {
		t.Fatalf("got %q", d)
	}
}

func TestProblem(t *testing.T) {
	cases := []struct {
		tc   TableCheck
		want string
	}{
		{TableCheck{Name: "t"}, "table t is missing on the destination"},
		{TableCheck{Name: "t", Destination: true, SourceRows: 5, DestRows: 4}, "table t: 5 rows on source, 4 on destination"},
		{TableCheck{Name: "t", Destination: true, SourceRows: 5, DestRows: 5, Content: "different", Ranges: []string{"id 1–16"}},
			"table t: same number of rows, but content differs in id 1–16"},
		{TableCheck{Name: "t", Destination: true, SourceRows: 5, DestRows: 5, Content: "different"},
			"table t: same number of rows, but content differs"},
	}
	for _, c := range cases {
		if got := c.tc.Problem(); got != c.want {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
}

func TestNormalizeSQLMode(t *testing.T) {
	cases := map[string]string{
		"":                                  "",
		"STRICT_TRANS_TABLES,NO_ZERO_DATE":  "NO_ZERO_DATE,STRICT_TRANS_TABLES",
		"no_zero_date, strict_trans_tables": "NO_ZERO_DATE,STRICT_TRANS_TABLES",
		"NO_AUTO_CREATE_USER,NO_ENGINE_SUBSTITUTION": "NO_ENGINE_SUBSTITUTION",
		"NO_AUTO_CREATE_USER":                        "",
	}
	for in, want := range cases {
		if got := NormalizeSQLMode(in); got != want {
			t.Errorf("NormalizeSQLMode(%q) = %q, want %q", in, got, want)
		}
	}
}
