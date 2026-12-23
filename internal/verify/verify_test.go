package verify

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestColumnExpr(t *testing.T) {
	cases := map[string]string{
		"int":       "IFNULL(CAST(`c` AS CHAR), '~')",
		"decimal":   "IFNULL(CAST(`c` AS CHAR), '~')",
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
	for _, typ := range []string{"float", "double", "REAL"} {
		if got, want := columnExpr(column{Name: "c", DataType: typ}), "IFNULL("+plainDecimal("CAST(`c` AS CHAR)")+", '~')"; got != want {
			t.Errorf("%s: got %s, want the plain decimal form", typ, got)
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

func TestIndexDiff(t *testing.T) {
	src := map[string]string{"PRIMARY": "unique (id)", "name": "unique (name)", "idx_c": "(customer_id, created(10))"}
	if d := indexDiff(src, src); d != "" {
		t.Errorf("same indexes reported: %s", d)
	}
	dst := map[string]string{"PRIMARY": "unique (id)", "name": "(name)", "idx_x": "(x)"}
	d := indexDiff(src, dst)
	for _, want := range []string{"indexes missing on the destination: idx_c", "extra indexes on the destination: idx_x", "name is (name), on the source unique (name)"} {
		if !strings.Contains(d, want) {
			t.Errorf("indexDiff lacks %q: %s", want, d)
		}
	}
	if (TableCheck{Name: "t", Destination: true, Indexes: d}).Problem() == "" {
		t.Error("an index difference is not a problem")
	}
	if p := (TableCheck{Name: "orders", Destination: true, ForeignKeys: "foreign keys missing on the destination: fk"}).Problem(); !strings.Contains(p, "fk") {
		t.Errorf("a missing foreign key is not a problem: %q", p)
	}
}

// plainDecimal was run on MariaDB 10.6, 11.4 and MySQL 8.0, 8.4 over 27,156
// FLOAT and DOUBLE values (see CHANGELOG); this checks its shape, and prints
// it for the lab with TUGDB_PRINT_SQL=1.
func TestPlainDecimal(t *testing.T) {
	e := plainDecimal("x")
	if os.Getenv("TUGDB_PRINT_SQL") != "" {
		fmt.Println(plainDecimal("CAST(`c` AS CHAR)"))
	}
	if !strings.HasPrefix(e, "IF(LOCATE('e',x)=0,x,") {
		t.Errorf("values without an e must pass through unchanged: %s", e)
	}
	for _, part := range []string{"REPEAT('0',-", "CONCAT('0.',", "SUBSTRING_INDEX(TRIM(LEADING '-' FROM x),'e',-1)"} {
		if !strings.Contains(e, part) {
			t.Errorf("missing %q in %s", part, e)
		}
	}
	if strings.Count(e, "(") != strings.Count(e, ")") {
		t.Errorf("unbalanced parentheses: %s", e)
	}
}

func TestExtraObjects(t *testing.T) {
	a, b := []string{"orders", "users"}, []string{"my_own", "orders"}
	o := ObjectCheck{Kind: "tables", Source: a, Destination: b, Missing: without(a, b), Extra: without(b, a)}
	if !slices.Equal(o.Missing, []string{"users"}) || !slices.Equal(o.Extra, []string{"my_own"}) {
		t.Fatalf("missing %v, extra %v", o.Missing, o.Extra)
	}
	if p := o.Problem(); !strings.Contains(p, "users") || strings.Contains(p, "my_own") {
		t.Errorf("only the missing table is a problem: %q", p)
	}
	o.Missing, o.Match = nil, true
	if p := o.Problem(); p != "" {
		t.Errorf("an extra table is a problem: %q", p)
	}
	r := &Result{Objects: []ObjectCheck{o, {Kind: "views", Match: true}, {Kind: "events", Match: true, Extra: []string{"nightly"}}}}
	if got := r.Extras(); got != "tables my_own; events nightly" {
		t.Errorf("Extras = %q", got)
	}
}

// Only changed rows of tables the source modified are excused.
func TestOnlySourceChanged(t *testing.T) {
	changed := TableCheck{Name: "hits", Destination: true, SourceRows: 9, DestRows: 5, SourceChanged: true}
	same := TableCheck{Name: "users", Destination: true, Match: true}
	noIndex := changed
	noIndex.Indexes = "index i missing"
	ok := []ObjectCheck{{Kind: "tables", Match: true}}
	for _, c := range []struct {
		name string
		r    Result
		want bool
	}{
		{"a changed table", Result{Tables: []TableCheck{changed, same}, Objects: ok}, true},
		{"nothing differs", Result{Tables: []TableCheck{same}, Objects: ok}, false},
		{"another table differs without a reason", Result{Tables: []TableCheck{changed, {Name: "x", Destination: true, SourceRows: 2, DestRows: 1}}, Objects: ok}, false},
		{"an index is missing too", Result{Tables: []TableCheck{noIndex}, Objects: ok}, false},
		{"an object is missing", Result{Tables: []TableCheck{changed}, Objects: []ObjectCheck{{Kind: "views"}}}, false},
		{"an owner is missing", Result{Tables: []TableCheck{changed}, Objects: ok, MissingDefiners: []string{"a@b"}}, false},
	} {
		if _, got := c.r.OnlySourceChanged(); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
