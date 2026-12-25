// Command seed fills a schema with "hostile" data: the values and objects that
// break database migrations in practice. Output is deterministic for a given
// --scale, so runs are reproducible.
//
//	go run ./tests/lab/cmd/seed --dsn 'root:root-pass@tcp(127.0.0.1:13306)/' --schema acct_shop --definer "'acct_olddev'@'localhost'"
package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math/rand/v2"
	"strings"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

// Names that break naive encoding handling: emoji (4-byte UTF-8), RTL scripts,
// CJK, combining characters, quotes, backslashes, newlines, NUL-adjacent bytes.
var names = []string{
	"Nakato Achieng", "José Müller", "Zoë O'Brien", "李小龙", "محمد علي", "Ωmega 🚀 Rocket",
	"Back\\slash", "Quote \"double\" 'single'", "Line\nBreak", "Tab\tSeparated",
	"Ǹ̴̡ö́ŗm̃a̧l̈i̇z̧e", "👨‍👩‍👧‍👦 Family", "Ñandú", "Dvořák", "Ssempala Kato", "  padded  ",
}

func main() {
	dsn := flag.String("dsn", "", "root DSN, e.g. root:pass@tcp(127.0.0.1:13306)/")
	schema := flag.String("schema", "acct_shop", "schema to (re)create")
	scale := flag.Int("scale", 1, "row multiplier (size ≈ 19 MB + 1.6 MB × scale)")
	definer := flag.String("definer", "", "DEFINER for triggers, views and procedures, e.g. 'acct_olddev'@'localhost'")
	bigBlobs := flag.Int("big-blobs", 3, "number of 6 MB blobs (larger than a 4 MB max_allowed_packet)")
	flag.Parse()
	if *dsn == "" {
		log.Fatal("--dsn is required")
	}

	// Seeding needs room for the 6 MB blobs, and permissive sql_mode for zero dates.
	db, err := sql.Open("mysql", *dsn+"?multiStatements=true&maxAllowedPacket=0&time_zone=%27%2B00%3A00%27&sql_mode=%27%27&charset=utf8mb4")
	if err != nil {
		log.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	defer db.Close()

	s := &seeder{db: db, schema: *schema, rng: rand.New(rand.NewPCG(42, uint64(*scale)))}
	start := time.Now()
	s.exec("DROP DATABASE IF EXISTS `%s`", *schema)
	s.exec("CREATE DATABASE `%s` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci", *schema)
	s.exec("USE `%s`", *schema)
	s.createTables()
	s.fill(*scale, *bigBlobs)
	s.createObjects(*definer)
	log.Printf("seeded %s (scale %d) in %s", *schema, *scale, time.Since(start).Round(time.Millisecond))
}

type seeder struct {
	db     *sql.DB
	schema string
	rng    *rand.Rand
}

func (s *seeder) exec(q string, args ...any) {
	if len(args) > 0 {
		q = fmt.Sprintf(q, args...)
	}
	if _, err := s.db.Exec(q); err != nil {
		log.Fatalf("%v\n  in: %.300s", err, q)
	}
}

func (s *seeder) createTables() {
	s.exec(`
CREATE TABLE customers (
  id INT AUTO_INCREMENT PRIMARY KEY,
  name VARCHAR(100) NOT NULL,
  email VARCHAR(190) NOT NULL UNIQUE,
  bio TEXT NULL,
  created_at DATETIME(6) NOT NULL,
  updated_at TIMESTAMP NULL DEFAULT NULL
) ENGINE=InnoDB;

CREATE TABLE orders (
  id BIGINT PRIMARY KEY,
  customer_id INT NOT NULL,
  total DECIMAL(65,30) NOT NULL,
  discount DECIMAL(5,2) NULL,
  rate DOUBLE NULL,
  ratio FLOAT NULL,
  status ENUM('new','paid','shipped','refunded') NOT NULL,
  flags SET('gift','express','fragile') NOT NULL DEFAULT '',
  total_cents BIGINT AS (ROUND(total * 100)) STORED,
  note VARCHAR(255) NULL,
  CONSTRAINT fk_orders_customer FOREIGN KEY (customer_id) REFERENCES customers(id)
) ENGINE=InnoDB;

CREATE TABLE attachments (
  id INT PRIMARY KEY,
  filename VARCHAR(255) NOT NULL,
  data LONGBLOB NULL
) ENGINE=InnoDB;

CREATE TABLE legacy_latin1 (
  id INT PRIMARY KEY,
  title VARCHAR(100) CHARACTER SET latin1 COLLATE latin1_swedish_ci NOT NULL
) ENGINE=InnoDB;

CREATE TABLE mojibake (
  id INT PRIMARY KEY,
  txt VARCHAR(255) NOT NULL
) ENGINE=InnoDB;

CREATE TABLE audit_log (
  msg TEXT NOT NULL,
  at DATETIME NOT NULL
) ENGINE=MyISAM;

CREATE TABLE sessions_nokey (
  payload VARBINARY(255) NULL,
  ip VARBINARY(16) NULL,
  last_seen DATETIME NULL
) ENGINE=InnoDB;

CREATE TABLE json_docs (
  id INT PRIMARY KEY,
  doc JSON NULL
) ENGINE=InnoDB;

CREATE TABLE dates_edge (
  id INT PRIMARY KEY,
  d DATE NULL,
  dt DATETIME NULL,
  ts TIMESTAMP NULL DEFAULT NULL,
  t TIME NULL,
  y YEAR NULL
) ENGINE=InnoDB;

CREATE TABLE numbers_edge (
  id INT PRIMARY KEY,
  b BIT(8) NULL,
  big_unsigned BIGINT UNSIGNED NULL,
  tiny TINYINT NULL,
  dec_neg DECIMAL(10,4) NULL,
  dbl DOUBLE NULL
) ENGINE=InnoDB;`)
}

func (s *seeder) fill(scale, bigBlobs int) {
	r := s.rng
	nCustomers := 1000 * scale
	base := time.Date(2019, 1, 1, 0, 0, 0, 0, time.UTC)

	rows := make([]string, 0, 500)
	flush := func(table, cols string) {
		if len(rows) == 0 {
			return
		}
		s.exec("INSERT INTO %s (%s) VALUES %s", table, cols, strings.Join(rows, ","))
		rows = rows[:0]
	}

	for i := 1; i <= nCustomers; i++ {
		name := names[i%len(names)]
		var bio = "NULL"
		if i%3 != 0 {
			bio = quote(strings.Repeat(name+" — ", 1+i%20))
		}
		updated := "NULL"
		if i%2 == 0 {
			updated = quote(base.Add(time.Duration(i) * time.Hour).Format("2006-01-02 15:04:05"))
		}
		created := base.Add(time.Duration(i)*time.Minute + time.Duration(r.IntN(999999))*time.Microsecond)
		rows = append(rows, fmt.Sprintf("(%d,%s,%s,%s,%s,%s)", i, quote(name), quote(fmt.Sprintf("user%d@example.com", i)),
			bio, quote(created.Format("2006-01-02 15:04:05.000000")), updated))
		if len(rows) == 500 {
			flush("customers", "id,name,email,bio,created_at,updated_at")
		}
	}
	flush("customers", "id,name,email,bio,created_at,updated_at")

	statuses := []string{"new", "paid", "shipped", "refunded"}
	flagSets := []string{"", "gift", "express,fragile", "gift,express,fragile"}
	for i := 1; i <= 5000*scale; i++ {
		total := fmt.Sprintf("%d.%030d", r.IntN(100000), r.Uint64()%1e18)
		discount := "NULL"
		if i%4 == 0 {
			discount = fmt.Sprintf("%d.%02d", r.IntN(100), r.IntN(100))
		}
		note := "NULL"
		if i%5 == 0 {
			note = quote(names[r.IntN(len(names))])
		}
		rows = append(rows, fmt.Sprintf("(%d,%d,%s,%s,%v,%v,'%s','%s',%s)", int64(i)*1_000_003, 1+r.IntN(nCustomers), total, discount,
			r.Float64()*1e6, float32(r.Float64()), statuses[i%4], flagSets[i%4], note))
		if len(rows) == 500 {
			flush("orders", "id,customer_id,total,discount,rate,ratio,status,flags,note")
		}
	}
	flush("orders", "id,customer_id,total,discount,rate,ratio,status,flags,note")

	// Small binaries, every byte value included, plus a few larger than 4 MB.
	for i := 1; i <= 200*scale; i++ {
		b := make([]byte, 256+r.IntN(4096))
		for j := range b {
			b[j] = byte(r.IntN(256))
		}
		data := fmt.Sprintf("X'%X'", b)
		if i%10 == 0 {
			data = "NULL"
		}
		rows = append(rows, fmt.Sprintf("(%d,%s,%s)", i, quote(fmt.Sprintf("file-%d.bin", i)), data))
		if len(rows) == 50 {
			flush("attachments", "id,filename,data")
		}
	}
	flush("attachments", "id,filename,data")
	// Above the small ones' ids, which pass a million from scale 5000 on.
	bigID := max(1_000_000, 200*scale+1)
	for i := 0; i < bigBlobs; i++ {
		b := bytes.Repeat([]byte{byte(i), 0x00, 0xFF, 0x27, 0x5C}, 6*1024*1024/5)
		s.exec("INSERT INTO attachments (id,filename,data) VALUES (%d,'big-%d.bin',X'%X')", bigID+i, i, b)
	}

	for i, t := range []string{"Café crème", "Über straße", "Smörgåsbord", "naïve façade", "Ærø"} {
		s.exec("INSERT INTO legacy_latin1 VALUES (%d, %s)", i+1, quote(t))
	}
	// Text that was already double-encoded on the source. It must arrive byte-identical.
	for i, t := range []string{"CafÃ© crÃ¨me", "Ã¼ber", "â€œquotedâ€\u009d", "ðŸš€"} {
		s.exec("INSERT INTO mojibake VALUES (%d, %s)", i+1, quote(t))
	}

	for i := 0; i < 2000*scale; i++ {
		rows = append(rows, fmt.Sprintf("(%s,%s)", quote(fmt.Sprintf("event %d by %s", i, names[i%len(names)])),
			quote(base.Add(time.Duration(i)*time.Second).Format("2006-01-02 15:04:05"))))
		if len(rows) == 500 {
			flush("audit_log", "msg,at")
		}
	}
	flush("audit_log", "msg,at")
	// Duplicate rows on purpose: without a key, they are indistinguishable.
	for i := 0; i < 1000*scale; i++ {
		rows = append(rows, fmt.Sprintf("(X'%016X',X'%08X',%s)", r.Uint64()%50, r.Uint32()%10, "'2024-02-29 12:00:00'"))
		if len(rows) == 500 {
			flush("sessions_nokey", "payload,ip,last_seen")
		}
	}
	flush("sessions_nokey", "payload,ip,last_seen")

	for i := 1; i <= 500*scale; i++ {
		doc := map[string]any{
			"zeta": i, "alpha": names[i%len(names)], "nested": map[string]any{"b": []any{1, "two", 3.5, nil, true}, "a": nil},
			"price": 19.990, "big": 9007199254740993, "empty": map[string]any{},
		}
		js, _ := json.Marshal(doc)
		v := quote(string(js))
		if i%7 == 0 {
			v = "NULL"
		}
		rows = append(rows, fmt.Sprintf("(%d,%s)", i, v))
		if len(rows) == 500 {
			flush("json_docs", "id,doc")
		}
	}
	flush("json_docs", "id,doc")

	s.exec(`INSERT INTO dates_edge VALUES
 (1,'0000-00-00','0000-00-00 00:00:00',NULL,'00:00:00',0000),
 (2,'1000-01-01','1000-01-01 00:00:00','1970-01-01 00:00:01','-838:59:59',1901),
 (3,'9999-12-31','9999-12-31 23:59:59','2038-01-19 03:14:07','838:59:59',2155),
 (4,'2024-02-29','2024-03-31 02:30:00','2024-03-31 01:30:00','12:34:56',2024),
 (5,NULL,NULL,NULL,NULL,NULL),
 (6,'2019-00-15','2019-11-00 10:00:00',NULL,'-00:00:01',1999)`)
	// Invalid dates a server stores under ALLOW_INVALID_DATES (F26): a restore
	// under another sql_mode silently turns them into 0000-00-00.
	s.exec(`SET SESSION sql_mode = 'ALLOW_INVALID_DATES';
INSERT INTO dates_edge VALUES (7,'2024-02-30','2023-02-29 12:00:00',NULL,NULL,NULL);
SET SESSION sql_mode = ''`)

	s.exec(`INSERT INTO numbers_edge VALUES
 (1,b'00000000',0,-128,-999999.9999,-0.0),
 (2,b'11111111',18446744073709551615,127,999999.9999,1.7976931348623157e308),
 (3,b'10101010',9007199254740993,0,0.0001,2.2250738585072014e-308),
 (4,NULL,NULL,NULL,NULL,NULL)`)
}

func (s *seeder) createObjects(definer string) {
	def := ""
	if definer != "" {
		def = "DEFINER=" + definer + " "
	}
	s.exec("CREATE %sVIEW v_customer_totals AS SELECT c.id, c.name, COUNT(o.id) AS orders, SUM(o.total) AS spent FROM customers c LEFT JOIN orders o ON o.customer_id = c.id GROUP BY c.id, c.name", def)
	s.exec("CREATE %sTRIGGER orders_bi BEFORE INSERT ON orders FOR EACH ROW SET NEW.note = COALESCE(NEW.note, 'created by trigger')", def)
	s.exec("CREATE %sPROCEDURE sp_customer_count(OUT n INT) SELECT COUNT(*) INTO n FROM customers", def)
	s.exec("CREATE %sFUNCTION fn_order_total(oid BIGINT) RETURNS DECIMAL(65,30) READS SQL DATA RETURN (SELECT total FROM orders WHERE id = oid)", def)
}

// quote renders a string literal safely for MySQL/MariaDB with NO_BACKSLASH_ESCAPES off.
func quote(v string) string {
	r := strings.NewReplacer(`\`, `\\`, `'`, `\'`, "\x00", `\0`, "\n", `\n`, "\r", `\r`, "\x1a", `\Z`)
	return "'" + r.Replace(v) + "'"
}
