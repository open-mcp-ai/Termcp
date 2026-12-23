package forward

import (
	"net"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

// A PORT ALREADY TAKEN BY A FORWARD OF THIS PROCESS NAMES THAT FORWARD (issue #408).
//
// `bind: address already in use` names the port and nobody else, so a caller whose own
// earlier tunnel is the holder goes looking at the OS — while the answer that helps is
// the forward id, which is also the thing to close. The holder is only named when it is
// one of ours: another process's listener is a fact about the machine.
func TestABindConflictOnOurOwnPortNamesTheHolder(t *testing.T) {
	fm := NewForwardManager()
	held, err := fm.CreateDynamic("holder-session", "internal", "", 0, nil, true)
	if err != nil {
		t.Fatalf("CreateDynamic: %v", err)
	}
	defer fm.Close(held.ForwardID)
	_, portStr, err := net.SplitHostPort(held.ListenAddr)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}

	// A nil-free client: the listen is what this asserts, and the tunnel only dials when
	// a connection is accepted, which never happens here.
	_, err = fm.CreateLocal("other-session", "x", "", "127.0.0.1", 22, port, &ssh.Client{})
	if err == nil {
		t.Fatal("two forwards bound the same port; the second should have been refused")
	}
	for _, want := range []string{held.ForwardID, "holder-session", "close holder-session --forward-id " + held.ForwardID} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q: %v", want, err)
		}
	}
}

// A port held by something this manager did not open keeps the bare error: naming a
// culprit that is not the holder would be worse than saying nothing.
func TestABindConflictOnAStrangerPortStaysBare(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, portStr, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}
	fm := NewForwardManager()
	_, err = fm.CreateLocal("s", "x", "", "127.0.0.1", 22, port, &ssh.Client{})
	if err == nil {
		t.Fatal("the listener above should have made this bind fail")
	}
	if strings.Contains(err.Error(), "is held by forward") {
		t.Errorf("a stranger's listener was attributed to a forward: %v", err)
	}
}
