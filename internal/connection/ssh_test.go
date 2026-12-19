package connection

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// A host recorded with only an ED25519 key must only be offered ED25519, or a
// server that prefers ECDSA fails verification with "key mismatch".
func TestKnownAlgorithmsLimitsToRecordedTypes(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	sshPub, _ := ssh.NewPublicKey(pub)
	path := filepath.Join(t.TempDir(), "known_hosts")
	line := knownhosts.Line([]string{knownhosts.Normalize("127.0.0.1:2222")}, sshPub)
	if err := os.WriteFile(path, []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cb, err := knownhosts.New(path)
	if err != nil {
		t.Fatal(err)
	}

	got := knownAlgorithms(cb, "127.0.0.1:2222")
	if !slices.Equal(got, []string{ssh.KeyAlgoED25519}) {
		t.Fatalf("algorithms = %v", got)
	}
	if got := knownAlgorithms(cb, "10.0.0.9:22"); got != nil {
		t.Fatalf("unknown host should give nil, got %v", got)
	}

	// The real key still verifies; another type is still rejected.
	if err := cb("127.0.0.1:2222", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 2222}, sshPub); err != nil {
		t.Fatalf("recorded key rejected: %v", err)
	}
	ec, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ecPub, _ := ssh.NewPublicKey(&ec.PublicKey)
	if err := cb("127.0.0.1:2222", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 2222}, ecPub); err == nil {
		t.Fatal("unrecorded key accepted")
	}
}
