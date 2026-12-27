package mcp

import (
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"
)

// fakeEgressSSH is a TCP sshd that stands in for the far host: it authenticates with
// a password and answers every direct-tcpip request by dialling one fixed address,
// recording what it was asked for.
//
// IT ANSWERS FOR ANY NAME, which is the whole point: the URL an extension carries
// names a host only the far machine can resolve (see the test), so a dial that left
// from this process would fail at DNS and only a dial that travelled through this
// connection can reach the endpoint.
type fakeEgressSSH struct {
	mu    sync.Mutex
	asked []string
	port  int
}

func (f *fakeEgressSSH) askedFor() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.asked...)
}

func startFakeEgressSSH(t *testing.T, forwardTo string) *fakeEgressSSH {
	t.Helper()
	f := &fakeEgressSSH{}
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) { return nil, nil },
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f.port = ln.Addr().(*net.TCPAddr).Port
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(c, cfg, forwardTo)
		}
	}()
	return f
}

func (f *fakeEgressSSH) serve(c net.Conn, cfg *ssh.ServerConfig, forwardTo string) {
	defer c.Close()
	conn, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		return
	}
	defer conn.Close()
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		if nc.ChannelType() != "direct-tcpip" {
			_ = nc.Reject(ssh.UnknownChannelType, "direct-tcpip only")
			continue
		}
		var req struct {
			Host       string
			Port       uint32
			OriginHost string
			OriginPort uint32
		}
		if err := ssh.Unmarshal(nc.ExtraData(), &req); err != nil {
			_ = nc.Reject(ssh.ConnectionFailed, "unreadable direct-tcpip payload")
			continue
		}
		f.mu.Lock()
		f.asked = append(f.asked, fmt.Sprintf("%s:%d", req.Host, req.Port))
		f.mu.Unlock()
		up, derr := net.Dial("tcp", forwardTo)
		if derr != nil {
			_ = nc.Reject(ssh.ConnectionFailed, derr.Error())
			continue
		}
		ch, chReqs, aerr := nc.Accept()
		if aerr != nil {
			up.Close()
			continue
		}
		go ssh.DiscardRequests(chReqs)
		go func() { _, _ = io.Copy(ch, up); _ = ch.Close() }()
		go func() { _, _ = io.Copy(up, ch); _ = up.Close() }()
	}
}

// TestAnEndpointWithARemoteTargetDialsFromThatHost is bug 1 of the rc.1 report, pinned.
//
// THE TARGET OF A url TEMPLATE IS THE EGRESS MACHINE (#233): `target = "far"` means
// `http://<name>:<port>/mcp` is resolved and dialled from far's own network, and no
// tunnel, no forward entry and no local port is involved. The peer mount used the
// extension's session dialer instead, and that session is the LOOPBACK one (what runs
// on it is termcp's own relay), so the request left from THIS machine: a private name
// answered `no such host`, and the loopback port of the far host answered
// `connection refused` for an endpoint that was up all along.
//
// THE URL NAMES A HOST NOTHING HERE CAN RESOLVE, which is what makes the assertion
// discriminating: the fake sshd answers for any name and forwards to the real mock
// server, so the call succeeds only if the dial left through far's connection.
func TestAnEndpointWithARemoteTargetDialsFromThatHost(t *testing.T) {
	srv := mockToolServer(t)
	far := startFakeEgressSSH(t, strings.TrimPrefix(srv.URL, "http://"))

	s := newExtensionTestServer(t)
	entry := fmt.Sprintf("kind = \"remote\"\nhost = \"127.0.0.1\"\nport = %d\nuser = \"faruser\"\npassword = \"not-a-real-password\"\n", far.port)
	if err := s.sshConfigs.Save("far", []byte(entry)); err != nil {
		t.Fatalf("save the far profile: %v", err)
	}
	createExtFromDoc(t, s, "farapi", `target = "far"`, `url = "http://mcp.only-far-resolves.test:8080/mcp"`)

	got := termText(t, s, map[string]any{"cmd": "call ext:farapi ping", "timeout": 40})
	if strings.Contains(got, "no such host") || strings.Contains(got, "connection refused") {
		t.Fatalf("the endpoint was dialled from this machine instead of from the target:\n%s", got)
	}
	if !strings.Contains(got, "pong-from-channel") {
		t.Fatalf("the call did not reach the endpoint through the target's connection:\n%s", got)
	}
	asked := far.askedFor()
	if len(asked) == 0 {
		t.Fatal("the far host was never asked for a channel, so the dial did not go through it")
	}
	if asked[0] != "mcp.only-far-resolves.test:8080" {
		t.Errorf("the far host was asked for %q, want the URL's own host and port", asked[0])
	}
}
