// Package engines detects the external database utilities TugDB orchestrates.
//
// Phase 1 only detects tools on the machine running the CLI. Detecting tools on
// a remote server (over SSH or through the agent) comes with Phase 2, when
// execution placement is decided.
package engines

import (
	"context"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// Tool is one external binary.
type Tool struct {
	Name    string `json:"name"`
	Path    string `json:"path,omitempty"`
	Version string `json:"version,omitempty"`
	Found   bool   `json:"found"`
}

// Toolset is the set of tools found on one machine.
type Toolset map[string]Tool

// Has reports whether the named tool was found.
func (t Toolset) Has(name string) bool { return t[name].Found }

// Known tools, in the order they are reported.
var Known = []string{"mydumper", "myloader", "mysqldump", "mysql", "mariadb-dump", "mariadb", "mysqlbinlog", "xtrabackup", "mariadb-backup", "zstd"}

var versionRe = regexp.MustCompile(`\d+\.\d+(\.\d+)?(-\d+)?`)

// DetectLocal looks for each known tool on PATH and reads its version.
func DetectLocal(ctx context.Context) Toolset {
	out := Toolset{}
	for _, name := range Known {
		t := Tool{Name: name}
		if p, err := exec.LookPath(name); err == nil {
			t.Found, t.Path = true, p
			t.Version = version(ctx, p)
		}
		out[name] = t
	}
	return out
}

func version(ctx context.Context, path string) string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	b, err := exec.CommandContext(ctx, path, "--version").CombinedOutput()
	if err != nil && len(b) == 0 {
		return ""
	}
	first := strings.SplitN(string(b), "\n", 2)[0]
	return versionRe.FindString(first)
}
