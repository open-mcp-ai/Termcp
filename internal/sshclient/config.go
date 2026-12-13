package sshclient

import (
	"fmt"
	"os"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// defaultDialTimeout is the fallback TCP dial timeout when none is configured.
// Shared by BuildClientConfig and DialConn so the default stays consistent.
const defaultDialTimeout = 30 * time.Second

// KeyboardInteractive answers ONE round of an SSH keyboard-interactive
// challenge. The signature is the one x/crypto calls, unchanged: the server
// asks `name`/`instruction` plus 1..N questions during the handshake, and the
// answers must line up with the questions (a different count is refused by the
// library with "incorrect number of answers").
type KeyboardInteractive = func(name, instruction string, questions []string, echos []bool) ([]string, error)

// DialAuth configures SSH client authentication and host verification for a
// non-internal (remote) server.
type DialAuth struct {
	User              string
	Password          string
	PrivateKey        string
	KeyPassphrase     string
	TrustUnknownHost  bool
	KnownHostsContent string
	DialTimeout       time.Duration
	// KeyboardInteractive, when non-nil, offers keyboard-interactive to the
	// target. It is the only method that can answer a question the server asks
	// DURING the handshake — a one-time code (TOTP), a bastion's MFA prompt —
	// because such a question cannot be predicted from the profile the way a
	// password can. A host that offers ONLY this method is otherwise unreachable:
	// password and publickey are tried and refused, and the handshake fails with
	// "unable to authenticate", which reads exactly like a wrong password.
	//
	// The callback blocks inside the handshake, so it owns its own deadline and
	// cancellation (see session.AuthBridge). An error it returns ends the
	// handshake with that error, which is what keeps "nobody answered" and "wrong
	// password" distinguishable to the caller.
	KeyboardInteractive KeyboardInteractive
}

// BuildClientConfig builds an ssh.ClientConfig for dialing a user-supplied host.
// At least one of Password, PrivateKey or KeyboardInteractive must be non-empty.
// If TrustUnknownHost is true, host keys are not verified (insecure).
// If false, KnownHostsContent must contain OpenSSH known_hosts lines.
func BuildClientConfig(auth DialAuth) (*ssh.ClientConfig, error) {
	user := strings.TrimSpace(auth.User)
	if user == "" {
		return nil, fmt.Errorf("ssh_user is required for remote SSH")
	}
	pw := auth.Password
	keyPEM := strings.TrimSpace(auth.PrivateKey)
	// A callback IS a credential: it answers whatever the server asks, which is
	// exactly the configuration a keyboard-interactive-only host needs.
	if pw == "" && keyPEM == "" && auth.KeyboardInteractive == nil {
		return nil, fmt.Errorf("provide ssh_password, ssh_private_key or keyboard-interactive for remote SSH")
	}

	// THE KEY GOES FIRST, THE WAY ssh(1) DOES IT: publickey, then password. A host
	// that would take either is logged into without ever sending the secret, which
	// is the whole point of having a key.
	var methods []ssh.AuthMethod
	if keyPEM != "" {
		signer, err := parsePrivateKey([]byte(keyPEM), auth.KeyPassphrase)
		if err != nil {
			return nil, fmt.Errorf("ssh private key: %w", err)
		}
		methods = append(methods, ssh.PublicKeys(signer))
	}
	if pw != "" {
		methods = append(methods, ssh.Password(pw))
	}
	// KEYBOARD-INTERACTIVE GOES LAST. A host that offers both password and
	// keyboard-interactive keeps authenticating the way it always did — the
	// password is tried first, and the challenge is the fallback for the host that
	// asks a question the password cannot answer.
	if auth.KeyboardInteractive != nil {
		methods = append(methods, ssh.KeyboardInteractive(auth.KeyboardInteractive))
	}

	var hostKeyCallback ssh.HostKeyCallback
	if auth.TrustUnknownHost {
		hostKeyCallback = ssh.InsecureIgnoreHostKey()
	} else {
		kh := strings.TrimSpace(auth.KnownHostsContent)
		if kh == "" {
			return nil, fmt.Errorf("ssh_known_hosts is required when ssh_trust_unknown_host is false")
		}
		f, err := os.CreateTemp("", "termcp-known_hosts-*")
		if err != nil {
			return nil, err
		}
		path := f.Name()
		if _, err := f.WriteString(kh); err != nil {
			f.Close()
			_ = os.Remove(path)
			return nil, err
		}
		if err := f.Close(); err != nil {
			_ = os.Remove(path)
			return nil, err
		}
		cb, err := knownhosts.New(path)
		_ = os.Remove(path)
		if err != nil {
			return nil, fmt.Errorf("ssh_known_hosts: %w", err)
		}
		hostKeyCallback = cb
	}

	timeout := auth.DialTimeout
	if timeout <= 0 {
		timeout = defaultDialTimeout
	}

	return &ssh.ClientConfig{
		User:            user,
		Auth:            methods,
		HostKeyCallback: hostKeyCallback,
		Timeout:         timeout,
	}, nil
}

func parsePrivateKey(pemBytes []byte, passphrase string) (ssh.Signer, error) {
	if strings.TrimSpace(passphrase) != "" {
		signer, err := ssh.ParsePrivateKeyWithPassphrase(pemBytes, []byte(passphrase))
		if err != nil {
			return nil, err
		}
		return signer, nil
	}
	signer, err := ssh.ParsePrivateKey(pemBytes)
	if err != nil {
		return nil, err
	}
	return signer, nil
}
