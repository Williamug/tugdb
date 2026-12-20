package runner

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/klauspost/compress/zstd"
)

// MySQL 8 → MariaDB (F25). MyDumper's schema files carry MySQL-only text
// that MariaDB refuses, so the restore fails on the first such statement
// (SP-08 findings 24, 28):
//
//   - the table option ENCRYPTION='N' (MyDumper writes it on the placeholder
//     table it creates for each view). 'N' means "not encrypted", MariaDB's
//     default, so it is removed. ENCRYPTION='Y' is left alone: dropping it
//     would silently store encrypted data in the clear.
//   - SET collation_connection = utf8mb4_0900_ai_ci before each view,
//     trigger and routine: the connection collation it was created with.
//     MariaDB before 11.4.5 doesn't know MySQL's 0900 collations, so it is
//     replaced by the closest one the destination has.
//
// Only the small *-schema* files are rewritten; data files are never touched.

var (
	encryptionOff = regexp.MustCompile(`(?i)\s+ENCRYPTION\s*=\s*'N'`)
	connCollation = regexp.MustCompile(`(?m)^(SET collation_connection\s*=\s*)'?([A-Za-z0-9_]+)'?(\s*;)`)
)

// collationFor returns the MariaDB collation to use for a MySQL one the
// destination lacks, or "" when there is no faithful equivalent.
func collationFor(mysql string, supported func(string) bool) string {
	var candidates []string
	switch {
	case strings.HasPrefix(mysql, "utf8mb4_0900_") && strings.HasSuffix(mysql, "_ai_ci"):
		// UCA 9.0, accent- and case-insensitive. Nearest before 11.4: UCA 5.2.
		candidates = []string{"utf8mb4_uca1400_ai_ci", "utf8mb4_unicode_520_ci", "utf8mb4_unicode_ci"}
	case mysql == "utf8mb4_0900_bin":
		candidates = []string{"utf8mb4_bin"}
	}
	for _, c := range candidates {
		if supported(c) {
			return c
		}
	}
	return ""
}

// SchemaFixes counts what AdjustSchemaForMariaDB changed.
type SchemaFixes struct {
	Encryption int               // tables whose ENCRYPTION='N' was removed
	Collations map[string]string // MySQL collation → replacement
	Objects    int               // views/triggers/routines whose connection collation was replaced
}

func (f SchemaFixes) String() string {
	var parts []string
	if f.Encryption > 0 {
		parts = append(parts, fmt.Sprintf("ENCRYPTION='N' removed from %d table definition(s)", f.Encryption))
	}
	for from, to := range f.Collations {
		parts = append(parts, fmt.Sprintf("connection collation %s → %s for %d view(s)/trigger(s)/routine(s)", from, to, f.Objects))
	}
	return strings.Join(parts, "; ")
}

// AdjustSchemaForMariaDB rewrites the dump's schema files in dir for a
// MariaDB destination. supported reports whether the destination knows a
// collation.
func AdjustSchemaForMariaDB(dir string, supported func(string) bool) (SchemaFixes, error) {
	fixes := SchemaFixes{Collations: map[string]string{}}
	files, err := filepath.Glob(filepath.Join(dir, "*-schema*.sql*"))
	if err != nil {
		return fixes, err
	}
	for _, path := range files {
		text, err := readDumpFile(path)
		if err != nil {
			return fixes, err
		}
		out := text
		name := strings.TrimSuffix(filepath.Base(path), ".zst")
		// Table definitions (including a view's placeholder table) only.
		if strings.HasSuffix(name, "-schema.sql") {
			if n := len(encryptionOff.FindAllIndex(out, -1)); n > 0 {
				out = encryptionOff.ReplaceAll(out, nil)
				fixes.Encryption += n
			}
		}
		var bad error
		out = connCollation.ReplaceAllFunc(out, func(m []byte) []byte {
			g := connCollation.FindSubmatch(m)
			coll := string(g[2])
			if supported(coll) {
				return m
			}
			to := collationFor(coll, supported)
			if to == "" {
				bad = fmt.Errorf("%s: the destination doesn't support collation %s and has no equivalent", filepath.Base(path), coll)
				return m
			}
			fixes.Collations[coll] = to
			fixes.Objects++
			return []byte(string(g[1]) + to + string(g[3]))
		})
		if bad != nil {
			return fixes, bad
		}
		if !bytes.Equal(out, text) {
			if err := writeDumpFile(path, out); err != nil {
				return fixes, err
			}
		}
	}
	return fixes, nil
}

func readDumpFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if !strings.HasSuffix(path, ".zst") {
		return io.ReadAll(f)
	}
	d, err := zstd.NewReader(f)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	return io.ReadAll(d)
}

// writeDumpFile replaces path atomically, compressed like the original.
func writeDumpFile(path string, data []byte) error {
	tmp := path + ".tugdb-tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	var w io.WriteCloser = f
	if strings.HasSuffix(path, ".zst") {
		if w, err = zstd.NewWriter(f); err != nil {
			f.Close()
			return err
		}
	}
	if _, err := w.Write(data); err != nil {
		f.Close()
		return err
	}
	if w != io.WriteCloser(f) {
		if err := w.Close(); err != nil {
			f.Close()
			return err
		}
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
