package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/open-mcp-ai/termcp/mcp"

	"github.com/open-mcp-ai/termcp/internal/extensions"
)

// extensionActions is the action enum the extension tool dispatches on. It is
// restated here rather than derived from the reconciler because the tool's
// surface is a decision about what an agent may do, not about what the
// reconciler can do.
//
// restart is NOT retry, and the difference is the channel (issue #406). A retry probes
// and reuses a channel that still answers (#322), which is right for "is it up" and
// useless for "it answers, and what it answers is wrong". restart takes the channel
// away first and builds the process again from the document.
var extensionActions = []string{"list", "get", "use", "release", "create", "update", "set", "delete", "retry", "restart", "apply"}

// handleExtensionOps is the whole extension surface in one tool, after the
// ssh_config pattern: an agent lists, reads one template's detail (including
// the notes that are its operating instructions), authors and edits templates,
// and nudges a stuck one back onto its feet. The sessions themselves are
// ordinary sessions — this tool never opens one, it only hands out the
// reconciler's handles.
func (s *Server) handleExtensionOps(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	if s.extensions == nil {
		return toolError(CodeNotConfigured, "%s", "extensions are not configured on this termcp"), nil
	}
	args := request.GetArguments()
	switch getString(args, "action", "") {
	case "list":
		return s.handleExtensionList(ctx, request)
	case "get":
		return s.handleExtensionGet(ctx, request)
	case "use":
		return s.handleExtensionUse(ctx, request)
	case "release":
		return s.handleExtensionRelease(ctx, request)
	case "create":
		return s.handleExtensionCreate(ctx, request)
	case "update":
		return s.handleExtensionUpdate(ctx, request)
	case "set":
		return s.handleExtensionSet(ctx, request)
	case "delete":
		return s.handleExtensionDelete(ctx, request)
	case "retry":
		return s.handleExtensionRetry(ctx, request)
	case "restart":
		return s.handleExtensionRestart(ctx, request)
	case "apply":
		return s.handleExtensionApply(ctx, request)
	default:
		return toolError(CodeInvalidArgument, "action must be one of %s", strings.Join(extensionActions, ", ")), nil
	}
}

// handleExtensionList is the discovery call: every extension, its status, and
// the handles an available one is driven through. Notes are deliberately absent
// — they can be long, and an agent that wants them reads them with get.
func (s *Server) handleExtensionList(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	names, err := s.extensions.Store().List()
	if err != nil {
		return toolError(CodeOperationFailed, "listing extensions: %s", err), nil
	}
	out := make([]map[string]any, 0, len(names))
	for _, name := range names {
		ext, err := s.extensions.Store().Load(name)
		st, _ := s.extensions.Status(name)
		entry := map[string]any{"name": name}
		if err == nil {
			entry["name"] = ext.Name
			entry["target"] = ext.Target
			if targets := ext.Targets; len(targets) > 0 {
				entry["targets"] = targets
			}
			entry["description"] = ext.Description
			entry["enabled"] = ext.IsEnabled()
		} else if missing, mErr := s.extensions.Store().Missing(name); mErr == nil && len(missing) > 0 {
			// AN INSTALLED TEMPLATE WITH UNFILLED HOLES IS NOT A BROKEN ONE. It is
			// waiting for this installation's values, which a caller can act on — and the
			// difference between "needs targets" and "cannot parse" is the difference
			// between filling something in and repairing a file.
			entry["needs"] = missing
		}
		// A file that no longer parses is still listed, with the failure the
		// reconciler recorded on it: the status explains the rest.
		s.extensionRuntimeFields(entry, st, false)
		out = append(out, entry)
	}
	b, err := json.Marshal(map[string]any{"extensions": out})
	if err != nil {
		return toolError(CodeInternalError, "encoding extension list: %s", err), nil
	}
	return mcp.NewToolResultText(string(b)), nil
}

// handleExtensionGet returns one template in full: the session shape, the
// capability whitelist, the declared forwards, the failure history, and the
// notes an available extension is meant to be driven by.
func (s *Server) handleExtensionGet(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := request.GetArguments()
	name := strings.TrimSpace(getString(args, "name", ""))
	if name == "" {
		return toolError(CodeInvalidArgument, "%s", "name is required"), nil
	}
	// GET SERVES THE HOLES TOO, not only the rendered extension: an agent that has to
	// fill in a value needs to see what is being asked for, and a template whose holes
	// are unfilled has nothing to render yet.
	ext, err := s.extensions.Store().Load(name)
	if err != nil {
		if missing, mErr := s.extensions.Store().Missing(name); mErr == nil && len(missing) > 0 {
			holes, _ := s.extensions.Store().Holes(name)
			b, _ := json.Marshal(map[string]any{"name": name, "needs": missing, "holes": holes})
			return mcp.NewToolResultText(string(b)), nil
		}
		// A TEMPLATE THAT EXISTS BUT DOES NOT LOAD IS NOT A MISSING ONE. Both used to
		// answer `rule_not_found` ("extension %q not found"), so a file that was listed
		// by `ls ext` — with a status like "disabled" — answered "not found" from `get`,
		// and the reason (a template that does not parse, or one that declares nothing)
		// lived only in the reconciler's log. A caller can act on a reason; it cannot act
		// on "not found" about a name its own listing printed.
		if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, extensions.ErrNotFound) {
			return toolError(CodeInvalidArgument, "extension %q exists but does not load: %s", name, err), nil
		}
		return toolError(CodeExtensionNotFound, "extension %q not found", name), nil
	}
	// THE DOCUMENT ITSELF, WHEN ASKED FOR. config.toml is not a dump of the struct: it
	// carries comments and keys this build does not model, and an author who keeps
	// either has no way to edit the file through a reply that only lists what termcp
	// recognises — they would rewrite the document from memory and delete what they
	// could not see. `--template` returns the bytes on disk, so read-modify-write is
	// possible at all; the parsing question ("what did you recognise?") is answered
	// beside it by `unrecognised` below.
	if getBool(args, "template", false) {
		doc, tErr := s.extensions.Store().Template(name)
		if tErr != nil {
			return toolError(CodeInvalidArgument, "reading the template of %q: %s", name, tErr), nil
		}
		// THE DOCUMENT IS THE WHOLE ANSWER, not a field of a JSON envelope. This reply
		// exists so its bytes can be edited and sent back, and wrapping them means every
		// caller strips a wrapper before it can paste — with the wrapper's indentation
		// and quoting rules to get right first. What comes back is what `--template`
		// accepts.
		return mcp.NewToolResultText(string(doc)), nil
	}
	entry := extensionConfigMap(ext)
	if holes, hErr := s.extensions.Store().Holes(name); hErr == nil && len(holes) > 0 {
		entry["holes"] = holes
	}
	// WHAT THIS BUILD DID NOT RECOGNISE, named rather than dropped. A template may
	// carry a table for another consumer; the file keeps it (SaveUpdate writes only
	// what changed), but until now nothing said so, and an author could not tell a
	// field that works from one that is merely stored.
	if un := s.extensions.Store().Unrecognised(name); len(un) > 0 {
		entry["unrecognised"] = un
	}
	st, _ := s.extensions.Status(name)
	s.extensionRuntimeFields(entry, st, true)
	b, err := json.Marshal(entry)
	if err != nil {
		return toolError(CodeInternalError, "encoding extension: %s", err), nil
	}
	return mcp.NewToolResultText(string(b)), nil
}

// handleExtensionCreate stores a template document or authors one from its fields.
// A template's declared shape is its behavior; an unfilled package can be installed
// first and completed later with action=set.
func (s *Server) handleExtensionCreate(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := request.GetArguments()
	name := strings.TrimSpace(getString(args, "name", ""))
	if name == "" {
		return toolError(CodeInvalidArgument, "%s", "name is required"), nil
	}
	// A name whose template still loads is a conflict. One whose template no longer
	// loads is not: create overwrites it, which is the documented way out of a
	// broken file (see Store.NameState), and a name that cannot be stored at all
	// falls through to the save's own validation.
	if taken, loadable := s.extensions.Store().NameState(name); taken && loadable {
		return toolError(CodeConflict, "extension %q already exists; use action=update to change it", name), nil
	}
	// A DOCUMENT PLUS VALUES, or the field arguments — one create covers both. A
	// package is installed as `template` (the TOML a repository ships, holes and all)
	// plus the `values` this installation fills in; a one-off is created by naming
	// fields. Neither is a special case of the other, so both are accepted and the
	// document wins when it is present.
	if doc, ok, err := templateArgErr(args); err != nil {
		return toolError(CodeInvalidArgument, "%s", err.Error()), nil
	} else if ok {
		return s.createExtensionFromTemplate(name, doc, valuesArg(args))
	}
	ext := extensions.Extension{}
	ext.Name = name
	if err := extensions.ApplyArgs(&ext, args, false); err != nil {
		return extensionSaveError(err), nil
	}
	if err := extensions.SaveStruct(s.extensions.Store(), &ext); err != nil {
		return extensionSaveError(err), nil
	}
	return extensionSaved(s, &ext)
}

// handleExtensionUpdate patches a stored template. An omitted field keeps its
// stored value; a field that is present but empty clears it. That distinction
// is what makes "trim the path list" and "leave the path list alone" both
// expressible in one call.
func (s *Server) handleExtensionUpdate(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := request.GetArguments()
	name := strings.TrimSpace(getString(args, "name", ""))
	if name == "" {
		return toolError(CodeInvalidArgument, "%s", "name is required"), nil
	}
	if doc, ok, err := templateArgErr(args); err != nil {
		return toolError(CodeInvalidArgument, "%s", err.Error()), nil
	} else if ok {
		if err := s.extensions.Store().SaveTemplate(name, []byte(doc)); err != nil {
			return extensionSaveError(err), nil
		}
		if set := valuesArg(args); len(set) > 0 {
			if err := s.extensions.Store().SetValues(name, set); err != nil {
				return extensionSaveError(err), nil
			}
		}
		return s.extensionAfterWrite(name)
	}
	ext, err := s.extensions.Store().Load(name)
	if err != nil {
		if missing, mErr := s.extensions.Store().Missing(name); mErr == nil && len(missing) > 0 {
			return toolError(CodeConflict,
				"extension %q is installed but still needs %s: send action=set with values, or action=update with a template",
				name, strings.Join(missing, ", ")), nil
		}
		return toolError(CodeExtensionNotFound, "extension %q not found", name), nil
	}
	before := extensions.DocMap(ext)
	if err := extensions.ApplyArgs(ext, args, true); err != nil {
		return extensionSaveError(err), nil
	}
	// A DIFFERENCE, NOT THE WHOLE STRUCT: a template may carry keys this build does not
	// model (extensions.SaveUpdate).
	if err := extensions.SaveUpdate(s.extensions.Store(), ext, before); err != nil {
		return extensionSaveError(err), nil
	}
	return extensionSaved(s, ext)
}

// handleExtensionSet fills the holes a template asks for.
//
// THIS IS THE INSTALLATION STEP. A package arrives with a recipe and no values; this
// call is what turns it into an extension on this machine. The values are keyed by
// hole name, so a caller never has to know where or how they are stored — and a value
// for a hole the template does not have is refused rather than filed away where
// nothing will read it.
func (s *Server) handleExtensionSet(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := request.GetArguments()
	name := strings.TrimSpace(getString(args, "name", ""))
	if name == "" {
		return toolError(CodeInvalidArgument, "%s", "name is required"), nil
	}
	set := valuesArg(args)
	if len(set) == 0 {
		return toolError(CodeInvalidArgument,
			"set needs values: send a `values` object keyed by hole name (action=get reports what this extension asks for)"), nil
	}
	if err := s.extensions.Store().SetValues(name, set); err != nil {
		var notApplied *extensions.NotApplied
		if !errors.As(err, &notApplied) {
			return extensionSaveError(err), nil
		}
	}
	return s.extensionAfterWrite(name)
}

// createExtensionFromTemplate installs a document: the template first, then the
// values. It does NOT fail when the values do not cover every hole — that is the
// installed-but-unset state a caller is expected to finish, and the answer says which
// holes remain.
func (s *Server) createExtensionFromTemplate(name, doc string, values map[string]any) (*mcp.CallToolResult, error) {
	if err := s.extensions.Store().SaveTemplate(name, []byte(doc)); err != nil {
		return extensionSaveError(err), nil
	}
	if len(values) > 0 {
		if err := s.extensions.Store().SetValues(name, values); err != nil {
			return extensionSaveError(err), nil
		}
	}
	return s.extensionAfterWrite(name)
}

// extensionAfterWrite answers with the extension as it now stands, or with what it
// still needs. A write that leaves holes unfilled has SUCCEEDED — the recipe is
// stored — so reporting a failure would be wrong, and reporting plain success would
// leave the caller thinking it can be used.
func (s *Server) extensionAfterWrite(name string) (*mcp.CallToolResult, error) {
	holes, _ := s.extensions.Store().Holes(name)
	missing, _ := s.extensions.Store().Missing(name)
	ext, err := s.extensions.Store().Load(name)
	if err != nil {
		entry := map[string]any{"name": name, "stored": true, "holes": holes}
		if len(missing) > 0 {
			entry["needs"] = missing
			entry["next"] = "fill them with action=set values={...}"
		} else {
			entry["error"] = err.Error()
		}
		b, _ := json.Marshal(entry)
		return mcp.NewToolResultText(string(b)), nil
	}
	entry := extensionConfigMap(ext)
	entry["holes"] = holes
	st, _ := s.extensions.Status(name)
	s.extensionRuntimeFields(entry, st, false)
	b, err := json.Marshal(entry)
	if err != nil {
		return toolError(CodeInternalError, "encoding extension: %s", err), nil
	}
	return mcp.NewToolResultText(string(b)), nil
}

// templateArg reads a TOML template document from the arguments.
// templateArg reads the template document a caller sent: either the TOML itself or
// `@<path>`, which is the spelling the help text has always shown.
//
// THE `@` FORM WAS DOCUMENTED AND NOT IMPLEMENTED. `ext create k8s --template
// @config.toml` reached the TOML parser with the literal "@config.toml" and came back
// as a syntax error at line 1 — a documented spelling that cannot work is worse than
// an undocumented one, because the reader trusts it. The path is read on the machine
// running termcp, which is where the document is being shipped to.
func templateArg(args map[string]any) (string, bool) {
	doc, ok, _ := templateArgErr(args)
	return doc, ok
}

// templateArgErr is templateArg for the callers that must report why a document could
// not be read, rather than silently falling back to "author it from fields".
func templateArgErr(args map[string]any) (doc string, ok bool, err error) {
	v, present := args["template"]
	if !present {
		return "", false, nil
	}
	s, isString := v.(string)
	if !isString {
		return "", false, nil
	}
	// THE TRIMMED COPY DECIDES; THE ORIGINAL IS WHAT GETS STORED.
	//
	// Trimming the value itself looked harmless and was not: `get ext x --template` returns
	// the file byte for byte, so a caller that pastes that document into `edit ext x
	// --template` expects the same file back — and every pass silently ate the trailing
	// newline, which is a one-byte edit to a document the caller did not ask to change.
	// A reply that cannot be sent back unchanged is not the other half of a door.
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return "", false, nil
	}
	if !strings.HasPrefix(trimmed, "@") {
		return s, true, nil
	}
	path := strings.TrimSpace(strings.TrimPrefix(trimmed, "@"))
	if path == "" {
		return "", false, fmt.Errorf("template starts with @ but names no file: write --template @config.toml, or pass the TOML itself")
	}
	b, rerr := os.ReadFile(path)
	if rerr != nil {
		return "", false, fmt.Errorf("cannot read the template file %q: %w", path, rerr)
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return "", false, fmt.Errorf("the template file %q is empty, so there is nothing to install", path)
	}
	return string(b), true, nil
}

// valuesArg reads the hole values a caller is setting.
func valuesArg(args map[string]any) map[string]any {
	v, ok := args["values"]
	if !ok {
		return nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	return m
}

// handleExtensionDelete removes a template and, with it, the session the
// reconciler kept warm for it.
func (s *Server) handleExtensionDelete(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := request.GetArguments()
	name := strings.TrimSpace(getString(args, "name", ""))
	if name == "" {
		return toolError(CodeInvalidArgument, "%s", "name is required"), nil
	}
	if _, err := s.extensions.Store().Load(name); err != nil {
		return toolError(CodeExtensionNotFound, "extension %q not found", name), nil
	}
	if err := s.extensions.Store().Delete(name); err != nil {
		return toolError(CodeOperationFailed, "deleting extension %q: %s", name, err), nil
	}
	return successResult(), nil
}

// handleExtensionUse is the ask: bring an on-demand extension up and hand back
// the handles. It is the only action with a lifecycle side effect, which is why
// it is its own word rather than something `get` does behind the caller's back —
// a read that dials a host is a surprise, and the caller that wants it says so.
//
// The template is returned with the runtime half, so one call gives the caller
// everything `get` would plus the instance: the notes are the operating
// instructions, and the handles are what they are instructions for.
func (s *Server) handleExtensionUse(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := request.GetArguments()
	name := strings.TrimSpace(getString(args, "name", ""))
	if name == "" {
		return toolError(CodeInvalidArgument, "%s", "name is required"), nil
	}
	ext, err := s.extensions.Store().Load(name)
	if err != nil {
		return toolError(CodeExtensionNotFound, "extension %q not found", name), nil
	}
	// The wait is a bound on the caller's patience, not on the dial: a host that is
	// slow to answer returns `probing` with what the caller should poll, rather
	// than a failure it would have to guess was not one.
	target := strings.TrimSpace(getString(args, "target", ""))
	// --channel picks one of several declared channels (issue #331). With none, the
	// default channel answers — the same call it has always been.
	channel := strings.TrimSpace(getString(args, "channel", ""))
	if channel != "" {
		// A NAME THE TEMPLATE DOES NOT HAVE IS THE CALLER'S MISTAKE, not a runtime
		// failure: answering 500 for it sent the reader looking at the extension. The
		// legal names go in the message, because the caller's next move is to pick one.
		if _, ok := ext.ChannelNamed(channel); !ok {
			return toolError(CodeInvalidArgument, "extension %q has no channel %q; the channels are %s",
				name, channel, strings.Join(ext.ChannelNames(), ", ")), nil
		}
	}
	st, err := s.extensions.AcquireChannel(name, target, channel, extensionUseBudget)
	if err != nil {
		// A PARKED EXTENSION IS A CONFLICT, NOT A FAILURE: nothing is broken and nothing will
		// change by retrying, because the reason is a key in a file that only a person edits.
		// 409 with the sentence intact is what lets the caller relay it instead of inventing
		// a diagnosis — 500 says "the server tried and could not", which is the wrong news.
		if errors.Is(err, extensions.ErrDisabled) {
			return toolError(CodeConflict, "%s (%s)", err.Error(), name), nil
		}
		return toolError(CodeOperationFailed, "starting extension %q: %s", name, err), nil
	}
	entry := extensionConfigMap(ext)
	if target != "" {
		entry["target"] = target
	}
	if channel != "" {
		entry["channel"] = channel
	}
	s.extensionRuntimeFields(entry, st, true)
	if st.Status == extensions.StatusIdle {
		entry["status"] = extensions.StatusAvailable
	}
	b, err := json.Marshal(entry)
	if err != nil {
		return toolError(CodeInternalError, "encoding extension: %s", err), nil
	}
	return mcp.NewToolResultText(string(b)), nil
}

// handleExtensionRelease hands an instance back: the explicit half of the idle
// window (issue #183). shell_id names which instance, and leaving it out releases
// every instance of the extension — which is what a caller that did not keep the
// handle means by "I am done with this".
//
// Releasing something that is not running is an ERROR rather than a quiet success:
// a caller that thinks it gave an instance back, and did not, is a caller that will
// not look again.
func (s *Server) handleExtensionRelease(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := request.GetArguments()
	name := strings.TrimSpace(getString(args, "name", ""))
	if name == "" {
		return toolError(CodeInvalidArgument, "%s", "name is required"), nil
	}
	target := strings.TrimSpace(getString(args, "target", ""))
	shellID := strings.TrimSpace(getString(args, "shell_id", ""))
	released, err := s.extensions.ReleaseTarget(name, target, shellID)
	if err != nil {
		// A NAME THE STORE DOES NOT HAVE ANSWERS LIKE EVERY OTHER DOOR: the bare
		// "extension \"x\" not found". Wrapping it in "releasing extension \"x\":"
		// printed the word twice — "releasing extension \"x\": extension \"x\" extension
		// not found" — which is the sentence a dogfood reader read back (#406).
		if errors.Is(err, extensions.ErrNotFound) {
			return toolError(CodeExtensionNotFound, "extension %q not found", name), nil
		}
		return toolError(CodeExtensionNotFound, "releasing extension %q: %s", name, err), nil
	}
	if released == 0 {
		// A RESIDENT EXTENSION HAS NO INSTANCE A CALLER HOLDS, and "has no instance to
		// release" was the sentence that hid it (#406): the row said available and named
		// a handle this verb could not touch. Naming the verb that DOES drop it turns a
		// dead end into a next step.
		if st, ok := s.extensions.Status(name); ok && st.ShellID != "" && !st.Lazy {
			return toolError(CodeConflict,
				"extension %q has no instance to release: %s is the channel the reconciler runs it on, "+
					"not one a caller holds. `restart ext %s` drops it and builds the process again.",
				name, st.ShellID, name), nil
		}
		return toolError(CodeConflict,
			"extension %q has no instance to release%s", name,
			" (it was already idle, or another caller's silence closed it)"), nil
	}
	b, err := json.Marshal(map[string]any{"name": name, "released": released})
	if err != nil {
		return toolError(CodeInternalError, "encoding release: %s", err), nil
	}
	return mcp.NewToolResultText(string(b)), nil
}

// extensionUseBudget bounds how long action=use waits for an answer. Long enough
// for a cold dial to a distant host, short enough that a wedged one is reported
// as `probing` rather than held open forever.
const extensionUseBudget = 30 * time.Second

// handleExtensionRetry asks the reconciler to bring an extension up now rather
// than waiting out its backoff. Both an agent and a human can reach for it, so
// a stuck extension is one call away from being re-probed.
func (s *Server) handleExtensionRetry(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := request.GetArguments()
	name := strings.TrimSpace(getString(args, "name", ""))
	if name == "" {
		return toolError(CodeInvalidArgument, "%s", "name is required"), nil
	}
	if _, err := s.extensions.Store().Load(name); err != nil {
		return toolError(CodeExtensionNotFound, "extension %q not found", name), nil
	}
	// A DOCUMENT THAT MOVED WITHOUT THE STORE IS RE-READ HERE, because this is the only
	// door a file-write caller has. `write <session> file ext:<name>/config.toml`, an
	// editor, a git pull — none of them tell the store, so no walk is queued and the
	// reconciler's fingerprint still describes the old template. Retrying without reading
	// handed back the old configuration and left `pending_change` set forever: the reply
	// said "re-read and rebuilt" while nothing had been read.
	//
	// ONLY WHEN SOMETHING IS ACTUALLY WAITING. A retry of a healthy extension is a probe,
	// and walking the template on every retry would tear down what the probe is about to
	// find (#322).
	if st, ok := s.extensions.Status(name); ok && st.PendingChange {
		s.extensions.Sync(ctx, name)
	}
	if err := s.extensions.RetryTarget(name, strings.TrimSpace(getString(args, "target", ""))); err != nil {
		return toolError(CodeOperationFailed, "retrying extension %q: %s", name, err), nil
	}
	return successResult(), nil
}

// handleExtensionRestart drops what an extension is running and builds it again
// from the document (issue #406).
//
// THE ANSWER IS THE EXTENSION AS IT IS NOW, not a bare success: the old handle went
// with the channel it named, so the new one has to be in the reply. "Restarted"
// without a handle leaves the caller reaching for the one that is gone.
func (s *Server) handleExtensionRestart(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := request.GetArguments()
	name := strings.TrimSpace(getString(args, "name", ""))
	if name == "" {
		return toolError(CodeInvalidArgument, "%s", "name is required"), nil
	}
	ext, err := s.extensions.Store().Load(name)
	if err != nil {
		return toolError(CodeExtensionNotFound, "extension %q not found", name), nil
	}
	// A RESTART IS A STATEMENT ABOUT THE DOCUMENT, so a copy that moved without the store
	// is re-read here for the same reason retry re-reads it: the process is about to be
	// built, and building it from a stale fingerprint would reproduce the wrong one.
	if st, ok := s.extensions.Status(name); ok && st.PendingChange {
		s.extensions.Sync(ctx, name)
	}
	target := strings.TrimSpace(getString(args, "target", ""))
	st, err := s.extensions.RestartTarget(name, target, extensionUseBudget)
	if err != nil {
		if errors.Is(err, extensions.ErrDisabled) {
			return toolError(CodeConflict, "%s (%s)", err.Error(), name), nil
		}
		return toolError(CodeOperationFailed, "restarting extension %q: %s", name, err), nil
	}
	// THE PEER THAT NAMED THE OLD CHANNEL GOES WITH IT: a mounted endpoint speaks to the
	// process that was just replaced, so the next call dials the new one rather than a
	// corpse a tunnel still points at.
	s.releaseExtPeers(name, "")
	entry := extensionConfigMap(ext)
	if target != "" {
		entry["target"] = target
	}
	s.extensionRuntimeFields(entry, st, true)
	if st.Status == extensions.StatusIdle {
		entry["status"] = extensions.StatusAvailable
	}
	b, err := json.Marshal(entry)
	if err != nil {
		return toolError(CodeInternalError, "encoding extension: %s", err), nil
	}
	return mcp.NewToolResultText(string(b)), nil
}

// handleExtensionApply makes what is running match what is on disk.
//
// WITH A NAME it is the retry pass asked a different first question: the document is
// re-read when something is waiting, the target is retried, and the answer says which of
// those happened. `success: true` cannot say it — "the file had moved and what it holds
// was rebuilt from it" and "it already said this, so nothing happened" are the same word
// to it, and telling them apart is what the caller asked.
//
// WITHOUT ONE it walks the store, and that pass has no other door. A template that
// arrived is brought up, one that changed is rebuilt, and one whose directory was deleted
// is FORGOTTEN — the last of those is a defect this closes: Forget is reachable only from
// a pass over a name, the store stops listing a name it does not have, and status folds
// over the store, so a directory removed by hand left its process running with nothing
// left to mention it.
func (s *Server) handleExtensionApply(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	name := strings.TrimSpace(getString(request.GetArguments(), "name", ""))
	if name == "" {
		return s.applyEveryExtension(ctx)
	}
	if _, err := s.extensions.Store().Load(name); err != nil {
		return toolError(CodeExtensionNotFound, "extension %q not found", name), nil
	}
	// WHAT IT DID, FROM THE WALK ITSELF. Asking the status first would answer about the
	// document alone, and miss the case the directory fingerprint is there for: a script
	// replaced in place, where no document moved and the extension still has to restart.
	rebuilt, err := s.extensions.ApplyOne(ctx, name)
	if err != nil {
		return toolError(CodeExtensionNotFound, "extension %q not found", name), nil
	}
	if err := s.extensions.RetryTarget(name, strings.TrimSpace(getString(request.GetArguments(), "target", ""))); err != nil {
		return toolError(CodeOperationFailed, "applying extension %q: %s", name, err), nil
	}
	return mcp.NewToolResultText(applyNote(rebuilt) + `{"success":true}`), nil
}

// applyEveryExtension is `apply ext` with no name: one pass over everything on disk.
func (s *Server) applyEveryExtension(ctx context.Context) (*mcp.CallToolResult, error) {
	rep, err := s.extensions.ApplyAll(ctx)
	if err != nil {
		return toolError(CodeOperationFailed, "re-reading the extension templates: %s", err), nil
	}
	broken := rep.Broken
	if broken == nil {
		broken = []extensions.BrokenTemplate{}
	}
	doc := map[string]any{
		"success":   true,
		"rebuilt":   namesOrNone(rep.Rebuilt),
		"unchanged": namesOrNone(rep.Unchanged),
		"parked":    namesOrNone(rep.Parked),
		"removed":   namesOrNone(rep.Removed),
		"broken":    broken,
	}
	b, mErr := json.Marshal(doc)
	if mErr != nil {
		return toolError(CodeOperationFailed, "encoding the report: %s", mErr), nil
	}
	return mcp.NewToolResultText(applyAllNote(rep) + string(b)), nil
}

// applyNote is what `apply ext <name>` says about what it just did. `success: true`
// cannot answer "did it pick up my change": it is the same word for "the document had
// moved and the extension was rebuilt from it" and "the document was already what it
// is". Which one it was is known before the call, so it is stated rather than implied.
func applyNote(rebuilt bool) string {
	if rebuilt {
		return "applied: something had changed since this extension was brought up — its config.toml, " +
			"or a file beside it like the script its command runs — so it was read again from disk " +
			"and what it holds was rebuilt from that.\n\n"
	}
	return "applied: nothing it can see had changed, so nothing was rebuilt. (A change that does not " +
		"affect behaviour — a comment, a key reordered — is this answer too. The comparison covers " +
		"this extension's own directory, so a file its command reads from somewhere else is not " +
		"part of it.)\n\n"
}

// namesOrNone keeps an empty group an empty LIST rather than null: a caller reading the
// JSON counts these, and "there were none" and "this field does not apply" are different
// answers.
func namesOrNone(names []string) []string {
	if names == nil {
		return []string{}
	}
	return names
}

// applyAllNote is what `apply ext` says: one line per group, in the order a reader scans
// for — what was rebuilt, what did not move, what left the disk, what is broken. A count
// alone would not answer "which", and the names are the answer.
func applyAllNote(rep extensions.ApplyReport) string {
	if rep.Empty() {
		return "applied: there are no extension templates on disk, so there was nothing to apply. " +
			"`create ext <name> --template @config.toml` writes one.\n\n"
	}
	var b strings.Builder
	b.WriteString("applied: every template on disk was read, and what runs matches it now.\n")
	applyGroup(&b, "rebuilt", rep.Rebuilt, "something on disk said otherwise — the file, or a file beside it — so what it held was rebuilt")
	applyGroup(&b, "unchanged", rep.Unchanged, "nothing on disk had moved, so nothing was rebuilt")
	applyGroup(&b, "parked", rep.Parked, "disabled or stopped, so nothing runs to rebuild")
	applyGroup(&b, "removed", rep.Removed, "gone from disk, so its channels and state were dropped")
	for _, broken := range rep.Broken {
		fmt.Fprintf(&b, "  %-9s %s — %s\n", "broken:", broken.Name, broken.Reason)
	}
	b.WriteString("\n")
	return b.String()
}

func applyGroup(b *strings.Builder, label string, names []string, why string) {
	if len(names) == 0 {
		return
	}
	fmt.Fprintf(b, "  %-9s %s  (%s)\n", label+":", strings.Join(names, ", "), why)
}

/* The authoring layer — ApplyArgs, SaveTemplate, ParseForwardDecls — lives in
   internal/extensions now, so the WebUI's create/update routes apply an author's
   arguments through the same code this tool does. A rule for what makes a
   template valid therefore has one home and two callers. */

func extensionSaveError(err error) *mcp.CallToolResult {
	return toolError(CodeInvalidArgument, "extension not saved: %s", err)
}

func extensionSaved(s *Server, ext *extensions.Extension) (*mcp.CallToolResult, error) {
	// The store's own change subscription triggers the reconciler, so the
	// session is coming up; the returned template is what was persisted.
	st, _ := s.extensions.Status(ext.Name)
	entry := extensionConfigMap(ext)
	status, next := extensionStatusWord(ext.Name, st, ext.IsEnabled())
	entry["status"] = status
	if next != "" {
		entry["next"] = next
	}
	b, err := json.Marshal(entry)
	if err != nil {
		return toolError(CodeInternalError, "encoding extension: %s", err), nil
	}
	return mcp.NewToolResultText(string(b)), nil
}

// extensionConfigMap renders a template with the same key names the tool's
// arguments use, so what an agent reads from get is what it would send to
// update.
func extensionConfigMap(ext *extensions.Extension) map[string]any {
	entry := map[string]any{
		"name":        ext.Name,
		"target":      ext.Target,
		"description": ext.Description,
		"enabled":     ext.IsEnabled(),
		"mode":        ext.Mode,
		"command":     ext.Command,
		"allow":       ext.Allow,
		"paths":       ext.Paths,
		"notes":       ext.Notes,
	}
	if ext.URL != "" {
		entry["url"] = ext.URL
	}
	if len(ext.Headers) > 0 {
		// HEADER VALUES ARE THE CREDENTIAL SLOT, so they are masked by NAME here.
		//
		// `headers` exists to carry what a remote MCP endpoint wants outside the URL
		// (config.go: "e.g. a credential"), and this reply is read by an agent and
		// recorded in a transcript. Echoing `Authorization: Bearer …` verbatim put a
		// secret into a context and a log — the same mistake the host side already
		// refuses, where `ls host` prints `••••••@••••••:••••` and `has_password`
		// instead of the value. The NAME stays: a caller needs to know the template
		// authenticates and how, not what the secret is.
		headers := make(map[string]string, len(ext.Headers))
		for k := range ext.Headers {
			headers[k] = maskFixedWidth
		}
		entry["headers"] = headers
	}
	if len(ext.Args) > 0 {
		entry["args"] = ext.Args
	}
	if ext.Rows > 0 {
		entry["rows"] = ext.Rows
	}
	if ext.Cols > 0 {
		entry["cols"] = ext.Cols
	}
	if len(ext.Forwards) > 0 {
		entry["forwards"] = ext.Forwards
	}
	if len(ext.Targets) > 0 {
		entry["targets"] = ext.Targets
	}
	// CHANNELS APPEAR ONLY WHEN THE FILE USED THE V2 SPELLING (issue #331), so a
	// template written before it prints exactly the shape it printed then — and one
	// that has several channels says so, because "what runs" is no longer one field.
	if len(ext.Channels) > 0 {
		entry["channels"] = ext.Channels
	}
	return entry
}

// extensionStatusWord is the word a reply prints for a template's state.
//
// `unavailable` IS TWO DIFFERENT PIECES OF NEWS (#159 D3). It is the reconciler's
// initial state — "nothing has proved this works yet" — and also its terminal one
// for a probe that failed. A caller that had just created an extension read the
// first as the second, concluded the create had failed and retried in a loop,
// while the walk that would answer the question was already scheduled. So the two
// are told apart by what the state actually holds: no session and no failures
// means nobody has tried yet, and that prints as the transitional word. A disabled
// template is never "starting" — nothing will walk it — and a template with a
// failure keeps `unavailable`, because that is the word that makes a reader look
// at the reason.
func extensionStatusWord(name string, st extensions.Status, enabled bool) (word, next string) {
	word = statusOr(st, extensions.StatusUnavailable)
	switch {
	case word == extensions.StatusIdle:
		// NOT A FAULT, AND THE WORD HAS TO SAY SO. An on-demand extension that
		// nothing has asked for holds nothing, which is the design rather than a
		// failure — so it gets its own word and its own instruction instead of
		// falling into `unavailable` and sending the caller looking for a reason
		// that does not exist (issue #183).
		return word, "not running; it starts when something asks for it — `open ext " + name + "` does that and returns its handles"
	case word == extensions.StatusProbing:
		// THE RECONCILER'S OWN TRANSITIONAL STATE, and it means the same thing to the
		// caller as the fallback below: not up, nothing failed, look again. It used to
		// fall into the early return and lose the hint — so the hint was present only in
		// the window before the reconciler picked the template up, and vanished the
		// moment it did (startProbe sets this state itself). That is backwards: the
		// caller that just created a template is most likely to see `probing` set by the
		// reconciler, because the create is what triggered the walk.
	case word != extensions.StatusUnavailable || len(st.Failures) > 0 || st.SessionID != "":
		return word, ""
	case !enabled:
		return extensions.StatusDisabled, ""
	default:
		word = extensions.StatusProbing
	}
	return word, "the reconciler is trying it now; `get ext " + name + "` reports how it went"
}

// extensionRuntimeFields writes the reconciler's half of an extension onto a
// result entry: the status, the handles an available extension is driven
// through, the tunnels it declared, and how long until the next automatic
// attempt. The list and get surfaces differ only in how much of the failure
// history they carry — the list keeps the latest reason, get keeps the history —
// so everything they share is written once, here.
func (s *Server) extensionRuntimeFields(entry map[string]any, st extensions.Status, withHistory bool) {
	enabled, _ := entry["enabled"].(bool)
	name, _ := entry["name"].(string)
	status, next := extensionStatusWord(name, st, enabled)
	entry["status"] = status
	if next != "" {
		entry["next"] = next
	}
	if st.SessionID != "" {
		entry["session_id"] = st.SessionID
	}
	if st.ShellID != "" {
		entry["shell_id"] = st.ShellID
		// THE INDEX IS A FACT THE SESSION MANAGER OWNS (issue #211). An extension
		// restarted by the reconciler takes the next index on the shared connection
		// (`:2`, `:3`), and leaving it off made the open envelope invent `:1` from
		// nowhere — right by accident for the first channel, and a guaranteed 404
		// once the instance had been rebuilt.
		if s.sessMgr != nil {
			if cs, bad := s.requireShell(st.ShellID); bad == nil && cs != nil {
				if idx := cs.Info().Index; idx > 0 {
					entry["index"] = float64(idx)
				}
			}
		}
	}
	if st.PendingChange {
		// THE DOCUMENT MOVED AND NOTHING REBUILT FROM IT. This is the answer to a question
		// a caller otherwise has to remember asking: `write <session> file
		// ext:<name>/config.toml` puts bytes in the right place and answers 200, and the
		// store — the only writer that tells the reconciler — was not involved. So does an
		// editor, a git pull, a script. Rather than guard one write path, this compares the
		// file against the fingerprint the extension was brought up from, which covers all
		// of them.
		//
		// IT IS A FACT, NOT A REFUSAL: the file is legitimately writable and a caller may
		// be assembling a change across several writes. What is not acceptable is silence.
		entry["pending_change"] = true
		entry["next"] = "config.toml has changed since this extension was brought up, and the running " +
			"one is still the old template. `apply ext " + name + "` re-reads it and rebuilds only " +
			"if the change is real. (`edit ext " + name + " --old-text` makes the change and the " +
			"notification in one call, so it never lands here.)"
	}
	if st.Stopped {
		// A STOP IS A PERSON'S ASK, AND IT IS OTHERWISE INVISIBLE: the row's status is
		// `idle`, the same word one nobody has asked for shows, so a caller could not
		// tell whether `apply ext <name>` would be retrying a human's decision or just
		// starting a lazy extension (dogfood round 33).
		entry["stopped"] = true
		entry["next"] = "a person pressed Stop on this extension: status stays idle until someone asks " +
			"for it again. `apply ext " + name + "` or `restart ext " + name + "` clears the stop and starts it; " +
			"`apply ext` with no name does not."
	}
	if st.Lazy {
		// HOW LONG IT HAS BEEN IDLE, AND HOW LONG IT HAS LEFT. Both are facts the
		// caller cannot derive: the clock starts at the last ask, which may have been
		// another caller's.
		entry["lazy"] = true
		if st.IdleTimeoutMs > 0 {
			entry["idle_timeout_ms"] = st.IdleTimeoutMs
		}
		if st.IdleForMs > 0 {
			entry["idle_for_ms"] = st.IdleForMs
		}
	}
	if st.ClosedSessionID != "" || st.ClosedAt > 0 {
		// THE INSTANCE THAT WAS TAKEN AWAY, for the caller still holding its handle.
		entry["closed_session_id"] = st.ClosedSessionID
		if st.ClosedShellID != "" {
			entry["closed_shell_id"] = st.ClosedShellID
		}
		entry["closed_at"] = st.ClosedAt
		entry["closed_reason"] = st.ClosedReason
	}
	// A MULTI-CHANNEL TEMPLATE REPORTS ITS CHANNELS WITH THEIR HANDLES (issue #331).
	// The template's own list said what the channels ARE; this says what they are
	// DOING — name, host, handle, status — which is the question `ext get` is asked.
	// The declaration is still in the file, and a channel that is declared but not
	// running appears here with the reason rather than being dropped.
	if len(st.Channels) > 0 {
		entry["channels"] = st.Channels
	}
	if len(st.Forwards) > 0 {
		entry["forwards"] = st.Forwards
	}
	if len(st.Targets) > 0 {
		entry["targets_status"] = st.Targets
	}
	// RECONCILIATION FIELDS (issue #325): when was this last active, how many times
	// has it recovered, and what does the transport say right now? Only on `get`
	// (`withHistory == true`) for the full probe, because `list` stays one compact row
	// per extension.
	if st.LastActiveAt > 0 {
		entry["last_active_at"] = st.LastActiveAt
	}
	if st.Restarts > 0 {
		entry["restarts"] = st.Restarts
	}
	if withHistory && st.Liveness != nil {
		entry["liveness"] = st.Liveness
	}
	if n := len(st.Failures); n > 0 {
		switch {
		case withHistory:
			entry["failures"] = st.Failures
			entry["next_retry"] = retryIn(st.NextRetry)
		case st.Status != extensions.StatusAvailable:
			// The list carries the reason an extension is down, not a repair it has
			// already made: an old exit code beside an available status reads as a
			// current fault. The history is one action=get away.
			entry["last_failure"] = st.Failures[n-1]
			entry["next_retry"] = retryIn(st.NextRetry)
		}
	}
}

func statusOr(st extensions.Status, def string) string {
	if st.Status == "" {
		return def
	}
	return st.Status
}

// retryIn renders when the reconciler will try again in the terms a reader can
// act on: a duration, "now" once the window has elapsed, and — for a zero — the
// fact that nothing is scheduled. Zero means the automatic budget is spent, not
// "immediately", and saying nothing would leave an agent polling a host that is
// not being retried, so the key names the way out.
func retryIn(nextRetryMs int64) string {
	if nextRetryMs <= 0 {
		// THE WAY OUT IS A LINE, NOT A TOOL ARGUMENT. This used to say "use
		// action=retry", naming the `extension` tool's own parameter — which the
		// single-tool build does not expose (`tools/list` answers `term` alone), so a
		// caller that followed the instruction had nothing to pass it to. The DSL
		// spelling is the one that works from the tool a caller actually has.
		//
		// BOTH LINES ARE OFFERED BECAUSE THEY ANSWER DIFFERENT QUESTIONS (#406): a retry
		// probes the channel it has, and a restart drops that channel and builds the
		// process again. Naming only retry left an extension that answers wrongly with
		// no way forward — the probe kept reusing the channel that was the problem.
		return "none scheduled; `apply ext <name>` retries it by hand and `restart ext <name>` " +
			"drops its channel and rebuilds it"
	}
	if d := time.Until(time.UnixMilli(nextRetryMs)); d > 0 {
		return "in " + d.Round(time.Second).String()
	}
	return "now"
}
