package extensions

import (
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

// This file is the single authoring layer. Both callers that write an
// extension template — the MCP `extension` tool and the WebUI's own create/
// update routes — apply an author's arguments through ApplyArgs and save
// through the same Store, so a rule added here reaches both surfaces at once
// and neither can drift into accepting a template the other rejects.

// ApplyArgs writes the fields an author supplied onto a template and reports
// whether the arguments were usable. A key that is absent is left alone, so an
// update changes only what was sent; an empty array is meaningful and clears the
// field, because "no whitelisted tools" and "no restriction" are different
// templates.
//
// WHAT A CLEARED allow MEANS HERE: `toml:"allow,omitempty"` writes no key for an empty
// list, and a document with no allow key gets the narrow set its shape implies
// (DerivedAllow). So clearing the field through this path returns the extension to its
// shape's default rather than opening it. An explicit `allow = []` — the spelling for
// "nothing" — is preserved by the DOCUMENT path, which stores bytes as written; the field
// path cannot produce it, and does not pretend to.
//
// update distinguishes the two call shapes: a create starts from the conventional
// defaults and takes them for anything left out, while an update already has the
// stored template behind it and must not gain defaults the author did not ask for.
//
// A malformed value is refused rather than silently dropped. It used to fall back
// to "no change", which for an array field meant CLEARING it: `allow: [1,2]`
// parsed to an empty slice, and an empty whitelist is not "fewer tools" — it is
// the unrestricted default, so a typo widened the session instead of narrowing
// it. Refusing is the only reading a client sending the wrong type cannot be
// surprised by.
func ApplyArgs(ext *Extension, args map[string]any, update bool) error {
	if hasOpt(args, "target") {
		ext.Target = strings.TrimSpace(optString(args, "target", ""))
	}
	if hasOpt(args, "tags") {
		tags, err := optStringSlice(args, "tags")
		if err != nil {
			return err
		}
		ext.Tags = tags
	}
	if hasOpt(args, "keywords") {
		keywords, err := optStringSlice(args, "keywords")
		if err != nil {
			return err
		}
		ext.Keywords = keywords
	}
	if hasOpt(args, "description") {
		ext.Description = strings.TrimSpace(optString(args, "description", ""))
	}
	if hasOpt(args, "command") {
		ext.Command = strings.TrimSpace(optString(args, "command", ""))
	}
	if hasOpt(args, "mode") {
		ext.Mode = strings.TrimSpace(optString(args, "mode", ""))
	}
	if hasOpt(args, "args") {
		v, err := optStringSlice(args, "args")
		if err != nil {
			return err
		}
		ext.Args = v
	}
	if hasOpt(args, "url") {
		ext.URL = strings.TrimSpace(optString(args, "url", ""))
		// A URL template runs termcp's in-process relay instead of a program, and
		// Validate refuses the pair. Left in place, a command the caller never sent
		// collides with the URL they did and the create fails with "url and command
		// are alternatives" — a rule about what the author sent, broken by a value
		// nobody asked for. Clear only what the caller did not name, so an explicit
		// command/args still wins and still meets the same refusal.
		//
		// This also covers the other direction on update: a stored stdio template
		// edited into an endpoint drops the command it no longer runs.
		if ext.URL != "" {
			if !hasOpt(args, "command") {
				ext.Command = ""
			}
			if !hasOpt(args, "args") {
				ext.Args = nil
			}
		}
	}
	if hasOpt(args, "headers") {
		v, err := optStringMap(args, "headers")
		if err != nil {
			return err
		}
		ext.Headers = v
	}
	// --termcp-tool names the downstream tool that speaks TERM/1 (#274). Empty is
	// meaningful and not the same as absent on update: clearing it is how an
	// operator takes back a declaration that turned out to be wrong, so the field
	// follows the same present-but-empty rule as the rest.
	if hasOpt(args, "termcp_tool") {
		ext.TermcpTool = strings.TrimSpace(optString(args, "termcp_tool", ""))
	}
	if hasOpt(args, "allow") {
		v, err := optStringSlice(args, "allow")
		if err != nil {
			return err
		}
		ext.Allow = v
	}
	if hasOpt(args, "paths") {
		v, err := optStringSlice(args, "paths")
		if err != nil {
			return err
		}
		ext.Paths = v
	}
	if hasOpt(args, "notes") {
		ext.Notes = optString(args, "notes", "")
	}
	if hasOpt(args, "idle_timeout") {
		// THE ZERO VALUE IS "BACK TO THE DEFAULT", not "never": an empty string is
		// how an author says "I am no longer choosing", and the default is the
		// documented behaviour. "Never reap" is spelled `resident = true`, because a
		// numeric window whose zero means "forever" is a value standing in for a
		// decision (issue #227).
		ext.IdleTimeout = strings.TrimSpace(optString(args, "idle_timeout", ""))
	}
	if hasOpt(args, "resident") {
		if _, ok := args["resident"].(bool); !ok {
			return fmt.Errorf("resident must be true or false, got %v", args["resident"])
		}
		ext.Resident = optBool(args, "resident", false)
	}
	if hasOpt(args, "enabled") {
		if _, ok := args["enabled"].(bool); !ok {
			return fmt.Errorf("enabled must be true or false, got %v", args["enabled"])
		}
		// THE SWITCH IS NOT THE DOCUMENT'S. The value is applied in memory so the
		// rest of this call — the save, the reconciler — sees the new answer, and
		// SetEnabled marks it as chosen, which is what routes the write to state.toml
		// instead of into config.toml (Store.Save, SaveUpdate).
		ext.SetEnabled(optBool(args, "enabled", true))
	}
	if hasOpt(args, "rows") {
		ext.Rows = optInt(args, "rows", 0)
	}
	if hasOpt(args, "cols") {
		ext.Cols = optInt(args, "cols", 0)
	}
	if hasOpt(args, "forwards") {
		decls, err := ParseForwardDecls(args["forwards"])
		if err != nil {
			return err
		}
		ext.Forwards = decls
	}
	if hasOpt(args, "targets") {
		targets, err := ParseTargetDecls(args["targets"])
		if err != nil {
			return err
		}
		ext.Targets = targets
	}
	if !update {
		ApplyDefaults(ext)
	}
	// A STORED TEMPLATE THAT STILL CARRIES ITS KIND'S PRESET RECIPE, and has just
	// changed shape (stdio server → HTTP endpoint, or back), gets the recipe that
	// describes it now. Two things are deliberately untouched: an author's own text
	// (isPresetNotes is what tells the two apart) and a call that named `notes` at
	// all, including one that cleared it — "give me the default" and "leave it
	// empty" are different requests, and only the first is what an absent key means.
	//
	// CREATE NEEDS THIS TOO (#159 D1). The conventional defaults fill in the stdio
	// recipe before the URL is known, so a create that names an endpoint described a
	// program it does not run. ApplyDefaults asks isPresetNotes as well, and this
	// line covers the update path, where defaults are deliberately not re-merged.
	if update && !hasOpt(args, "notes") && strings.TrimSpace(ext.Notes) != "" && isPresetNotes(ext.Notes) {
		ext.Notes = PresetNotes(ext)
	}
	ext.Normalize()
	return nil
}

// SaveStruct validates and persists an extension as a struct. It is the CREATE path:
// a new extension has no document to preserve, so the struct IS the document.
//
// AN UPDATE GOES THROUGH SaveUpdate BELOW, because there IS a document — one that may
// carry holes (written by SaveTemplate plus SetValues) and keys this build does not
// model. Overwriting it with the struct deletes both.
func SaveStruct(store *Store, ext *Extension) error {
	if err := ext.Validate(); err != nil {
		return err
	}
	// Save carries the switch to state.toml itself, so there is no second write here.
	return store.Save(ext)
}

// DocMap renders an extension the way the document stores it, as a map, or nil when it
// cannot be rendered.
//
// IT IS A SNAPSHOT TO TAKE BEFORE THE CALLER'S ARGUMENTS ARE APPLIED. Normalize
// rewrites slices and maps in place, so keeping a copy of the struct and comparing
// afterwards would compare an object with itself; the map is decoded from the
// marshalled form, so nothing is shared.
//
// NIL IS NOT AN EMPTY DOCUMENT, and SaveUpdate refuses on it: a snapshot that failed
// would make every key look new, which is the whole-struct write this exists to
// replace.
func DocMap(e *Extension) map[string]any {
	data, err := toml.Marshal(e)
	if err != nil {
		return nil
	}
	var doc map[string]any
	if err := toml.Unmarshal(data, &doc); err != nil {
		return nil
	}
	// THE SWITCH IS NOT PART OF THE DOCUMENT any more, so a difference in it must not
	// reach the patch: SaveUpdate compares this snapshot with the extension as it now
	// stands, and `enabled` moving would otherwise be written into the package's file.
	// Dropping it here covers both sides at once — the snapshot and the "now" — so the
	// comparison never sees the key at all.
	delete(doc, "enabled")
	return doc
}

// SaveUpdate persists what an update ACTUALLY CHANGED: the difference between the
// document as it was loaded (before) and the extension as it now stands.
//
// WRITING THE WHOLE STRUCT INSTEAD IS THE BUG THIS REPLACES. It deleted every key this
// build does not model — `[dsh]`, a field a newer termcp wrote — and added every zero
// value the struct happened to hold: `rows = 0`, `cols = 0`, and a preset `notes`
// paragraph the author never wrote. All of it silently, on the one write an author
// reaches for most (a UI toggle).
//
// A DIFF IS ALSO MORE CORRECT ABOUT DERIVED CHANGES. `--url` on a stored stdio
// template drops the command it no longer runs (ApplyArgs), and that clear is not one
// of the keys the caller named — a "named keys only" write would leave `command`
// beside `url` and the extension would stop validating on the next load. A diff carries
// it because it is a real difference.
func SaveUpdate(store *Store, ext *Extension, before map[string]any) error {
	if err := ext.Validate(); err != nil {
		return err
	}
	if before == nil {
		// Refused rather than approximated: with no snapshot every key would look new
		// and this would write the whole struct, deleting what it cannot see.
		return fmt.Errorf("extension %q: the stored template could not be read back, so an edit cannot be written as a difference", ext.Name)
	}
	now := DocMap(ext)
	if now == nil {
		return fmt.Errorf("extension %q: encoding the edit failed", ext.Name)
	}
	changed := make(map[string]any, len(now))
	for k, v := range now {
		if old, ok := before[k]; !ok || !reflect.DeepEqual(old, v) {
			changed[k] = v
		}
	}
	// A KEY THAT LEFT THE DOCUMENT WAS CLEARED, and a nil in the patch is how the
	// store spells "remove this line" — an empty string would be a value.
	for k := range before {
		if _, ok := now[k]; !ok {
			changed[k] = nil
		}
	}
	if err := store.Patch(ext.Name, changed); err != nil {
		return err
	}
	return store.saveNamedEnabled(ext)
}

// targetEntryKeys is the whole vocabulary of a targets object, in the order the
// refusal below names it.
var targetEntryKeys = []string{"host", "target", "forwards", "forward"}

// ParseTargetDecls decodes a targets list: shorthand host strings ("node1") or
// full target objects ({ host: "node1", forwards: [...] }).
//
// A KEY AN ENTRY DOES NOT READ IS REFUSED (#332). It used to be ignored, so
// `targets: [{host: "a", command: "node"}]` saved as an entry with a host and
// nothing else: the template the author wrote was not the template stored, and
// the experiment they ran afterwards tested a shape they had not asked for. The
// same reading applies to forwards — a silently shortened list is a template the
// author did not write — and an entry is small enough to state in full.
func ParseTargetDecls(v any) ([]TargetDecl, error) {
	if v == nil {
		return nil, nil
	}
	arr, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("targets must be an array, got %T", v)
	}
	out := make([]TargetDecl, 0, len(arr))
	for i, item := range arr {
		switch m := item.(type) {
		case string:
			out = append(out, TargetDecl{Host: strings.TrimSpace(m)})
		case map[string]any:
			host, err := targetHost(i, m)
			if err != nil {
				return nil, err
			}
			if err := refuseUnknownTargetKeys(i, host, m); err != nil {
				return nil, err
			}
			var forwards []ForwardDecl
			if hasOpt(m, "forwards") {
				f, err := ParseForwardDecls(m["forwards"])
				if err != nil {
					return nil, fmt.Errorf("targets #%d (%s) forwards: %w", i+1, host, err)
				}
				forwards = f
			} else if hasOpt(m, "forward") {
				f, err := ParseForwardDecls(m["forward"])
				if err != nil {
					return nil, fmt.Errorf("targets #%d (%s) forwards: %w", i+1, host, err)
				}
				forwards = f
			}
			out = append(out, TargetDecl{Host: host, Forwards: forwards})
		default:
			return nil, fmt.Errorf("targets #%d must be a host string or an object with {host, forwards}, got %T", i+1, item)
		}
	}
	return out, nil
}

// targetHost reads the host off one targets object, accepting the `target`
// spelling as its alias. A value of the wrong type is refused instead of read as
// absent: `host: 5` and "no host at all" are different mistakes, and reporting
// only the second one sends the author looking for a missing key they did write.
func targetHost(i int, m map[string]any) (string, error) {
	for _, key := range []string{"host", "target"} {
		v, ok := m[key]
		if !ok {
			continue
		}
		s, ok := v.(string)
		if !ok {
			return "", fmt.Errorf("targets #%d %s must be a string, got %v", i+1, key, v)
		}
		// An empty host is not an answer, so the alias still gets its turn — the
		// precedence that existed before this check did.
		if strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s), nil
		}
	}
	return "", nil
}

// refuseUnknownTargetKeys names every key of a targets object that nothing reads.
//
// THE MESSAGE HAS TO SAY WHERE THE KEY BELONGS. The keys authors put here are
// overwhelmingly extension-level ones — command, args, mode, resident, allow —
// written inside the entry because that is where the host is; a refusal that only
// said "unknown key" would leave them guessing whether the field is spelled
// differently or unsupported. Naming the two keys an entry does take, and the
// fields that live outside the list, answers both. A key that is neither is then
// visibly a typo, and a wrong type is answered by targetHost instead, so the two
// failures never read the same.
func refuseUnknownTargetKeys(i int, host string, m map[string]any) error {
	var unknown []string
	for key := range m {
		if !slices.Contains(targetEntryKeys, key) {
			unknown = append(unknown, key)
		}
	}
	if len(unknown) == 0 {
		return nil
	}
	// Map order is not document order, and a message that reorders its own list
	// between two identical calls is one a reader cannot quote back.
	slices.Sort(unknown)
	quoted := make([]string, len(unknown))
	for j, key := range unknown {
		quoted[j] = strconv.Quote(key)
	}
	word := "key"
	if len(quoted) > 1 {
		word = "keys"
	}
	at := ""
	if host != "" {
		at = " (" + host + ")"
	}
	return fmt.Errorf("targets #%d%s has unknown %s: %s. A targets entry takes host (alias target) and forwards (alias forward); command, args, mode, url, resident, allow and paths belong on the extension, outside the list",
		i+1, at, word, strings.Join(quoted, ", "))
}

// ParseForwardDecls turns the JSON array an author sent into forward
// declarations. An item that is not an object is refused rather than dropped: a
// silently shortened list is a template the author did not write, and the next
// save would persist it as if they had.
func ParseForwardDecls(v any) ([]ForwardDecl, error) {
	if v == nil {
		return nil, nil
	}
	arr, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("forwards must be an array of objects, got %T", v)
	}
	out := make([]ForwardDecl, 0, len(arr))
	for i, item := range arr {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("forward #%d must be an object, got %T", i+1, item)
		}
		out = append(out, ForwardDecl{
			DirectionKind: optString(m, "kind", ""),
			BindHost:      optString(m, "bind_host", ""),
			LocalHost:     optString(m, "local_host", ""),
			LocalPort:     optInt(m, "local_port", 0),
			RemoteHost:    optString(m, "remote_host", ""),
			RemotePort:    optInt(m, "remote_port", 0),
			// VIA IS READ HERE FOR THE SAME REASON EVERY OTHER KEY IS, and it was the
			// one that would have been dropped: a tunnel declaration that carries a key
			// its reader ignores is a template the author did not write (issue #330,
			// and the rule #332 applied to targets).
			Via: optString(m, "via", ""),
		})
	}
	return out, nil
}

/* The option readers below are deliberately narrower than a general JSON getter:
   each one accepts only the type the field's author sends, and a value of the
   wrong type is refused by the field that reads it rather than coerced. A silent
   default on a capability field is a security decision made by a typo. */

func hasOpt(args map[string]any, key string) bool {
	_, ok := args[key]
	return ok
}

func optString(args map[string]any, key, def string) string {
	if v, ok := args[key]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return def
}

func optBool(args map[string]any, key string, def bool) bool {
	if v, ok := args[key]; ok {
		if b, ok := v.(bool); ok {
			return b
		}
	}
	return def
}

func optInt(args map[string]any, key string, def int) int {
	if v, ok := args[key]; ok {
		switch n := v.(type) {
		case float64:
			return int(n)
		case int:
			return n
		case int64:
			return int(n)
		}
	}
	return def
}

func optStringSlice(args map[string]any, key string) ([]string, error) {
	v, ok := args[key]
	if !ok {
		return nil, nil
	}
	switch arr := v.(type) {
	case []any:
		out := make([]string, 0, len(arr))
		for i, item := range arr {
			s, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("%s[%d] must be a string, got %v", key, i, item)
			}
			out = append(out, s)
		}
		return out, nil
	case []string:
		return append([]string(nil), arr...), nil
	default:
		return nil, fmt.Errorf("%s must be an array of strings, got %T", key, v)
	}
}

// optStringMap reads a header table. A non-string value is refused rather than
// stringified: a header is a credential or an identifier, and `600` becoming
// "600" is the kind of help that hides a typo.
func optStringMap(args map[string]any, key string) (map[string]string, error) {
	v, ok := args[key]
	if !ok {
		return nil, nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s must be an object of name/value pairs, got %T", key, v)
	}
	if len(m) == 0 {
		return nil, nil // an empty table clears the field, like an empty array
	}
	out := make(map[string]string, len(m))
	for name, item := range m {
		s, ok := item.(string)
		if !ok {
			return nil, fmt.Errorf("%s[%s] must be a string, got %v", key, name, item)
		}
		out[name] = s
	}
	return out, nil
}
