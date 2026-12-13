package sshclient

import (
	"context"
	"crypto/ed25519"
	"errors"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

type interactiveRound struct {
	questions []string
	echos     []bool
	answers   []string
}

// Run one real SSH handshake with a fresh host key pinned by the client.
func interactiveHandshake(t *testing.T, auth DialAuth, rounds []interactiveRound) error {
	t.Helper()
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	challenge := func(_ ssh.ConnMetadata, ask ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
		for _, round := range rounds {
			answers, err := ask("login", "verify", round.questions, round.echos)
			if err != nil {
				return nil, err
			}
			if !slices.Equal(answers, round.answers) {
				return nil, errors.New("incorrect response")
			}
		}
		return nil, nil
	}
	server := &ssh.ServerConfig{KeyboardInteractiveCallback: challenge}
	if auth.Password != "" {
		server.KeyboardInteractiveCallback = nil
		server.PasswordCallback = func(_ ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			if string(password) != auth.Password {
				return nil, errors.New("incorrect password")
			}
			return nil, &ssh.PartialSuccessError{Next: ssh.ServerAuthCallbacks{KeyboardInteractiveCallback: challenge}}
		}
	}
	server.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	addr := listener.Addr().String()
	auth.User = "test"
	auth.KnownHostsContent = knownhosts.Line([]string{addr}, signer.PublicKey())
	cfg, err := BuildClientConfig(auth)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	conn, err := DialConn(ctx, addr, nil, cfg.Timeout)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	peer, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer peer.Close()
		if c, _, _, err := ssh.NewServerConn(peer, server); err == nil {
			defer c.Close()
			c.Wait()
		}
	}()
	defer func() { peer.Close(); <-done }()
	client, err := Handshake(ctx, conn, addr, cfg)
	if err == nil {
		client.Close()
	}
	return err
}

func TestKeyboardInteractiveHop(t *testing.T) {
	for _, hops := range [][]string{{"target.example:22"}, {"jump.example:22", "target.example:2222"}} {
		var got []string
		round := interactiveRound{[]string{"Code?"}, []bool{false}, []string{"sample"}}
		auth := DialAuth{}
		auth.KeyboardInteractive = func(_ context.Context, hop, _, _ string, _ []string, _ []bool) ([]string, error) {
			got = append(got, hop)
			return round.answers, nil
		}
		for _, hop := range hops {
			auth.Hop = hop
			if err := interactiveHandshake(t, auth, []interactiveRound{round}); err != nil {
				t.Fatal(err)
			}
		}
		if !slices.Equal(got, hops) {
			t.Fatalf("got hops %v, want %v", got, hops)
		}
	}
}

func TestKeyboardInteractive(t *testing.T) {
	code := interactiveRound{[]string{"Verification code:"}, []bool{false}, []string{"123456"}}
	password := interactiveRound{[]string{"Password:"}, []bool{false}, []string{"sample"}}
	for _, tc := range []struct {
		name, password string
		rounds         []interactiveRound
	}{
		{"single", "", []interactiveRound{code}},
		{"multi", "", []interactiveRound{password, code}},
		{"after-password", "sample", []interactiveRound{code}},
		{"multiple-questions", "", []interactiveRound{{[]string{"Account:", "Code:"}, []bool{true, false}, []string{"test", "123456"}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			auth := DialAuth{Password: tc.password}
			auth.KeyboardInteractive = func(ctx context.Context, _, name, instruction string, questions []string, echos []bool) ([]string, error) {
				if ctx == nil || name != "login" || instruction != "verify" || calls >= len(tc.rounds) {
					t.Fatal("unexpected challenge")
				}
				round := tc.rounds[calls]
				calls++
				if !slices.Equal(questions, round.questions) || !slices.Equal(echos, round.echos) {
					t.Fatalf("unexpected challenge in round %d", calls)
				}
				return round.answers, nil
			}
			if err := interactiveHandshake(t, auth, tc.rounds); err != nil {
				t.Fatal(err)
			}
			if calls != len(tc.rounds) {
				t.Fatalf("got %d rounds", calls)
			}
		})
	}
}

func TestKeyboardInteractiveErrors(t *testing.T) {
	const prompt, answer = "Verification code:", "test-answer"
	rounds := []interactiveRound{{[]string{prompt}, []bool{false}, []string{answer}}}
	for _, tc := range []struct {
		name string
		want error
	}{
		{"count", ErrAnswerCount}, {"callback", ErrInteractiveCallback},
		{"cancel-before", context.Canceled}, {"cancel-during", context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.name == "cancel-before" {
				cancel()
			}
			auth := DialAuth{Context: ctx}
			auth.KeyboardInteractive = func(got context.Context, _, _, _ string, _ []string, _ []bool) ([]string, error) {
				if got != ctx || got.Err() != nil {
					t.Fatal("unexpected callback context")
				}
				if tc.name == "count" {
					return nil, nil
				}
				if tc.name == "cancel-during" {
					cancel()
				}
				return nil, errors.New(prompt + answer)
			}
			err := interactiveHandshake(t, auth, rounds)
			if !errors.Is(err, tc.want) {
				t.Fatalf("expected %v, got %T", tc.want, err)
			}
			if strings.Contains(err.Error(), prompt) || strings.Contains(err.Error(), answer) {
				t.Fatal("sensitive callback data in error")
			}
		})
	}
}

func TestBuildClientConfig_MissingUser(t *testing.T) {
	_, err := BuildClientConfig(DialAuth{
		User:             "",
		Password:         "x",
		TrustUnknownHost: true,
		DialTimeout:      time.Second,
	})
	if err == nil || !strings.Contains(err.Error(), "ssh_user") {
		t.Fatalf("expected ssh_user error, got %v", err)
	}
}

func TestBuildClientConfig_NoAuth(t *testing.T) {
	_, err := BuildClientConfig(DialAuth{
		User:             "u",
		TrustUnknownHost: true,
	})
	if err == nil || !strings.Contains(err.Error(), "ssh_password") || !strings.Contains(err.Error(), "keyboard-interactive") {
		t.Fatalf("expected auth error, got %v", err)
	}
}

func TestBuildClientConfig_StrictHostWithoutKnownHosts(t *testing.T) {
	_, err := BuildClientConfig(DialAuth{
		User:              "u",
		Password:          "p",
		TrustUnknownHost:  false,
		KnownHostsContent: "",
	})
	if err == nil || !strings.Contains(err.Error(), "ssh_known_hosts") {
		t.Fatalf("expected known_hosts error, got %v", err)
	}
}
