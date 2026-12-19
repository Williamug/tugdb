package connection

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/williamug/tugdb/internal/app"
)

// DialSSH opens an SSH client to the connection's jump host.
//
// Host keys are always verified against known_hosts (see KnownHostsPath): an unknown or
// changed host key is an error, never silently accepted.
func DialSSH(ctx context.Context, s *SSH, passphrase string) (*ssh.Client, error) {
	khPath, err := KnownHostsPath()
	if err != nil {
		return nil, err
	}
	hostKeys, err := knownhosts.New(khPath)
	if err != nil {
		return nil, fmt.Errorf("load %s (connect once with ssh to add the host): %w", khPath, err)
	}

	auth, err := sshAuth(s, passphrase)
	if err != nil {
		return nil, err
	}

	addr := net.JoinHostPort(s.Host, strconv.Itoa(s.Port))
	cfg := &ssh.ClientConfig{
		User:            s.User,
		Auth:            auth,
		HostKeyCallback: hostKeys,
		// Offer only key types known_hosts holds for this host. Otherwise the
		// server may present a type that is not recorded (e.g. ECDSA when only
		// ED25519 is known) and verification fails with "key mismatch".
		HostKeyAlgorithms: knownAlgorithms(hostKeys, addr),
	}

	var d net.Dialer
	raw, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("ssh dial %s: %w", addr, err)
	}
	conn, chans, reqs, err := ssh.NewClientConn(raw, addr, cfg)
	if err != nil {
		raw.Close()
		return nil, fmt.Errorf("ssh handshake %s: %w", addr, err)
	}
	return ssh.NewClient(conn, chans, reqs), nil
}

// knownAlgorithms probes the known_hosts callback with a throwaway key: the
// resulting KeyError lists the keys recorded for addr. Nil means "no entry",
// which leaves the library defaults (and the unknown-host error) in place.
func knownAlgorithms(cb ssh.HostKeyCallback, addr string) []string {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil
	}
	probe, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		return nil
	}
	host, port, _ := net.SplitHostPort(addr)
	p, _ := strconv.Atoi(port)
	remote := &net.TCPAddr{IP: net.ParseIP(host), Port: p}
	if remote.IP == nil {
		remote.IP = net.IPv4zero
	}

	var ke *knownhosts.KeyError
	if !errors.As(cb(addr, remote, probe.PublicKey()), &ke) || len(ke.Want) == 0 {
		return nil
	}
	var algos []string
	for _, k := range ke.Want {
		switch t := k.Key.Type(); t {
		case ssh.KeyAlgoRSA:
			algos = append(algos, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSA)
		default:
			algos = append(algos, t)
		}
	}
	return algos
}

// KnownHostsPath is $TUGDB_SSH_KNOWN_HOSTS if set, else ~/.ssh/known_hosts.
// The override lets test labs keep their host keys out of the user's file.
func KnownHostsPath() (string, error) {
	if p := os.Getenv(app.EnvPrefix + "_SSH_KNOWN_HOSTS"); p != "" {
		return expandHome(p), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".ssh", "known_hosts"), nil
}

func sshAuth(s *SSH, passphrase string) ([]ssh.AuthMethod, error) {
	if s.KeyPath != "" {
		pem, err := os.ReadFile(expandHome(s.KeyPath))
		if err != nil {
			return nil, fmt.Errorf("read ssh key: %w", err)
		}
		var signer ssh.Signer
		if passphrase != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase(pem, []byte(passphrase))
		} else {
			signer, err = ssh.ParsePrivateKey(pem)
		}
		var missing *ssh.PassphraseMissingError
		if errors.As(err, &missing) {
			return nil, errors.New("ssh key is encrypted: store its passphrase with 'connection add --ssh-passphrase'")
		}
		if err != nil {
			return nil, fmt.Errorf("parse ssh key: %w", err)
		}
		return []ssh.AuthMethod{ssh.PublicKeys(signer)}, nil
	}

	sock := os.Getenv("SSH_AUTH_SOCK")
	if sock == "" {
		return nil, errors.New("no ssh key path given and SSH_AUTH_SOCK is not set")
	}
	conn, err := net.Dial("unix", sock)
	if err != nil {
		return nil, fmt.Errorf("connect to ssh-agent: %w", err)
	}
	return []ssh.AuthMethod{ssh.PublicKeysCallback(agent.NewClient(conn).Signers)}, nil
}

func expandHome(p string) string {
	if len(p) > 1 && p[:2] == "~/" {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}
