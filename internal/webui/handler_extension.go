package webui

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"

	"github.com/open-mcp-ai/termcp/internal/extensions"
)

// extensionSummary is one row of the right panel: its name, the reconciler's
// verdict, and the holes a human on this installation still has to fill.
type extensionSummary struct {
	Name        string `json:"name"`
	Target      string `json:"target"`
	Description string `json:"description,omitempty"`
	Enabled     bool   `json:"enabled"`
	Status      string `json:"status"`
	// URL is set for a template that names an HTTP MCP endpoint instead of a
	// program: the card shows what it talks to, which is the one field that says
	// which of the two shapes this is.
	URL string `json:"url,omitempty"`
	// SessionID/ShellID are the handles a click opens. Empty when the extension
	// is not available, which is exactly the case the card has to explain.
	SessionID string `json:"session_id,omitempty"`
	ShellID   string `json:"shell_id,omitempty"`
	// Forwards are the tunnels the extension declared, with the address each one
	// is listening on once it is up.
	Forwards []extensions.ForwardStatus `json:"forwards,omitempty"`
	// Failure is the most recent reason an extension is not up. One line, not
	// the whole history: the panel shows the verdict, the API serves the rest.
	Failure *extensions.Failure `json:"failure,omitempty"`
	// NextRetryMs is when the reconciler tries again (Unix ms), 0 = no retry
	// scheduled. The panel renders it as a countdown for a human waiting on it.
	NextRetryMs int64 `json:"next_retry_ms,omitempty"`
	// Targets breaks a multi-host extension down per host. Empty for the common
	// single-target template, whose fields are mirrored at the top level.
	Targets      []extensions.TargetStatus `json:"targets,omitempty"`
	HostCount    int                       `json:"host_count"`
	ForwardCount int                       `json:"forward_count"`
	// Holes is what the template still asks this installation for. A card with
	// unfilled holes is not broken — it is installed and waiting — and the panel
	// needs the two to look different, because one is a click and the other is a
	// repair.
	Holes []extensions.Hole `json:"holes,omitempty"`
	// Needs is the names of the unfilled holes, for a compact badge.
	Needs []string `json:"needs,omitempty"`
	// Instances is how many channels a caller is driving right now. The card uses it
	// to choose between the Stop key and the Start key: `available` alone is not
	// enough, because an on-demand extension that is up holds channels someone is
	// reading and one with none has nobody left to stop.
	Instances int `json:"instances,omitempty"`
	// Stopped is the runtime pause: a person pressed Stop and nothing has asked for
	// it since. It is separate from Enabled because the two answer different
	// questions and the card draws them as different controls — the switch is a
	// file, this is a run. A panel that showed only one of them would have to pick
	// which of a person's two intentions to forget.
	Stopped bool `json:"stopped,omitempty"`
}

// summarizeExtension folds a template and its reconciler status into one panel
// row. A template whose state the reconciler has not reached yet reports
// unavailable — an extension starts down and has to be proved up.
func summarizeExtension(ext *extensions.Extension, st extensions.Status) extensionSummary {
	out := extensionSummary{
		Name:        ext.Name,
		Target:      ext.Target,
		Description: ext.Description,
		Enabled:     ext.IsEnabled(),
		Status:      st.Status,
		URL:         ext.URL,
		SessionID:   st.SessionID,
		ShellID:     st.ShellID,
		Forwards:    st.Forwards,
		NextRetryMs: st.NextRetry,
		Targets:     st.Targets,
		Stopped:     st.Stopped,
		Instances:   st.Instances,
	}
	for _, target := range ext.EffectiveTargets() {
		out.HostCount++
		out.ForwardCount += len(target.Forwards)
	}
	// The failure is reported only while the extension is not up: it is the reason
	// the reader is looking at a down card, and one that outlived its repair puts
	// an old exit code under a running extension's name. The history stays in the
	// detail read, which is where the extension's status card gets it.
	if n := len(st.Failures); n > 0 && out.Status != extensions.StatusAvailable {
		out.Failure = &st.Failures[n-1]
	}
	if out.Status == "" {
		out.Status = extensions.StatusUnavailable
	}
	return out
}

// summarizeExtensions folds every stored template and its reconciler status into
// panel rows. A template whose state the reconciler has not reached yet reports
// unavailable — an extension starts down and has to be proved up — and one whose
// file no longer parses is listed anyway, with whatever failure the reconciler
// recorded on it rather than as a gap in the panel.
//
// IT READS EVERYTHING, so it is the pull side: the REST listing, whose caller asked
// a question and is waiting for the answer. The socket's frames go through
// Handler.extensionRows instead, which reuses what has not moved.
func summarizeExtensions(r *extensions.Reconciler) []extensionSummary {
	names, err := r.Store().List()
	if err != nil {
		return nil
	}
	rows := make([]extensionSummary, 0, len(names))
	for _, name := range names {
		ext, holes, err := r.Store().LoadWithHoles(name)
		rows = append(rows, rowFor(r, name, cachedTemplate{ext: ext, holes: holes, err: err}))
	}
	return rows
}

// extensionRowCache is the panel's memory: the template last read for each
// extension, so a frame caused by one transition re-reads one template instead of
// every one.
//
// IT CACHES THE FILES AND NOT THE ROW, and that is the whole design. Reading one
// status is a memory snapshot, but it is also where a stale channel is noticed
// (StatusFor → reapEnded) and where a template that arrived without an event is
// picked up (→ askOnce). A cached ROW would skip both: the panel would show a dead
// shell as available until something else happened to that extension, and the very
// read that closes those gaps would have been the one removed to save time. So the
// expensive half — two file reads, a TOML parse, a render, a second parse, 0.5ms a
// template — is what is remembered, and every frame still asks the reconciler for
// the current status of all 150 (150 memory snapshots, no syscalls).
//
// A TEMPLATE IS DROPPED BY NAME, which is why the reconciler's signal carries one.
// Re-reading all 150 files per frame measured at 143ms against 0.5ms for the one that
// actually changed; and a frame fires for every session list change, every tab
// opening, every forward, so that re-read was paid mostly on frames no extension had
// touched.
//
// AN EMPTY NAME MEANS EVERY TEMPLATE GOES, per the contract on Reconciler.SetOnChange.
type extensionRowCache struct {
	// THE ROWS ARE AN IMMUTABLE SNAPSHOT behind an atomic pointer. Building a frame
	// produces a whole new map; a concurrent reader keeps whichever complete map it
	// loaded. There is no field to half-update, so there is no lock to get wrong.
	//
	// A build is never concurrent with another build: extensionRows is called from the
	// frame path, and a second builder would only mean the later map wins.
	tpls atomic.Pointer[map[string]cachedTemplate]
}

// cachedTemplate is one extension's files as they were last read, or the error
// reading them produced. A template that no longer parses is cached as the fact
// that it does not, so a broken extension is not re-parsed on every frame either —
// and it stays broken in the same way until its file moves, which is exactly what
// invalidates this entry.
type cachedTemplate struct {
	ext   *extensions.Extension
	holes []extensions.Hole
	err   error
	// wrote is the store's write count when these files were read. Comparing it is
	// what catches a write whose reconcile folded to the same status and therefore
	// announced nothing (see Store.WriteCount).
	wrote uint64
}

// invalidate drops what a move named. An empty name drops everything, per the
// contract on Reconciler.SetOnChange.
//
// IT IS NOT THE ONLY WAY AN ENTRY GOES STALE, and the other one is cheaper to trust:
// each entry remembers the store's write count at the moment it was read, so a frame
// that raced a write stores a count that no longer matches and is re-read next time.
// That is what makes a middle-of-the-frame edit impossible to serve forever instead
// of merely unlikely.
func (c *extensionRowCache) invalidate(name string) {
	cur := c.tpls.Load()
	if cur == nil {
		return
	}
	if name == "" {
		c.tpls.Store(nil)
		return
	}
	if _, ok := (*cur)[name]; !ok {
		return
	}
	// Copy-on-write: the frame that is reading the old map keeps a complete one.
	next := make(map[string]cachedTemplate, len(*cur))
	for k, v := range *cur {
		if k != name {
			next[k] = v
		}
	}
	c.tpls.Store(&next)
}

// extensionRows builds the panel's rows for one frame, re-reading only what the
// reconciler said had moved.
//
// List STILL RUNS EVERY FRAME, and it is not waste: it is the only thing that
// notices a template that arrived on disk without an event — an editor, a git pull,
// an scp, `write <session> file ext:<name>/config.toml`. Those 150 directory stats
// are the half of the frame that keeps the panel honest; the 150 template reads this
// cache removes are the other half.
func (h *Handler) extensionRows() []extensionSummary {
	r := h.Extensions
	names, err := r.Store().List()
	if err != nil {
		return nil
	}
	c := &h.extRows
	var cached map[string]cachedTemplate
	if p := c.tpls.Load(); p != nil {
		cached = *p
	}

	rows := make([]extensionSummary, 0, len(names))
	built := make(map[string]cachedTemplate, len(names))
	for _, name := range names {
		wrote := r.Store().WriteCount(name)
		ct, ok := cached[name]
		if !ok || ct.wrote != wrote {
			/* ONE READ OF THE TWO FILES, and every fact below comes out of it. It
			   used to be three: Status loaded the extension, the summary loaded it
			   again for the counts, and Holes read the same template and values a
			   third time. A frame over 150 templates opened 450 file pairs to answer
			   one list. */
			ext, holes, err := r.Store().LoadWithHoles(name)
			ct = cachedTemplate{ext: ext, holes: holes, err: err, wrote: wrote}
		}
		built[name] = ct
		rows = append(rows, rowFor(r, name, ct))
	}

	// Rebuilding the map from this frame's names also drops the entries for
	// templates that are gone.
	c.tpls.Store(&built)
	return rows
}

// rowFor turns one extension's files and its CURRENT status into a panel row.
//
// THE STATUS IS ALWAYS READ FRESH, even when the files were not, because that read is
// where a dead shell is retired and a never-reconciled template is picked up.
func rowFor(r *extensions.Reconciler, name string, ct cachedTemplate) extensionSummary {
	st := r.StatusFor(name, ct.ext)
	if ct.err != nil {
		// A template that no longer parses has no extension to read, so only the
		// name and the reconciler's verdict are known — but the SWITCH is still a fact
		// about this machine, and it is kept in state.toml rather than in the file that
		// would not parse. Reporting it as false unconditionally made the one card a
		// person most wants to park the one whose switch could not be pressed: the
		// write 404'd on the same load that produced this row.
		row := extensionSummary{
			Name:    name,
			Enabled: r.Store().EnabledState(name),
			Status:  firstNonEmpty(st.Status, extensions.StatusUnavailable),
		}
		// AN INSTALLED TEMPLATE WAITING FOR VALUES IS NOT A BROKEN ONE. The
		// difference is the whole installation story: one card needs a value typed
		// in, the other needs a file repaired, and a panel that shows them the same
		// way teaches neither.
		row.Holes, row.Needs = needsOf(ct.holes)
		if len(row.Needs) > 0 {
			row.Status = extensions.StatusIdle
		}
		return row
	}
	row := summarizeExtension(ct.ext, st)
	row.Holes, row.Needs = needsOf(ct.holes)
	return row
}

// needsOf splits holes into the list the panel shows and the names it badges, and
// answers both as nothing when the template asks for nothing.
func needsOf(holes []extensions.Hole) ([]extensions.Hole, []string) {
	if len(holes) == 0 {
		return nil, nil
	}
	var needs []string
	for _, h := range holes {
		if !h.Set {
			needs = append(needs, h.Name)
		}
	}
	return holes, needs
}

func (h *Handler) handleListExtensions(w http.ResponseWriter, r *http.Request) {
	if h.Extensions == nil {
		writeJSON(w, http.StatusOK, map[string]any{"extensions": []extensionSummary{}})
		return
	}
	rows := summarizeExtensions(h.Extensions)
	if rows == nil {
		rows = []extensionSummary{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"extensions": rows})
}

func (h *Handler) handlePreviewExtension(w http.ResponseWriter, r *http.Request) {
	if h.Extensions == nil {
		http.Error(w, "extensions are not configured", http.StatusServiceUnavailable)
		return
	}
	name := r.PathValue("name")
	if name == "" {
		http.Error(w, "extension name is required", http.StatusBadRequest)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, extensions.MaxConfigSize+1))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if len(body) > extensions.MaxConfigSize {
		http.Error(w, "extension template too large", http.StatusRequestEntityTooLarge)
		return
	}
	values, err := h.Extensions.Store().Values(name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	rendered, err := extensions.Render(body, values)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// VALIDATED THE WAY Load VALIDATES, so a preview cannot call something fine that
	// the store will refuse the moment it is saved.
	parsed, err := extensions.Parse(rendered)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	parsed.Name = name
	parsed.Normalize()
	if err := parsed.Validate(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/toml; charset=utf-8")
	_, _ = w.Write(rendered)
}

// handleTemplateTarget names the host a single-target template runs on.
//
//	POST /api/extensions/template/target
//	  {"toml": "<document>", "target": "vps"}
//
// IT WRITES NOTHING, like the forward editor beside it: the reply is the edited document
// and saving is still POST/PUT /api/extensions. It exists because `target` is the one key
// every extension has and the one a person can say in a word — asking them to type it into
// the TOML box means asking them to learn where it goes and how it is quoted.
func (h *Handler) handleTemplateTarget(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Toml   string `json:"toml"`
		Target string `json:"target"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4*extensions.MaxConfigSize)).Decode(&req); err != nil {
		http.Error(w, "invalid request: "+err.Error(), http.StatusBadRequest)
		return
	}
	doc, err := extensions.SetTemplateTarget(req.Toml, req.Target)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"toml": doc})
}

// handleTemplateForwards reads and edits the [[forward]] tables of a template document.
//
//	POST /api/extensions/template/forwards
//	  {"toml": "<document>", "op": "list"}
//	  {"toml": "<document>", "op": "add", "forward": {"kind": "local", ...}}
//	  {"toml": "<document>", "op": "remove", "index": 0}
//
// IT WRITES NOTHING. The document belongs to the editor that posted it, and saving is
// still POST/PUT /api/extensions: this is the half a textarea cannot do — knowing where
// one [[forward]] table ends and the next begins — so the port-forward form can put a
// tunnel into a template without anyone typing TOML.
//
// EVERY REPLY CARRIES THE DOCUMENT BACK, including the ones that only listed it: the
// caller's next request is then about the text the person is looking at, rather than
// about a copy that drifted from it.
func (h *Handler) handleTemplateForwards(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Toml    string                      `json:"toml"`
		Op      string                      `json:"op"`
		Forward *extensions.TemplateForward `json:"forward"`
		Index   int                         `json:"index"`
	}
	// The body carries a document inside JSON, so quotes and newlines are escaped at
	// roughly twice their size; the template's own cap is applied by Parse, on the
	// decoded text.
	if err := json.NewDecoder(io.LimitReader(r.Body, 4*extensions.MaxConfigSize)).Decode(&req); err != nil {
		http.Error(w, "invalid request: "+err.Error(), http.StatusBadRequest)
		return
	}
	doc := req.Toml
	var err error
	switch req.Op {
	case "", "list":
		// Nothing to change: the reply is the list of what the document already says.
	case "add":
		if req.Forward == nil {
			http.Error(w, "add needs a forward", http.StatusBadRequest)
			return
		}
		if doc, err = extensions.AddTemplateForward(doc, *req.Forward); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	case "remove":
		if doc, err = extensions.RemoveTemplateForward(doc, req.Index); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	default:
		http.Error(w, "unknown op "+req.Op+": list, add or remove", http.StatusBadRequest)
		return
	}
	forwards, err := extensions.TemplateForwards(doc)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	hosts, err := extensions.TemplateHosts(doc)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	target, err := extensions.TemplateTarget(doc)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// hosts is how the editor tells the two shapes apart: with a [[targets]] list its
	// tunnels belong to their hosts and the top-level add has nowhere to put one. target
	// is the single host the other shape names, which the editor shows as a field.
	writeJSON(w, http.StatusOK, map[string]any{"toml": doc, "forwards": forwards, "hosts": hosts, "target": target})
}

func (h *Handler) handleGetExtension(w http.ResponseWriter, r *http.Request) {
	if h.Extensions == nil {
		writeJSON(w, http.StatusOK, map[string]any{})
		return
	}
	name := r.PathValue("name")
	// `format=toml` answers the TEMPLATE — the document with its holes — because that
	// is what an author or a package writes. It is not the extension: the extension is
	// the template plus this installation's values.
	if r.URL.Query().Get("format") == "toml" {
		raw, err := h.Extensions.Store().Template(name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/toml; charset=utf-8")
		_, _ = w.Write(raw)
		return
	}
	holes, holesErr := h.Extensions.Store().Holes(name)
	if holesErr != nil {
		http.NotFound(w, r)
		return
	}
	ext, err := h.Extensions.Store().Load(name)
	if err != nil {
		// A template whose holes are unfilled still has a detail view: it is the view
		// that says which holes are unfilled. Reporting 404 here would tell a reader the
		// extension does not exist when the truth is that it needs one value.
		var missing []string
		for _, hole := range holes {
			if !hole.Set {
				missing = append(missing, hole.Name)
			}
		}
		if len(missing) > 0 {
			writeJSON(w, http.StatusOK, map[string]any{
				"name":     name,
				"holes":    holes,
				"needs":    missing,
				"status":   extensions.StatusIdle,
				"template": "the template is stored and waiting for these values",
			})
			return
		}
		http.NotFound(w, r)
		return
	}
	st, _ := h.Extensions.Status(name)
	// The detail view serves the rendered extension AND the holes behind it: what an
	// extension does, and what this installation supplied to make it do that.
	writeJSON(w, http.StatusOK, map[string]any{
		"extension":     summarizeExtension(ext, st),
		"target":        ext.Target,
		"targets":       ext.Targets,
		"mode":          ext.Mode,
		"command":       ext.Command,
		"args":          ext.Args,
		"allow":         ext.Allow,
		"paths":         ext.Paths,
		"notes":         ext.Notes,
		"holes":         holes,
		"failures":      st.Failures,
		"forward_decls": ext.Forwards,
	})
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

/* The three authoring routes. They are the browser's half of the same authoring
   layer the MCP `extension` tool uses — both decode the author's fields into a
   map, hand it to extensions.ApplyArgs, and persist through the same Store this
   tool writes. A field an author omits keeps its stored value on update and the
   conventional default on create; a field present but empty clears it.
   That is the whole semantic contract, and because it lives in
   internal/extensions the two callers cannot drift apart on it. */

// readExtensionBody is the shared decode for create and update. A body over the
// limit is refused rather than truncated: a truncated template would validate
// against fields the author did not send.
func readExtensionBody(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	body, err := io.ReadAll(io.LimitReader(r.Body, extensions.MaxConfigSize+1))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return nil, false
	}
	if len(body) > extensions.MaxConfigSize {
		http.Error(w, "extension template too large", http.StatusRequestEntityTooLarge)
		return nil, false
	}
	// A TOML body is the template itself, which is what the document view sends back.
	// Two spellings of one route, because the two callers send different things: the
	// panel sends a command (`{template, values}`), a person pasting a package sends
	// the document.
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/toml") {
		return map[string]any{"template": string(body)}, true
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return map[string]any{}, true
	}
	var args map[string]any
	if err := json.Unmarshal(body, &args); err != nil {
		http.Error(w, "invalid JSON body: "+err.Error(), http.StatusBadRequest)
		return nil, false
	}
	if args == nil {
		args = map[string]any{}
	}
	return args, true
}

func extensionName(r *http.Request) string {
	return strings.TrimSpace(r.PathValue("name"))
}

// enabledOnly reports the switch when the body carries it and nothing else, which is
// the one update that can be answered without the template. A non-bool falls through
// to ApplyArgs, which has the error message for it.
func enabledOnly(args map[string]any) (bool, bool) {
	if len(args) != 1 {
		return false, false
	}
	on, isBool := args["enabled"].(bool)
	return on, isBool
}

// batchSetEnabled applies one switch to every name in a batch path, in one request.
func (h *Handler) batchSetEnabled(w http.ResponseWriter, path string, args map[string]any) {
	on, ok := enabledOnly(args)
	if !ok {
		http.Error(w, "a batch update carries only `enabled`, true or false", http.StatusBadRequest)
		return
	}
	results := make([]map[string]any, 0)
	for _, name := range splitBatch(path) {
		if !h.Extensions.Store().Exists(name) {
			results = append(results, map[string]any{"id": name, "ok": false, "code": "extension_not_found", "error": "no template is stored under " + name})
			continue
		}
		if err := h.Extensions.Store().SetEnabled(name, on); err != nil {
			results = append(results, map[string]any{"id": name, "ok": false, "code": "operation_failed", "error": err.Error()})
			continue
		}
		results = append(results, map[string]any{"id": name, "ok": true})
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

// bodyName is the create route's name: the file's directory is not in the path
// on a POST, so the author names it in the body. A non-string is refused rather
// than stringified — a name an author sent as a number is not a name.
func bodyName(args map[string]any) (string, bool) {
	if v, ok := args["name"]; ok {
		s, ok := v.(string)
		if !ok {
			return "", false
		}
		return strings.TrimSpace(s), true
	}
	return "", true
}

func (h *Handler) handleCreateExtension(w http.ResponseWriter, r *http.Request) {
	if h.Extensions == nil {
		http.Error(w, "extensions are not configured", http.StatusServiceUnavailable)
		return
	}
	args, ok := readExtensionBody(w, r)
	if !ok {
		return
	}
	name, isString := bodyName(args)
	if !isString {
		http.Error(w, "name must be a string", http.StatusBadRequest)
		return
	}
	if name == "" {
		// A pasted document carries no name — a stored template is named by its
		// directory — so the create route takes it from the query.
		name = strings.TrimSpace(r.URL.Query().Get("name"))
	}
	if name == "" {
		http.Error(w, "name is required", http.StatusBadRequest)
		return
	}
	if taken, loadable := h.Extensions.Store().NameState(name); taken && loadable {
		http.Error(w, "extension "+name+" already exists; use PUT to change it", http.StatusConflict)
		return
	}
	if template, ok := args["template"].(string); ok && strings.TrimSpace(template) != "" {
		if err := h.Extensions.Store().SaveTemplate(name, []byte(template)); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if values, ok := args["values"].(map[string]any); ok && len(values) > 0 {
			if !h.applyValues(w, name, values) {
				return
			}
		}
		h.writeExtensionAfterEdit(w, name, http.StatusCreated, true)
		return
	}
	ext := extensions.Extension{}
	ext.Name = name
	if err := extensions.ApplyArgs(&ext, args, false); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := extensions.SaveStruct(h.Extensions.Store(), &ext); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	h.writeExtensionAfterEdit(w, name, http.StatusCreated, true)
}

// applyValues stores a value set and answers the two failures differently.
//
// A REFUSED VALUE IS A 400 — it names a hole this template does not have, or a type
// it cannot hold — and nothing was written. A value that IS stored but does not yet
// render is not an error at all: the caller's input is the only copy of itself, so
// it is kept and the row comes back with what is still missing. Collapsing the two
// would either throw away a half-typed port or claim a typo was accepted.
func (h *Handler) applyValues(w http.ResponseWriter, name string, values map[string]any) bool {
	err := h.Extensions.Store().SetValues(name, values)
	if err == nil {
		return true
	}
	var notApplied *extensions.NotApplied
	if errors.As(err, &notApplied) {
		return true
	}
	http.Error(w, err.Error(), http.StatusBadRequest)
	return false
}

// writeExtensionAfterEdit answers with either the running extension or the holes
// it still needs. Installing a template before filling its holes is a successful
// install, not a failed write.
//
// ASK IS WHETHER THIS WRITE IS ALSO A REQUEST TO USE IT. Creating an extension is:
// the person typed a command and pressed Create, and a template that never comes up
// would read as a failed create. Editing one is not: a value, a document, or the
// enable switch is a statement about the template, and the one thing an edit must
// never do is clear a person's Stop (that is Acquire's other effect, and it made
// 停止 → 禁用 → 启用 come back running).
func (h *Handler) writeExtensionAfterEdit(w http.ResponseWriter, name string, status int, ask bool) {
	holes, _ := h.Extensions.Store().Holes(name)
	missing, _ := h.Extensions.Store().Missing(name)
	ext, err := h.Extensions.Store().Load(name)
	if err != nil {
		writeJSON(w, status, map[string]any{"name": name, "holes": holes, "needs": missing, "stored": true})
		return
	}
	// A RESIDENT OR FORWARDING TEMPLATE NEEDS NO ASK — the reconciler reacts to the
	// store's write and brings it up on that pass. The ask here is for the on-demand
	// kind, which otherwise stays down until `open ext`; it also carries the status
	// forward in one round trip, which is what the panel paints.
	if ask {
		_, _ = h.Extensions.Acquire(name, 0)
	}
	st, _ := h.Extensions.Status(name)
	// THE HOLES TRAVEL WITH THE ROW either way. A caller that just typed a value needs
	// to see whether it filled the hole it was aimed at, and a row that says
	// "available" while a value sits unused would be the panel lying about what it
	// just did.
	writeJSON(w, status, map[string]any{
		"extension": summarizeExtension(ext, st),
		"holes":     holes,
		"needs":     missing,
	})
}

func (h *Handler) handleUpdateExtension(w http.ResponseWriter, r *http.Request) {
	if h.Extensions == nil {
		http.Error(w, "extensions are not configured", http.StatusServiceUnavailable)
		return
	}
	name := extensionName(r)
	if name == "" {
		http.Error(w, "name is required", http.StatusBadRequest)
		return
	}
	args, ok := readExtensionBody(w, r)
	if !ok {
		return
	}
	if template, ok := args["template"].(string); ok && strings.TrimSpace(template) != "" {
		if err := h.Extensions.Store().SaveTemplate(name, []byte(template)); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if values, ok := args["values"].(map[string]any); ok && len(values) > 0 {
			if !h.applyValues(w, name, values) {
				return
			}
		}
		h.writeExtensionAfterEdit(w, name, http.StatusOK, false)
		return
	}
	if values, ok := args["values"].(map[string]any); ok && len(values) > 0 {
		if !h.applyValues(w, name, values) {
			return
		}
		h.writeExtensionAfterEdit(w, name, http.StatusOK, false)
		return
	}
	// A BATCH IS THE SWITCH ONLY, and it is one request rather than a loop of them.
	// `enabled` is a fact about each installation; every other field in this body
	// describes a template, and there is no such thing as setting one template's
	// command on five names. The shape is the one the delete routes already take —
	// comma-separated names, per-name results, one bad entry does not stop the rest —
	// because a panel that fans a batch out into N requests is a batch the server never
	// sees, N chances to half-succeed, and N frames for one press.
	if strings.Contains(name, ",") {
		h.batchSetEnabled(w, name, args)
		return
	}
	// THE ENABLE SWITCH DOES NOT NEED THE TEMPLATE TO LOAD. `enabled` is this
	// installation's answer and lives in state.toml; the template is the package's file
	// and may not even be readable by this build. Routing the switch through Load made
	// the one card that most needs parking — a package this build cannot read — the one
	// card whose switch answered 404.
	if on, only := enabledOnly(args); only {
		// A SWITCH IS NOT A WAY TO CREATE AN EXTENSION. `SetEnabled` writes
		// state.toml and makes the directory it needs, so without this an enable
		// aimed at a name that is not there left an extension directory holding
		// nothing but a state file — a package the panel would then list forever.
		if !h.Extensions.Store().Exists(name) {
			http.NotFound(w, r)
			return
		}
		if err := h.Extensions.Store().SetEnabled(name, on); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		h.writeExtensionAfterEdit(w, name, http.StatusOK, false)
		return
	}
	ext, err := h.Extensions.Store().Load(name)
	if err != nil {
		if missing, mErr := h.Extensions.Store().Missing(name); mErr == nil && len(missing) > 0 {
			http.Error(w, "extension still needs values for "+strings.Join(missing, ", "), http.StatusConflict)
			return
		}
		http.NotFound(w, r)
		return
	}
	before := extensions.DocMap(ext)
	if err := extensions.ApplyArgs(ext, args, true); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// A DIFFERENCE, NOT THE WHOLE STRUCT: an update must not delete the keys this build
	// does not model (extensions.SaveUpdate).
	if err := extensions.SaveUpdate(h.Extensions.Store(), ext, before); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	h.writeExtensionAfterEdit(w, name, http.StatusOK, false)
}

func (h *Handler) handleDeleteExtension(w http.ResponseWriter, r *http.Request) {
	if h.Extensions == nil {
		http.Error(w, "extensions are not configured", http.StatusServiceUnavailable)
		return
	}
	name := extensionName(r)
	if name == "" {
		http.Error(w, "name is required", http.StatusBadRequest)
		return
	}
	// Comma-separated batch (a,b,c), the shape the session and profile routes use:
	// every name is deleted independently, the answer is 200 with per-name results
	// instead of 204, and one bad entry does not stop the rest. A single name is
	// unchanged. Names cannot contain a comma (the store validates them), which is
	// what makes the split safe.
	if strings.Contains(name, ",") {
		results := make([]map[string]any, 0)
		for _, part := range splitBatch(name) {
			code, err := deleteOneExtension(h.Extensions.Store(), part)
			if err != nil {
				results = append(results, map[string]any{"id": part, "ok": false, "code": code, "error": err.Error()})
				continue
			}
			results = append(results, map[string]any{"id": part, "ok": true})
		}
		writeJSON(w, http.StatusOK, map[string]any{"results": results})
		return
	}
	if err := h.Extensions.Store().Delete(name); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// deleteOneExtension removes one template for the batch path, classifying the
// outcome so a name that is already gone counts as cleared (another tab got there
// first) rather than as a failure of this one.
func deleteOneExtension(store *extensions.Store, name string) (string, error) {
	if _, err := store.Load(name); err != nil {
		if errors.Is(err, extensions.ErrNotFound) {
			return "extension_not_found", err
		}
		return "operation_failed", err
	}
	if err := store.Delete(name); err != nil {
		return "operation_failed", err
	}
	return "", nil
}

// handleExportExtensions serves the panel's export: a TOML document holding the
// named templates, or every stored one when no names are given. A name that no
// longer resolves is skipped rather than failing the file, so a selection captured
// in a stale tab still downloads.
func (h *Handler) handleExportExtensions(w http.ResponseWriter, r *http.Request) {
	if h.Extensions == nil {
		http.Error(w, "extensions are not configured", http.StatusServiceUnavailable)
		return
	}
	var only []string
	if raw := r.URL.Query().Get("names"); raw != "" {
		only = splitBatch(raw)
	}
	data, err := h.Extensions.Store().ExportDocument(only)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/toml; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="termcp-extensions.toml"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// handleImportExtensions stores a whole document at once. Nothing is overwritten:
// a name that is taken comes back in `renamed` under the name it was given
// instead, and the panel tells the author which ones moved.
func (h *Handler) handleImportExtensions(w http.ResponseWriter, r *http.Request) {
	if h.Extensions == nil {
		http.Error(w, "extensions are not configured", http.StatusServiceUnavailable)
		return
	}
	// The limit is the document cap itself: a body that reaches it is refused by
	// the store rather than truncated here, so an author never imports a file that
	// was cut short mid-document.
	body, err := io.ReadAll(io.LimitReader(r.Body, extensions.MaxDocumentSize+1))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	result, err := h.Extensions.Store().ImportDocument(body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusCreated, result)
}

// handleRetryExtension is the human's nudge. It is the same call the agent's
// extension(action=retry) makes, so the two cannot drift apart in what they are
// allowed to do: the panel button and the tool are one reconciler entry point
// with two callers.
func (h *Handler) handleRetryExtension(w http.ResponseWriter, r *http.Request) {
	if h.Extensions == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "extensions are not configured"})
		return
	}
	name := r.PathValue("name")
	// Comma-separated batch, the same shape the delete and update routes take: one
	// request for the whole selection, per-name outcomes, and one refusal does not stop
	// the rest. A single name keeps its own answer below.
	if strings.Contains(name, ",") {
		results := make([]map[string]any, 0)
		for _, part := range splitBatch(name) {
			if err := h.Extensions.Retry(part); err != nil {
				results = append(results, map[string]any{"id": part, "ok": false, "error": err.Error()})
				continue
			}
			results = append(results, map[string]any{"id": part, "ok": true})
		}
		writeJSON(w, http.StatusOK, map[string]any{"results": results})
		return
	}
	if err := h.Extensions.Retry(name); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleStopExtension brings one extension down and keeps it down: a person
// pressed Stop.
//
// IT IS THE RUNTIME PAIR OF THE ENABLE SWITCH, and the two answer different
// questions. The switch is a file — "do I want this installed here" — and it covers
// every host and every later process. This is "not now": it closes what is running
// and tells the reconciler not to bring it back, and a restart forgets it. Without
// it, the only way to stop a resident extension was to park it in a file, which is
// a much bigger statement than "stop this process".
func (h *Handler) handleStopExtension(w http.ResponseWriter, r *http.Request) {
	if h.Extensions == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "extensions are not configured"})
		return
	}
	name := extensionName(r)
	if name == "" {
		http.Error(w, "name is required", http.StatusBadRequest)
		return
	}
	// Comma-separated batch, as on the retry and update routes.
	if strings.Contains(name, ",") {
		results := make([]map[string]any, 0)
		for _, part := range splitBatch(name) {
			closed, err := h.Extensions.StopNow(part)
			if err != nil {
				results = append(results, map[string]any{"id": part, "ok": false, "error": err.Error()})
				continue
			}
			results = append(results, map[string]any{"id": part, "ok": true, "closed": closed})
		}
		writeJSON(w, http.StatusOK, map[string]any{"results": results})
		return
	}
	closed, err := h.Extensions.StopNow(name)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "closed": closed})
}
