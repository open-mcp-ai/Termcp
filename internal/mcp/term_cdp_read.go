package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/open-mcp-ai/termcp/internal/jrpc"
	"github.com/open-mcp-ai/termcp/term/directive"
	"github.com/open-mcp-ai/termcp/term/envelope"
)

// cdpUnknownWord names the words that do exist AND the line to copy: a refusal that
// only lists words leaves the caller to spell the address again, and the address is
// the half that is easy to get wrong.
func cdpUnknownWord(stmt directive.Statement, word string) envelope.Slot {
	target := stmt.Target
	if target == "" {
		target = "<session>"
	}
	return envelope.Slot{Code: 400, Headers: map[string]string{"Path": stmt.Path, "Error-Code": CodeInvalidArgument},
		Body: fmt.Sprintf("%q is not a CDP subcommand. An address is <session> cdp:<n> for protocol or <session> cdp:<n>@<targetId> for page reads. The words that may follow it are: %s.\n`get %s cdp:<n> protocol` lists the browser commands. `ls %s cdp:<n>` lists the targets.",
			word, strings.Join(peerSubcommands("cdp"), ", "), target, target)}
}

// Keep the session binding and deadline shared by all calls in one read.
type cdpReader struct {
	ctx  context.Context
	stmt directive.Statement
	h    *jrpcHandle
	sess *cdpSession
}

func (r cdpReader) call(method string, params map[string]any, result any) *envelope.Slot {
	reply, err := r.h.ch.Call(r.ctx, map[string]any{"method": method, "params": params, "sessionId": r.sess.ID})
	if err == nil {
		if slot, bad := peerError(r.stmt, r.h, reply); bad {
			return &slot
		}
		var doc struct{ Result json.RawMessage }
		if err = json.Unmarshal([]byte(reply), &doc); err == nil {
			err = json.Unmarshal(doc.Result, result)
		}
	}
	if err != nil {
		slot := cdpFailure(r.stmt, method, err)
		return &slot
	}
	return nil
}

func (r cdpReader) evaluate(expression string) (string, *envelope.Slot) {
	var out struct {
		Result           struct{ Value *string }
		ExceptionDetails *struct {
			Text      string
			Exception struct{ Description string }
		}
	}
	if bad := r.call("Runtime.evaluate", map[string]any{"expression": expression, "returnByValue": true}, &out); bad != nil {
		return "", bad
	}
	if ex := out.ExceptionDetails; ex != nil {
		slot := badRequest(r.stmt, "Runtime.evaluate failed: "+ex.Text+" "+ex.Exception.Description)
		return "", &slot
	}
	if out.Result.Value == nil {
		slot := cdpFailure(r.stmt, "Runtime.evaluate", fmt.Errorf("expected a string in result.result.value"))
		return "", &slot
	}
	return *out.Result.Value, nil
}

var cdpExpressions = map[string]string{
	"url":  `"URL: "+location.href+"\ntitle: "+document.title+"\nreadyState: "+document.readyState`,
	"text": `document.body?.innerText ?? ""`,
	"html": `document.documentElement.outerHTML`,
	"links": `Array.from(document.querySelectorAll("a"), a =>
 (a.innerText ?? a.textContent).replace(/\s+/g," ").trim()+" → "+(a.href || "")).join("\n")`,
	"table": `Array.from(document.querySelectorAll("table")).flatMap((t,i) =>
 Array.from(t.rows,row => "Table "+(i+1)+": "+Array.from(row.cells,c =>
 c.innerText.replace(/\s+/g," ").trim()).join(" | "))).join("\n")`,
	"health": `(() => {
 const n=performance.getEntriesByType("navigation")[0];
 const ms=v=>v ? v.toFixed(1)+" ms" : "pending or unavailable";
 return "URL: "+location.href+"\ndomContentLoaded: "+ms(n?.domContentLoadedEventEnd)+"\nload: "+ms(n?.loadEventEnd);
})()`,
}

func cdpRead(ctx context.Context, stmt directive.Statement, h *jrpcHandle, target, word string, rest []string) envelope.Slot {
	expr, known := cdpExpressions[word]
	if !known && word != "shot" {
		return cdpUnknownWord(stmt, word)
	}
	handle := peerAddress(h.sessionID, h.kind, h.index)
	if target == "" {
		return badRequest(stmt, "This read needs an attached tab. Use get "+handle+"@<targetId> "+word+" after open "+handle+" --target <targetId>.")
	}
	sess, problem := h.cdp.resolve(handle, target)
	if problem != "" {
		return notFoundSlot(stmt, CodeInvalidArgument, problem)
	}
	if len(rest) > 0 {
		return badRequest(stmt, "Expected one page read after the address. See help get.")
	}
	r := cdpReader{ctx, stmt, h, sess}
	slot := envelope.Slot{Code: 200, Headers: map[string]string{"Path": stmt.Path, "Session-Id": sess.ID}}
	limit := 200
	if stmt.FlagState("limit") != directive.FlagAbsent {
		n, _ := stmt.Flag("limit")
		v, err := strconv.Atoi(n)
		if err != nil || v < 1 || word == "url" || word == "health" || word == "shot" {
			return badRequest(stmt, "--limit takes a positive line or row count for text, html, links or table.")
		}
		limit = v
	}
	if word == "shot" {
		return r.shot(slot, boolFlag(stmt, "full"))
	}
	if stmt.FlagState("full") != directive.FlagAbsent || stmt.FlagState("format") != directive.FlagAbsent {
		return badRequest(stmt, "--full and --format apply to shot. See help get.")
	}
	body, bad := r.evaluate(expr)
	if bad != nil {
		return *bad
	}
	if word == "url" || word == "health" {
		body += r.events(word)
	} else {
		unit := "lines"
		if word == "table" {
			unit = "rows"
		}
		var remaining int
		body, remaining = cdpLimit(body, limit)
		if remaining > 0 {
			if remaining == 1 {
				unit = strings.TrimSuffix(unit, "s")
			}
			marker := fmt.Sprintf("%d %s remaining", remaining, unit)
			// A tighter transport window can cut off the last line.
			slot.Headers["Page-Truncated"] = marker
			body += "[truncated: " + marker + "]"
		}
	}
	slot.Body = body
	return slot
}

func cdpLimit(body string, limit int) (string, int) {
	lines := strings.Count(strings.TrimSuffix(body, "\n"), "\n") + 1
	if lines <= limit {
		return body, 0
	}
	end := 0
	for range limit {
		end += strings.IndexByte(body[end:], '\n') + 1
	}
	return body[:end], lines - limit
}

func (r cdpReader) shot(slot envelope.Slot, full bool) envelope.Slot {
	format := "png"
	if r.stmt.FlagState("format") != directive.FlagAbsent {
		format, _ = r.stmt.Flag("format")
		if format != "png" && format != "jpeg" && format != "webp" {
			return badRequest(r.stmt, "Choose --format png, jpeg or webp for shot.")
		}
	}
	params := map[string]any{"format": format}
	if full {
		var metrics struct {
			CSSContentSize struct{ Width, Height float64 }
		}
		if bad := r.call("Page.getLayoutMetrics", map[string]any{}, &metrics); bad != nil {
			return *bad
		}
		size := metrics.CSSContentSize
		if size.Width <= 0 || size.Height <= 0 {
			return cdpFailure(r.stmt, "Page.getLayoutMetrics", fmt.Errorf("missing CSS content dimensions"))
		}
		params["captureBeyondViewport"] = true
		params["clip"] = map[string]any{"x": 0, "y": 0, "width": size.Width, "height": size.Height, "scale": 1}
	}
	var out struct{ Data string }
	if bad := r.call("Page.captureScreenshot", params, &out); bad != nil {
		return *bad
	}
	if out.Data == "" {
		return cdpFailure(r.stmt, "Page.captureScreenshot", fmt.Errorf("missing image data"))
	}
	slot.Body = fmt.Sprintf("[image: image/%s, %d base64 chars — screenshot in the image block]", format, len(out.Data))
	slot.Media = []envelope.Media{{Type: "image", MIME: "image/" + format, Data: out.Data}}
	return slot
}

// History is bounded and shared by all tabs. Only events from this attachment
// count, and only main-frame navigation resets the load observation.
func (r cdpReader) events(word string) string {
	frames, stats := r.h.ch.History(0, func(f jrpc.Framed) bool {
		if !f.Event {
			return false
		}
		if word == "url" && !strings.Contains(f.Data, "Page.frameNavigated") && !strings.Contains(f.Data, "Page.loadEventFired") {
			return false
		}
		return frameBelongsTo(f.Data, r.sess.ID)
	}, 0)
	loaded := false
	urls := map[string]string{}
	var redirects, failures, errors []string
	for _, f := range frames {
		var e struct {
			Method string
			Params struct {
				Frame                      struct{ ParentID string }
				RequestID, ErrorText, Type string
				Request, RedirectResponse  struct{ URL string }
				Response                   struct {
					URL    string
					Status int
				}
				Args []struct {
					Value       any
					Description string
				}
				Entry            struct{ Level, Text string }
				ExceptionDetails struct {
					Text      string
					Exception struct{ Description string }
				}
			}
		}
		if json.Unmarshal([]byte(f.Data), &e) != nil {
			continue
		}
		p := e.Params
		switch e.Method {
		case "Page.frameNavigated":
			if p.Frame.ParentID == "" {
				loaded = false
			}
		case "Page.loadEventFired":
			loaded = true
		case "Network.requestWillBeSent":
			urls[p.RequestID] = p.Request.URL
			if from := p.RedirectResponse.URL; from != "" {
				redirects = append(redirects, from+" → "+p.Request.URL)
			}
		case "Network.loadingFailed":
			url := urls[p.RequestID]
			if url == "" {
				url = "request " + p.RequestID
			}
			failures = append(failures, url+" "+p.ErrorText)
		case "Network.responseReceived":
			if p.Response.Status >= 400 {
				failures = append(failures, fmt.Sprintf("%s HTTP %d", p.Response.URL, p.Response.Status))
			}
		case "Runtime.consoleAPICalled":
			if p.Type == "error" {
				var args []string
				for _, a := range p.Args {
					if a.Description != "" {
						args = append(args, a.Description)
					} else {
						args = append(args, fmt.Sprint(a.Value))
					}
				}
				errors = append(errors, strings.Join(args, " "))
			}
		case "Runtime.exceptionThrown":
			errors = append(errors, p.ExceptionDetails.Text+" "+p.ExceptionDetails.Exception.Description)
		case "Log.entryAdded":
			if p.Entry.Level == "error" {
				errors = append(errors, p.Entry.Text)
			}
		}
	}
	var b strings.Builder
	if stats.Dropped > 0 {
		b.WriteString("\nEarlier frames expired. Observations cover retained events only.")
	}
	if word == "url" {
		fmt.Fprintf(&b, "\nPage.loadEventFired seen since navigation: %t", loaded)
		if _, ok := r.sess.Domains.Load("Page"); !ok {
			b.WriteString(" (Page not enabled)")
		}
		return b.String()
	}
	for _, name := range []string{"Runtime", "Network"} {
		if _, ok := r.sess.Domains.Load(name); !ok {
			fmt.Fprintf(&b, "\n%s not enabled. Only previously recorded events are available.", name)
		}
	}
	for _, group := range []struct {
		name  string
		items []string
	}{{"Redirects", redirects}, {"Console errors", errors}, {"Failed requests", failures}} {
		fmt.Fprintf(&b, "\n%s:", group.name)
		if len(group.items) == 0 {
			b.WriteString(" none observed")
		} else {
			b.WriteString("\n  " + strings.Join(group.items, "\n  "))
		}
	}
	return b.String()
}
