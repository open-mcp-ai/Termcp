package mcp

import (
	"strings"
	"testing"
)

// TestConnectPipesIntoNotify pins `connect … | notify …`: one statement that starts the
// session and brings the person to THAT one.
//
// THE PAIRING EXISTS BECAUSE OF AN ADDRESS THE CALLER CANNOT WRITE. `connect prod; notify
// --on <id> "up"` is two calls, and the second needs an id the first has not returned
// yet — the caller in between is an agent reading a reply. So the left half supplies the
// session and the right half is an ordinary notify, which is why everything asserted here
// is the notify half's own behaviour plus one fact: WHICH session it named.
func TestConnectPipesIntoNotify(t *testing.T) {
	s := newTestServer(t)
	rec := &notifyCapture{}
	s.SetUINotifier(rec.notifier())

	out := termText(t, s, map[string]any{
		"cmd": `connect internal --name web | notify --level warn --title CI the box is up`,
	})
	handle, ok := headerValue(t, out, "Handle")
	if !ok {
		t.Fatalf("the reply does not carry the session's handle:\n%s", out)
	}
	if !strings.Contains(out, "delivered") {
		t.Fatalf("the reply does not report the notification:\n%s", out)
	}
	calls := rec.recorded()
	if len(calls) != 1 {
		t.Fatalf("notify was called %d times, want 1", len(calls))
	}
	// --on IS THE LEFT HALF'S SESSION, and it is a SESSION (not the `<session>:<index>`
	// handle) because that is what the Web UI matches when it highlights the card.
	wantSession := handle
	if i := strings.IndexByte(handle, ':'); i > 0 {
		wantSession = handle[:i]
	}
	if got := calls[0].SessionID; got != wantSession {
		t.Errorf("notify named session %q, want the one just started (%q)", got, wantSession)
	}
	if calls[0].Level != "warn" || calls[0].Title != "CI" || calls[0].Message != "the box is up" {
		t.Errorf("the right half's own flags were not honoured: %+v", calls[0])
	}

	// The reply echoes the WHOLE line: a receipt for `connect …` alone reads like the
	// notification was never asked for.
	if path, _ := headerValue(t, out, "Path"); !strings.Contains(path, "|") {
		t.Errorf("Path = %q, want the line the caller wrote", path)
	}

	// AND THE SESSION IS REAL: the handle the reply carried is addressable.
	if got := termText(t, s, map[string]any{"cmd": "ls " + wantSession}); !strings.Contains(got, "web") {
		t.Errorf("the session named by the notification is not the one that came up:\n%s", got)
	}
}

// TestTheSugarDoesNotLetTheRightHalfPickTheSession: `--on` beside the `|` is refused
// BEFORE anything runs. Two names for one address cannot both be honoured, and the one
// the caller wrote is the one that cannot win — the session does not exist yet.
func TestTheSugarDoesNotLetTheRightHalfPickTheSession(t *testing.T) {
	s := newTestServer(t)
	rec := &notifyCapture{}
	s.SetUINotifier(rec.notifier())

	out := termText(t, s, map[string]any{"cmd": `connect internal --name web | notify --on other "up"`})
	if code := statusCode(t, out); code != 400 {
		t.Errorf("status = %d, want 400:\n%s", code, out)
	}
	if !strings.Contains(out, "--on") {
		t.Errorf("the refusal does not name the flag it is about:\n%s", out)
	}
	if len(rec.recorded()) != 0 {
		t.Error("a toast went out for a refused statement")
	}
	// NOTHING WAS STARTED EITHER: a refusal that left a session behind would be the
	// expensive kind of half-done.
	if got := termText(t, s, map[string]any{"cmd": "ls"}); strings.Contains(got, "web") {
		t.Errorf("the refused statement still started the session:\n%s", got)
	}
}
