package sshclient

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/open-mcp-ai/termcp/pkg/api"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// defaultDialTimeout is the fallback TCP dial timeout when none is configured.
// Shared by BuildClientConfig and DialConn so the default stays consistent.
const defaultDialTimeout = 30 * time.Second

var (
	ErrInteractiveCallback = errors.New("ssh keyboard-interactive callback failed")
	ErrAnswerCount         = errors.New("ssh keyboard-interactive requires one answer per question")
)

// DialAuth configures SSH client authentication and host verification for a
// non-internal (remote) server.
type DialAuth struct {
	Context             context.Context
	Hop                 string
	KeyboardInteractive api.KeyboardInteractiveFunc
	User                string
	Password            string
	PrivateKey          string
	KeyPassphrase       string
	TrustUnknownHost    bool
	KnownHostsContent   string
	DialTimeout         time.Duration
}

// BuildClientConfig builds an ssh.ClientConfig for dialing a user-supplied host.
// Supply at least one of Password, PrivateKey or KeyboardInteractive.
// If TrustUnknownHost is true, host keys are not verified (insecure).
// If false, KnownHostsContent must contain OpenSSH known_hosts lines.
func BuildClientConfig(auth DialAuth) (*ssh.ClientConfig, error) {
	user := strings.TrimSpace(auth.User)
	if user == "" {
		return nil, fmt.Errorf("ssh_user is required for remote SSH")
	}
	pw := auth.Password
	keyPEM := strings.TrimSpace(auth.PrivateKey)
	if pw == "" && keyPEM == "" && auth.KeyboardInteractive == nil {
		return nil, fmt.Errorf("provide ssh_password, ssh_private_key or a keyboard-interactive callback for remote SSH")
	}

	var methods []ssh.AuthMethod
	if pw != "" {
		methods = append(methods, ssh.Password(pw))
	}
	if keyPEM != "" {
		signer, err := parsePrivateKey([]byte(keyPEM), auth.KeyPassphrase)
		if err != nil {
			return nil, fmt.Errorf("ssh private key: %w", err)
		}
		methods = append(methods, ssh.PublicKeys(signer))
	}

	if callback := auth.KeyboardInteractive; callback != nil {
		hop := auth.Hop
		ctx := auth.Context
		if ctx == nil {
			ctx = context.Background()
		}
		methods = append(methods, ssh.KeyboardInteractive(func(name, instruction string, questions []string, echos []bool) ([]string, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			answers, err := callback(ctx, hop, name, instruction, questions, echos)
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			if err != nil {
				// Callback errors may contain prompts or answers.
				return nil, ErrInteractiveCallback
			}
			if len(answers) != len(questions) {
				return nil, ErrAnswerCount
			}
			return answers, nil
		}))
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
