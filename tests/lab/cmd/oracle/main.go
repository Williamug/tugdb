// Command oracle decides, independently of TugDB, whether two schemas hold the
// same data (ADR 0004). It shares no code with TugDB on purpose, so a bug in
// TugDB's own verifier cannot hide a bug in TugDB's migration.
//
// Method: read every row of every base table on both sides, encode each value
// canonically, hash each row, sort the row hashes (so order and collation do
// not matter, and duplicate rows count), and compare per-table digests. It also
// compares the lists of views, triggers, procedures and functions.
//
//	go run ./tests/lab/cmd/oracle --a 'root:root-pass@tcp(127.0.0.1:13306)/acct_shop' --b 'root:root-pass@tcp(127.0.0.1:13309)/acct_shop'
package main

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/go-sql-driver/mysql"
)

func main() {
	a := flag.String("a", "", "source DSN including the schema, e.g. user:pass@tcp(host:port)/db")
	b := flag.String("b", "", "destination DSN including the schema")
	flag.Parse()
	if *a == "" || *b == "" {
		log.Fatal("--a and --b are required")
	}
	A, B := open(*a), open(*b)
	defer A.db.Close()
	defer B.db.Close()

	ok := true
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "TABLE\tROWS A\tROWS B\tRESULT")

	tablesA, tablesB := A.list("SELECT TABLE_NAME FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE() AND TABLE_TYPE = 'BASE TABLE'"),
		B.list("SELECT TABLE_NAME FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE() AND TABLE_TYPE = 'BASE TABLE'")
	jsonCols := union(A.jsonColumns(), B.jsonColumns())

	for _, t := range union(tablesA, tablesB) {
		inA, inB := slices.Contains(tablesA, t), slices.Contains(tablesB, t)
		if !inA || !inB {
			ok = false
			fmt.Fprintf(tw, "%s\t%s\t%s\tMISSING on %s\n", t, present(inA), present(inB), map[bool]string{true: "B", false: "A"}[inA])
			continue
		}
		nA, dA, errA := A.digest(t, jsonCols)
		nB, dB, errB := B.digest(t, jsonCols)
		switch {
		case errA != nil || errB != nil:
			ok = false
			fmt.Fprintf(tw, "%s\t-\t-\tERROR %v %v\n", t, errA, errB)
		case nA != nB:
			ok = false
			fmt.Fprintf(tw, "%s\t%d\t%d\tROW COUNT DIFFERS\n", t, nA, nB)
		case dA != dB:
			ok = false
			fmt.Fprintf(tw, "%s\t%d\t%d\tDATA DIFFERS\n", t, nA, nB)
		default:
			fmt.Fprintf(tw, "%s\t%d\t%d\tidentical\n", t, nA, nB)
		}
	}
	tw.Flush()

	fmt.Println()
	objects := []struct{ kind, query string }{
		{"views", "SELECT TABLE_NAME FROM information_schema.VIEWS WHERE TABLE_SCHEMA = DATABASE()"},
		{"triggers", "SELECT TRIGGER_NAME FROM information_schema.TRIGGERS WHERE TRIGGER_SCHEMA = DATABASE()"},
		{"procedures", "SELECT ROUTINE_NAME FROM information_schema.ROUTINES WHERE ROUTINE_SCHEMA = DATABASE() AND ROUTINE_TYPE = 'PROCEDURE'"},
		{"functions", "SELECT ROUTINE_NAME FROM information_schema.ROUTINES WHERE ROUTINE_SCHEMA = DATABASE() AND ROUTINE_TYPE = 'FUNCTION'"},
		{"foreign keys", "SELECT CONSTRAINT_NAME FROM information_schema.REFERENTIAL_CONSTRAINTS WHERE CONSTRAINT_SCHEMA = DATABASE()"},
		// Every index as one line built by the server: table.index, U(nique)
		// or N, then its columns in order with prefix lengths.
		{"indexes", `SELECT CONCAT(TABLE_NAME, '.', INDEX_NAME, ' ', IF(MIN(NON_UNIQUE) = 0, 'U', 'N'), ' ',
			GROUP_CONCAT(CONCAT(IFNULL(COLUMN_NAME, '?'), IFNULL(CONCAT('/', SUB_PART), '')) ORDER BY SEQ_IN_INDEX SEPARATOR ','))
			FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = DATABASE() GROUP BY TABLE_NAME, INDEX_NAME`},
	}
	for _, o := range objects {
		la, lb := A.list(o.query), B.list(o.query)
		if slices.Equal(la, lb) {
			fmt.Printf("%-13s identical (%d)\n", o.kind, len(la))
			continue
		}
		ok = false
		fmt.Printf("%-13s DIFFER: only in A=%v only in B=%v\n", o.kind, minus(la, lb), minus(lb, la))
	}

	// The sql_mode a trigger or routine was created with changes how it
	// behaves (F27). Compared per object present on both sides, ignoring
	// order, case and the values MySQL 8 removed without effect.
	ma, mb := A.objectModes(), B.objectModes()
	modesOK := true
	for name, a := range ma {
		if b, found := mb[name]; found && a != b {
			modesOK = false
			fmt.Printf("%-13s DIFFER: %s A=%q B=%q\n", "sql_mode", name, a, b)
		}
	}
	if modesOK {
		fmt.Printf("%-13s identical (%d objects)\n", "sql_mode", len(ma))
	}
	ok = ok && modesOK

	fmt.Println()
	if !ok {
		fmt.Println("ORACLE: DIFFERENT")
		os.Exit(1)
	}
	fmt.Println("ORACLE: IDENTICAL")
}

type side struct{ db *sql.DB }

func open(dsn string) side {
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		log.Fatal(err)
	}
	// Same session settings on both sides: UTC for TIMESTAMP, binary-safe reads.
	cfg.Params = map[string]string{"time_zone": "'+00:00'"}
	cfg.MaxAllowedPacket = 0
	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		log.Fatal(err)
	}
	if err := db.Ping(); err != nil {
		log.Fatalf("connect %s: %v", cfg.Addr, err)
	}
	return side{db}
}

func (s side) list(q string) []string {
	rows, err := s.db.Query(q)
	if err != nil {
		log.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		rows.Scan(&v)
		out = append(out, v)
	}
	slices.Sort(out)
	return out
}

// objectModes maps "kind name" to its sql_mode, as a sorted set.
func (s side) objectModes() map[string]string {
	rows, err := s.db.Query(`
		SELECT 'trigger', TRIGGER_NAME, SQL_MODE FROM information_schema.TRIGGERS WHERE TRIGGER_SCHEMA = DATABASE()
		UNION ALL SELECT LOWER(ROUTINE_TYPE), ROUTINE_NAME, SQL_MODE FROM information_schema.ROUTINES WHERE ROUTINE_SCHEMA = DATABASE()
		UNION ALL SELECT 'event', EVENT_NAME, SQL_MODE FROM information_schema.EVENTS WHERE EVENT_SCHEMA = DATABASE()`)
	if err != nil {
		log.Fatal(err)
	}
	defer rows.Close()
	ignore := map[string]bool{"NO_AUTO_CREATE_USER": true, "NO_FIELD_OPTIONS": true, "NO_KEY_OPTIONS": true, "NO_TABLE_OPTIONS": true}
	out := map[string]string{}
	for rows.Next() {
		var kind, name, mode string
		if err := rows.Scan(&kind, &name, &mode); err != nil {
			log.Fatal(err)
		}
		set := []string{}
		for _, m := range strings.FieldsFunc(strings.ToUpper(mode), func(r rune) bool { return r == ',' || r == ' ' }) {
			if m == "INVALID_DATES" { // MariaDB's routine name for ALLOW_INVALID_DATES
				m = "ALLOW_INVALID_DATES"
			}
			if !ignore[m] {
				set = append(set, m)
			}
		}
		slices.Sort(set)
		out[kind+" "+name] = strings.Join(set, ",")
	}
	return out
}

var jsonValidRe = regexp.MustCompile("(?i)json_valid\\(`?([A-Za-z0-9_]+)`?\\)")

// jsonColumns returns "table.column" for JSON columns. MySQL reports type json;
// MariaDB stores JSON as LONGTEXT with a json_valid() check constraint.
func (s side) jsonColumns() []string {
	out := s.list("SELECT CONCAT(TABLE_NAME, '.', COLUMN_NAME) FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND DATA_TYPE = 'json'")
	rows, err := s.db.Query("SELECT TABLE_NAME, CHECK_CLAUSE FROM information_schema.CHECK_CONSTRAINTS WHERE CONSTRAINT_SCHEMA = DATABASE()")
	if err != nil {
		return out // Older servers have no CHECK_CONSTRAINTS table.
	}
	defer rows.Close()
	for rows.Next() {
		var t, clause string
		rows.Scan(&t, &clause)
		if m := jsonValidRe.FindStringSubmatch(clause); m != nil {
			out = append(out, t+"."+m[1])
		}
	}
	return out
}

// digest returns the row count and an order-independent digest of the table.
func (s side) digest(table string, jsonCols []string) (int, string, error) {
	// The text protocol, like a logical dump: a FLOAT arrives as the server
	// prints it, rounded to 6 significant digits, which is the precision a
	// logical copy keeps (F30). Reading with the binary protocol (a query
	// parameter) gives its raw 4 bytes instead, and then every migrated FLOAT
	// with more digits differs.
	rows, err := s.db.Query("SELECT * FROM `" + strings.ReplaceAll(table, "`", "``") + "`")
	if err != nil {
		return 0, "", err
	}
	defer rows.Close()
	cols, _ := rows.ColumnTypes()
	vals := make([]sql.RawBytes, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	var hashes [][32]byte
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return 0, "", err
		}
		h := sha256.New()
		for i, c := range cols {
			if vals[i] == nil {
				h.Write([]byte{0})
				continue
			}
			v := canonical(c, vals[i], slices.Contains(jsonCols, table+"."+c.Name()))
			h.Write([]byte{1})
			binary.Write(h, binary.BigEndian, uint64(len(v)))
			h.Write(v)
		}
		var sum [32]byte
		copy(sum[:], h.Sum(nil))
		hashes = append(hashes, sum)
	}
	if err := rows.Err(); err != nil {
		return 0, "", err
	}
	slices.SortFunc(hashes, func(x, y [32]byte) int { return bytes.Compare(x[:], y[:]) })
	all := sha256.New()
	for _, x := range hashes {
		all.Write(x[:])
	}
	return len(hashes), hex.EncodeToString(all.Sum(nil)), nil
}

// canonical normalises representations that legitimately differ between
// servers while the value is the same: JSON formatting and float printing.
// Everything else is compared byte for byte.
func canonical(c *sql.ColumnType, v []byte, isJSON bool) []byte {
	if isJSON {
		var x any
		d := json.NewDecoder(bytes.NewReader(v))
		d.UseNumber()
		if d.Decode(&x) == nil {
			out, _ := json.Marshal(normJSON(x)) // Go sorts object keys.
			return out
		}
		return v
	}
	switch c.DatabaseTypeName() {
	case "FLOAT":
		if f, err := strconv.ParseFloat(string(v), 32); err == nil {
			return []byte(strconv.FormatFloat(f, 'g', -1, 32))
		}
	case "DOUBLE":
		if f, err := strconv.ParseFloat(string(v), 64); err == nil {
			return []byte(strconv.FormatFloat(f, 'g', -1, 64))
		}
	}
	return v
}

// normJSON makes numbers comparable: integers stay exact, other numbers are
// compared as float64 (servers print 19.990 and 19.99 for the same value).
func normJSON(x any) any {
	switch v := x.(type) {
	case map[string]any:
		for k, e := range v {
			v[k] = normJSON(e)
		}
	case []any:
		for i, e := range v {
			v[i] = normJSON(e)
		}
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return i
		}
		if f, err := v.Float64(); err == nil {
			return f
		}
	}
	return x
}

// minus lists what a has and b doesn't.
func minus(a, b []string) []string {
	var out []string
	for _, x := range a {
		if !slices.Contains(b, x) {
			out = append(out, x)
		}
	}
	return out
}

func union(a, b []string) []string {
	out := slices.Concat(a, b)
	slices.Sort(out)
	return slices.Compact(out)
}

func present(b bool) string {
	if b {
		return "yes"
	}
	return "-"
}
