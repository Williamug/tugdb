package migrate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Installed as a symlink in the PATH (install script, Homebrew), tug must find
// the runners where it really is, not next to the link.
func TestRunnerNearFollowsSymlinks(t *testing.T) {
	dir := t.TempDir()
	pkg, bin := filepath.Join(dir, "lib", "tugdb"), filepath.Join(dir, "bin")
	for _, d := range []string{pkg, bin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"tug", "tug-linux-amd64"} {
		if err := os.WriteFile(filepath.Join(pkg, f), []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(bin, "tug")
	if err := os.Symlink(filepath.Join(pkg, "tug"), link); err != nil {
		t.Fatal(err)
	}
	got, err := runnerNear(link, "darwin/arm64", "linux", "amd64")
	if err != nil {
		t.Fatal(err)
	}
	if want, _ := filepath.EvalSymlinks(filepath.Join(pkg, "tug-linux-amd64")); got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	// A missing runner names where it was expected and how to fix it.
	if _, err := runnerNear(link, "darwin/arm64", "linux", "arm64"); err == nil || !strings.Contains(err.Error(), "tug-linux-arm64") || !strings.Contains(err.Error(), "Reinstall") {
		t.Errorf("missing runner: %v", err)
	}
	// On a Linux computer of the server's architecture, tug is its own runner.
	if got, err := runnerNear(link, "linux/amd64", "linux", "amd64"); err != nil || !strings.HasSuffix(got, filepath.Join("lib", "tugdb", "tug")) {
		t.Errorf("same platform: %s, %v", got, err)
	}
}
