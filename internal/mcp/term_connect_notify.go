package mcp

import (
	"context"
	"strings"

	"github.com/open-mcp-ai/termcp/term/directive"
	"github.com/open-mcp-ai/termcp/term/envelope"
	"github.com/open-mcp-ai/termcp/term/locator"
)

// connect | notify — starting a session and pulling the person to it, in one line.
//
// THE SUGAR IS THE POINT OF THE LINE, not a new capability: `connect prod; notify --on
// <id> "web is up"` is two calls because the second needs an id the first has not
// returned yet, and the caller in between is an agent that has to read a reply and
// build a command. Naming the pairing here is what lets the language say "start it and
// tell the human about THIS one" without a variable, which this language has no way to
// spell ($1 is a value the CALLER supplies; a slot carries text, never an id).
//
// IT IS A PAIRING IN THE TABLE, NOT A BRANCH IN THE PARSER. `connect` declares
// PipeEnd "source:notify" and `notify` declares "sink:connect", so the existing
// pipeline rules already accept it and refuse every other combination — including
// `connect … | write …`, which is a copy into a destination this line never named.
//
// THE LEFT HALF RUNS FIRST, AND ITS FAILURE ENDS IT. No session means nothing to
// announce, so a refused connect (bad host, needing review, a pending handshake) is
// answered as the copy path answers an unreachable left end: with the left half's own
// refusal and nothing sent to a person.
//
// parkedSessionID reads the id out of a 202 receipt. The body is the teaching text the
// caller reads (a sentence, not a document), and its first line is
// "202  session <id> awaiting_auth" — so the id is taken from the one place it is
// already printed rather than from a second shape authReply would have to grow.
func parkedSessionID(body string) string {
	const marker = "session "
	i := strings.Index(body, marker)
	if i < 0 {
		return ""
	}
	rest := body[i+len(marker):]
	if j := strings.IndexAny(rest, " \n"); j >= 0 {
		rest = rest[:j]
	}
	return strings.TrimSpace(rest)
}

// notifyOnBesidePipe is the `--on` refusal, written once so dry-run answers the same
// thing the call does: a line refused by the handler and blessed by the preview is the
// one pair a preview must not produce (dogfood round 9).
func notifyOnBesidePipe(stmt directive.Statement) (envelope.Slot, bool) {
	if stmt.Pipe == nil {
		return envelope.Slot{}, false
	}
	if _, named := stmt.Pipe.Flag("on"); !named {
		return envelope.Slot{}, false
	}
	return badRequest(stmt,
		"`--on` cannot be combined with a `|` that starts the session: the left half names the "+
			"session this notify is about. Drop `--on`, or write the two statements "+
			"(`connect <host>; notify --on <session> …`) and name the session yourself."), true
}

func (s *Server) connectNotify(ctx context.Context, stmt directive.Statement, win termArgs) []envelope.Slot {
	right := stmt.Pipe
	// --on WOULD HAVE TO WIN OR LOSE against the id this line is about, and it cannot
	// do either honestly: the session does not exist until the left half runs. A pairing
	// whose point is "point at the session I just made" has no room for "…but point
	// somewhere else", so the refusal asks for the two-statement spelling instead.
	if slot, bad := notifyOnBesidePipe(stmt); bad {
		return []envelope.Slot{slot}
	}

	left := s.directiveOpen(ctx, stmt, win, wantPTY(stmt))
	if len(left) != 1 {
		return left
	}
	// A PARKED HANDSHAKE STILL GETS ITS NOTIFY, and the reason is the opposite of the one
	// that used to skip it: this is the case where the person MUST be pulled to the
	// session, because the question is theirs to answer. What the left half cannot give
	// is a handle, so `--on` is filled from the id in the 202 instead — the session is
	// addressable the moment the question exists.
	//
	// SILENCE WAS THE BUG: `connect multiround | notify …` answered the bare 202 with no
	// toast and no error, so a caller believed the human had been told and waited for an
	// answer nobody knew was wanted.
	if left[0].Code == 202 {
		parked := parkedSessionID(left[0].Body)
		if parked == "" {
			return left
		}
		announce := withFlags(*right, map[string]string{"on": parked})
		note := s.directiveNotify(ctx, announce, win)
		// BOTH HALVES ARE IN THE REPLY, question first: the 202 is the news the caller
		// cannot lose (losing it leaves a parked session it cannot describe), and the
		// notify's own body is what says whether a person was actually reached.
		note.Body = left[0].Body + "\n" + note.Body
		note.Code = left[0].Code
		if note.Headers == nil {
			note.Headers = map[string]string{}
		}
		for k, v := range left[0].Headers {
			if _, exists := note.Headers[k]; !exists {
				note.Headers[k] = v
			}
		}
		note.Headers["Path"] = stmt.Path
		return []envelope.Slot{note}
	}
	handle := left[0].Headers["Handle"]
	if left[0].Code != 200 || handle == "" {
		// The left half refused (or answered with something this pairing cannot name), so
		// the person is not told about a session that does not exist.
		return left
	}

	// THE NOTIFY HALF READS `--on` FROM HERE, not from the caller. The statement is the
	// one the parser built, so the flag is added where every other flag is read from —
	// directiveNotify needs no second code path, and a flag the caller never wrote is
	// never invented for a statement the sugar is not running.
	//
	// THE HANDLE IS TWO ADDRESSES IN ONE WORD (createdBody says so to the caller), and
	// `--on` wants the first one: a session, not a channel. A locator with a channel
	// glued to it is one the notification's highlight would not match.
	announce := withFlags(*right, map[string]string{"on": locator.SplitHandle(handle).SessionID})
	slot := s.directiveNotify(ctx, announce, win)
	// THE HANDLE IS THE LEFT HALF'S NEWS AND IT SURVIVES THE RIGHT HALF. If the toast
	// could not be delivered the caller must still get the session it paid a handshake
	// for — losing it would make a failed notification look like a failed connect.
	if slot.Headers == nil {
		slot.Headers = map[string]string{}
	}
	slot.Headers["Path"] = stmt.Path
	if _, exists := slot.Headers["Handle"]; !exists {
		slot.Headers["Handle"] = handle
	}
	return []envelope.Slot{slot}
}
