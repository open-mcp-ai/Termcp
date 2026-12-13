package extensions

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/BurntSushi/toml"

	"github.com/open-mcp-ai/termcp/internal/fsutil"
	"github.com/open-mcp-ai/termcp/internal/sshconfig"
)

// ErrNotFound reports that no extension carries the name a caller asked for.
// Callers branch on it with errors.Is rather than matching a message.
var ErrNotFound = errors.New("extension not found")

// ErrDisabled is what a caller gets when it asks to use an extension this installation has
// turned off.
//
// IT IS AN ERROR AND NOT A STATUS because the caller's next move is not "poll", it is "ask a
// person": the answer is a file that survives a restart, and no amount of waiting changes
// it. The text therefore names the one door a human actually has (the WebUI panel) and where
// the answer is kept, rather than the mechanism — a model that is told "disabled" without
// being told what to say spends the turn guessing.
var ErrDisabled = errors.New("this extension is DISABLED (this installation turned it off), so nothing is " +
	"running and nothing will start on demand. ENABLING IT IS A PERSON'S ACTION, not something a call can do: " +
	"the answer is kept outside the package, so it survives an upgrade. Ask the operator to enable it — the " +
	"Extensions panel in the WebUI, which writes ext:<name>/state.toml — and `ls ext` will show it as " +
	"available afterwards. Use a different extension meanwhile.")

// ErrExists reports a name collision, so a batch caller can present it as a
// per-name outcome without re-reading the store.
var ErrExists = errors.New("extension already exists")

// Store persists extensions as a directory per name holding two files: the
// template, and the values this installation filled into its holes.
//
// TWO FILES, AND NEITHER NAME IS A CALLER'S CONCERN. A template is edited as a
// document; a value is set by name. Which file either lands in is storage, and the
// only reason the split exists is that one of them is replaced when the extension is
// upgraded and the other must survive that.
type Store struct {
	// OnDelete is set at startup and runs after successful removal.
	OnDelete func(string)
	dataDir  string

	// onChange holds the subscribers, in the order they arrived, and it is a LIST
	// because a write is now interesting to two readers for two reasons: the runtime
	// has to reconcile the template, and anything that cached what it read has to stop
	// serving it. One slot would have made the second subscriber silently replace the
	// first, which is the kind of failure that shows up as "the panel is stale" months
	// later. Calls happen OUTSIDE any lock — a subscriber does work.
	//
	// IT IS AN IMMUTABLE SNAPSHOT BEHIND AN ATOMIC POINTER: registration copies the
	// slice and swaps it in, notification loads and calls. A reader never sees a
	// half-built list, and no lock is needed to say so.
	subs atomic.Pointer[[]func(name string)]

	// written counts the writes that reached each name, and it is what a subscriber
	// that caches what it read can tell "did this move" by.
	//
	// WHY A COUNT AND NOT THE NOTIFICATION. notifyChange is the reconciler's signal:
	// it says "this template may need work", and a write that leaves the runtime
	// exactly as it was is deliberately not news there (Sync only announces a status
	// it actually changed). But the template's TEXT changed, and the panel renders
	// that text — so a caller that cached the parsed file would keep showing the old
	// description while the store held the new one, and nothing would ever say
	// otherwise. Counting here is the cheap half: a map of uint64 under one short
	// lock, read once per frame per name, and no syscall.
	written sync.Map // name string -> *atomic.Uint64
}

// AddOnChange registers a callback fired after a template changes, naming it.
//
// THE NAME IS THE POINT. Without it the only thing a subscriber can do is list the
// whole store and compare it against what it holds — a walk, in other words, with a
// diff in place of a clock. With it, the write says which template moved, and the
// runtime does exactly that template.
func (s *Store) AddOnChange(fn func(name string)) {
	if fn == nil {
		return
	}
	// Copy-on-write: the swap is the only mutation, so a notification already
	// iterating the previous slice keeps a complete one.
	for {
		old := s.subs.Load()
		next := make([]func(string), 0, 1)
		if old != nil {
			next = append(next, (*old)...)
		}
		next = append(next, fn)
		if s.subs.CompareAndSwap(old, &next) {
			return
		}
	}
}

func (s *Store) notifyChange(name string) {
	if name != "" {
		v, _ := s.written.LoadOrStore(name, new(atomic.Uint64))
		v.(*atomic.Uint64).Add(1)
	}
	subs := s.subs.Load()
	if subs == nil {
		return
	}
	for _, fn := range *subs {
		fn(name)
	}
}

// WriteCount reports how many writes have reached this name since the process
// started. It is the only way to ask "has this template changed" without reading it,
// and it is what the WebUI's panel compares a cached row against.
//
// A NAME WITH NO COUNT HAS NO COUNT OF ZERO, which is the right answer for a
// template nobody has written: the caller's cache is empty too.
func (s *Store) WriteCount(name string) uint64 {
	if v, ok := s.written.Load(name); ok {
		return v.(*atomic.Uint64).Load()
	}
	return 0
}

// NewStore returns a Store rooted at dataDir, made absolute when that succeeds.
func NewStore(dataDir string) *Store {
	d := filepath.Clean(strings.TrimSpace(dataDir))
	if d == "" {
		d = "."
	}
	if abs, err := filepath.Abs(d); err == nil {
		d = abs
	}
	return &Store{dataDir: d}
}

func (s *Store) root() string {
	return filepath.Join(s.dataDir, "extensions")
}

func (s *Store) dir(name string) (string, error) {
	if err := sshconfig.ValidateName(name); err != nil {
		return "", err
	}
	return filepath.Join(s.root(), name), nil
}

func (s *Store) configPath(name string) (string, error) {
	dir, err := s.dir(name)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.toml"), nil
}

func (s *Store) localPath(name string) (string, error) {
	dir, err := s.dir(name)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, LocalFileName), nil
}

// DirPrint summarizes the FILES BESIDE config.toml: every entry's name, byte size and
// modification time in one comparable string.
//
// THE TEMPLATE IS NOT THE PROGRAM. config.toml says which command to run; the files next to
// it are what that command reads, and none of them is named in the document. While only the
// document was compared, "the document did not move" and "nothing changed" were the same
// sentence: an extension kept running the script it was started from, and no line could say
// otherwise — the one case `apply ext` exists for and could not reach.
//
// ONE LEVEL, NOT A TREE, and mtime rather than a hash. The directory is termcp's own and
// holds a handful of files; a recursive walk would pay for a node_modules somebody dropped
// there and still miss /srv/app.py, which is a path no rule of ours can cover. mtime is
// cheap and the direction of error is safe: a `touch` costs one rebuild, a missed rewrite
// costs the whole defect.
//
// IT IS CONSULTED BY THE WALK, NOT BY EVERY READ. Status answers `pending_change` from the
// document alone, because that question is asked once per row per frame and a ReadDir there
// is a cost every panel repaint would pay (issue #152). The walk asks once per pass.
func (s *Store) DirPrint(name string) string {
	dir, err := s.dir(name)
	if err != nil {
		return ""
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	var b strings.Builder
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			continue
		}
		fmt.Fprintf(&b, "%s:%d:%d,", entry.Name(), info.Size(), info.ModTime().UnixNano())
	}
	return b.String()
}

// Exists reports whether a template is stored under name.
//
// ONE STAT, and that is the point: the alternative callers reached for was
// `List()` — a ReadDir plus a Stat per entry — which turns "is this one configured"
// into a whole-directory scan. Asking that question once per extension made the
// listing O(n²) in filesystem calls (issue #152: 80 templates is 6480 stats), which
// is milliseconds on a warm Linux box and seconds on a Windows machine where every
// stat can be inspected first.
//
// An unusable name (one the reader would reject) is not a stored template.
func (s *Store) Exists(name string) bool {
	p, err := s.configPath(name)
	if err != nil {
		return false
	}
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// Load builds one extension: the template, filled with this installation's values,
// validated.
//
// A TEMPLATE WHOSE HOLES ARE NOT ALL FILLED DOES NOT LOAD, and the error names the
// holes. That is the honest answer — the extension is not configured yet — and it is
// what lets the reconciler report "still needs a value for {{targets}}" instead of
// starting something that cannot work.
func (s *Store) Load(name string) (*Extension, error) {
	template, values, err := s.read(name)
	if err != nil {
		return nil, err
	}
	return s.build(name, template, values)
}

// LoadWithHoles is Load plus the holes the template asks this installation for.
//
// IT EXISTS BECAUSE THE LISTING READ EVERY EXTENSION THREE TIMES. Status() loads the
// extension, the panel's summary loads it again for the counts, and Holes() reads the
// same two files a third time — so one frame over 150 templates opened 450 file
// pairs and re-parsed 150 documents twice over, for one list. Measured at 76ms per
// frame per open tab, on a box where the same list costs 8ms when each file is read
// once.
//
// The two answers are the same read: Holes is computed from the template and the
// values, which is exactly what Load starts from. So the pair is returned together and
// the caller that wants both pays once.
func (s *Store) LoadWithHoles(name string) (*Extension, []Hole, error) {
	template, values, err := s.read(name)
	if err != nil {
		return nil, nil, err
	}
	// THE HOLES ARE COMPUTED FIRST, and from the raw bytes: a template with an unfilled
	// hole does not load at all (build says so and names them), so asking the built
	// extension would answer "no holes" precisely when the answer matters most.
	holes, hErr := HolesFor(template, values)
	if hErr != nil {
		holes = nil
	}
	e, err := s.build(name, template, values)
	if err != nil {
		return nil, holes, err
	}
	return e, holes, nil
}

// read fetches the two files that make one extension: the package's template and this
// installation's values.
func (s *Store) read(name string) ([]byte, map[string]any, error) {
	template, err := s.Template(name)
	if err != nil {
		return nil, nil, err
	}
	values, err := s.Values(name)
	if err != nil {
		return nil, nil, err
	}
	return template, values, nil
}

// build turns a template and its values into the extension every caller reads.
func (s *Store) build(name string, template []byte, values map[string]any) (*Extension, error) {
	rendered, err := Render(template, values)
	if err != nil {
		return nil, fmt.Errorf("extension %q: %w", name, err)
	}
	e, err := Parse(rendered)
	if err != nil {
		return nil, err
	}
	e.Name = name
	e.Normalize()
	// AN ABSENT allow GETS THE SET ITS SHAPE NEEDS, here as well as on the field path.
	// This is the document path — the one every writer uses now — and leaving it out is
	// what made a config.toml that says nothing about `allow` grant the extension
	// everything its session could do, while the same absence through the tool's field
	// path produced a narrow list. `allow = []` is untouched: an explicit empty list is
	// somebody saying "none", and it is non-nil precisely so this line can tell.
	if e.Allow == nil {
		e.Allow = DerivedAllow(e)
	}
	// THIS INSTALLATION'S ANSWER WINS OVER THE PACKAGE'S DEFAULT, applied here so every
	// reader of IsEnabled — the reconciler, the listing, the refusals — sees one value.
	// The template may say `enabled = false` as its author's opinion about a fresh
	// install; a person turning it on for this machine is a different statement, and it
	// lives in state.toml so that a package upgrade cannot take it away.
	if st, stErr := s.State(name); stErr == nil {
		if st.Enabled != nil {
			e.Enabled = st.Enabled
		}
	}
	if err := e.Validate(); err != nil {
		// A template that no longer validates is reported rather than silently
		// downgraded: the reconciler would otherwise keep failing to bring it
		// up with no indication of why.
		return nil, err
	}
	return e, nil
}

// Template returns the stored template document, holes and all.
//
// THIS IS WHAT AN AUTHOR EDITS. It is not the extension: it is the recipe the
// extension is made from, which is why a hole can stand where a value belongs.
func (s *Store) Template(name string) ([]byte, error) {
	p, err := s.configPath(name)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("extension %q %w", name, ErrNotFound)
		}
		return nil, err
	}
	if len(data) > MaxConfigSize {
		return nil, fmt.Errorf("extension %q template is too large (max %d bytes)", name, MaxConfigSize)
	}
	return data, nil
}

// Values returns this installation's values for a template's holes.
//
// AN ABSENT FILE IS AN EMPTY SET, not an error: a template with no holes needs no
// values, and one with holes reports them as missing when it is loaded. A file that
// does not parse IS an error — it is the only copy of what the user typed, so
// guessing at it is the one thing not to do.
func (s *Store) Values(name string) (map[string]any, error) {
	p, err := s.localPath(name)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]any{}, nil
		}
		return nil, err
	}
	var values map[string]any
	if err := toml.Unmarshal(data, &values); err != nil {
		return nil, fmt.Errorf("extension %q values: %w", name, err)
	}
	if values == nil {
		values = map[string]any{}
	}
	return values, nil
}

// Holes returns what a template asks its installation for, with what is already
// filled. It is the answer to "what is missing" for both the panel and an agent.
func (s *Store) Holes(name string) ([]Hole, error) {
	template, err := s.Template(name)
	if err != nil {
		return nil, err
	}
	values, err := s.Values(name)
	if err != nil {
		return nil, err
	}
	return HolesFor(template, values)
}

// Missing reports the holes this installation has not filled.
func (s *Store) Missing(name string) ([]string, error) {
	template, err := s.Template(name)
	if err != nil {
		return nil, err
	}
	values, err := s.Values(name)
	if err != nil {
		return nil, err
	}
	return MissingOf(template, values)
}

// SaveTemplate stores a template document and announces the extension.
//
// VERBATIM IS THE POINT. A template carries holes, comments and formatting the
// author chose; re-marshalling it from a struct would delete the holes — they are
// not fields — and with them every value the installation supplied. So the bytes go
// in as they arrived.
//
// A TEMPLATE IS ACCEPTED WHILE ITS HOLES ARE EMPTY. That is what installing a
// package means: the recipe arrives, the values come later. What is refused is a
// template that does not say what it wants — a hole with no [params] line, or one
// embedded in a longer string.
//
// THE VALUES ARE NEVER TOUCHED. Replacing a template must not discard the hosts this
// installation filled in; that is the whole reason the two files are separate.
func (s *Store) SaveTemplate(name string, data []byte) error {
	if _, _, err := TemplateOf(data); err != nil {
		return err
	}
	// A TEMPLATE DOES NOT NAME ITSELF: the directory is the name. An exported entry
	// carries one (so a document can be imported), and pasting that entry back as a
	// single template would store a key nothing reads under a name the caller did
	// not choose.
	var doc struct {
		Name string `toml:"name"`
	}
	if err := toml.Unmarshal(data, &doc); err != nil {
		return err
	}
	if got := strings.TrimSpace(doc.Name); got != "" && got != name {
		return fmt.Errorf("the document names %q, but this is being saved as %q", got, name)
	}
	p, err := s.configPath(name)
	if err != nil {
		return err
	}
	before, readErr := os.ReadFile(p)
	existed := readErr == nil
	if readErr != nil && !os.IsNotExist(readErr) {
		return readErr
	}
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return err
	}
	if err := fsutil.WriteFileAtomic(p, data); err != nil {
		return err
	}
	// A template that now renders into something invalid is rolled back. A template
	// whose holes are merely unfilled is kept: that is the installed-but-unset state,
	// and Load reports it by naming the holes.
	if _, err := s.Load(name); err != nil && !isMissingValues(err) {
		if existed {
			_ = fsutil.WriteFileAtomic(p, before)
		} else {
			_ = fsutil.Retry(func() error { return os.Remove(p) })
		}
		return err
	}
	s.notifyChange(name)
	return nil
}

// SetValues writes values for a template's holes, one call for one edit.
//
// IT MERGES, because that is what setting a value means: a caller that sets
// `command` is not also saying "forget the hosts". Clearing is explicit — a nil
// value removes the entry.
//
// THE VALUES ARE STORED EVEN WHEN THEY DO NOT RENDER YET. They are the user's input
// and the only copy of it; discarding a half-typed port because the extension cannot
// start would mean the panel deletes what someone was in the middle of writing. What
// is refused is applying them, and the refusal names the reason.
func (s *Store) SetValues(name string, set map[string]any) error {
	template, err := s.Template(name)
	if err != nil {
		return err
	}
	_, written, err := TemplateOf(template)
	if err != nil {
		return err
	}
	declared, _, err := TemplateOf(template)
	if err != nil {
		return err
	}
	for key := range set {
		if !containsString(written, key) {
			return fmt.Errorf("this extension has no value called %q: it asks for %s", key, holeWord(written))
		}
		if v := set[key]; v != nil {
			if err := checkParamValue(key, declared[key].Type, wholeNumbers(v)); err != nil {
				return err
			}
		}
	}
	values, err := s.Values(name)
	if err != nil {
		return err
	}
	for key, v := range set {
		if v == nil {
			delete(values, key)
			continue
		}
		values[key] = wholeNumbers(v)
	}
	return s.writeValues(name, values)
}

// SetAllValues replaces the whole value set. A create uses it: there is nothing to
// merge with yet, and a value left over from an earlier template would be a setting
// for a hole this template does not have.
func (s *Store) SetAllValues(name string, values map[string]any) error {
	template, err := s.Template(name)
	if err != nil {
		return err
	}
	_, written, err := TemplateOf(template)
	if err != nil {
		return err
	}
	declared, _, err := TemplateOf(template)
	if err != nil {
		return err
	}
	for key, value := range values {
		if !containsString(written, key) {
			return fmt.Errorf("this extension has no value called %q: it asks for %s", key, holeWord(written))
		}
		value = wholeNumbers(value)
		if err := checkParamValue(key, declared[key].Type, value); err != nil {
			return err
		}
		values[key] = value
	}
	return s.writeValues(name, values)
}

// NotApplied reports that a value set WAS STORED but does not yet produce a working
// extension. It is not a write failure: the caller's input is on disk, and what it
// needs is the reason it has not taken effect. Callers that treat it as a failure
// make a half-typed port look like a lost edit, which is why the two are told apart
// by type rather than by message.
type NotApplied struct{ Err error }

func (e *NotApplied) Error() string { return e.Err.Error() }
func (e *NotApplied) Unwrap() error { return e.Err }

// writeValues persists a value set, then reports whether the extension can be built
// from it. The file is written either way — see SetValues.
func (s *Store) writeValues(name string, values map[string]any) error {
	p, err := s.localPath(name)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return err
	}
	data, err := toml.Marshal(values)
	if err != nil {
		return fmt.Errorf("encoding values: %w", err)
	}
	if err := fsutil.WriteFileAtomic(p, data); err != nil {
		return err
	}
	s.notifyChange(name)
	// The values are stored either way; whether they complete the template is the
	// answer the caller asked for, and Load is where that question is settled.
	if _, err := s.Load(name); err != nil {
		return &NotApplied{Err: err}
	}
	return nil
}

// isMissingValues reports whether an error is only "holes are still empty", which is
// a state to store rather than a template to reject.
func isMissingValues(err error) bool {
	return err != nil && strings.Contains(err.Error(), "no value for {{")
}

// NameState reports whether a name is already stored and whether what is stored
// still loads. It is the one answer to "may this create proceed", and both
// authoring surfaces (the MCP extension tool and the WebUI's routes) ask it, so the
// two cannot drift into one of them overwriting what the other protects.
//
//	taken=false            the name is free — or unusable, which the save reports
//	taken=true, loadable=true   a live template holds it: a create is a conflict
//	taken=true, loadable=false  a stale file holds it: a create REPAIRS it
//
// The third case is the one worth naming. A template that no longer parses or
// validates makes Load fail, and the update path (which loads, then patches) cannot
// reach it either. If create refused it too, a broken extension would be fixable
// only by someone with shell access to the data directory. Overwriting it is
// therefore not an accident to prevent — it is the documented way out.
//
// AN INSTALLED-BUT-UNSET TEMPLATE COUNTS AS TAKEN AND NOT LOADABLE, which is the
// right answer for both callers: a create may replace it (it is not working yet),
// and an update still has to reach it through the template rather than through the
// rendered extension.
func (s *Store) NameState(name string) (taken, loadable bool) {
	if s.configPathErr(name) != nil {
		return false, false
	}
	if _, err := s.Template(name); err != nil {
		return false, false
	}
	_, err := s.Load(name)
	return true, err == nil
}

// configPathErr reports whether a name can be addressed at all. An unusable name is
// not "taken": the reader would reject it before touching the filesystem, and
// answering "already exists" for it sends the caller looking for a template to delete
// instead of fixing their name. Those names fall through to Validate.
func (s *Store) configPathErr(name string) error {
	_, err := s.configPath(name)
	return err
}

// List returns the sorted names of stored extensions.
func (s *Store) List() ([]string, error) {
	entries, err := os.ReadDir(s.root())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if st, err := os.Stat(filepath.Join(s.root(), e.Name(), "config.toml")); err == nil && !st.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names, nil
}

// Save writes an extension as a struct — the path for a NEW extension, where the
// struct IS the whole document because there was no document before it.
//
// AN EXISTING DOCUMENT IS NOT WRITTEN THIS WAY: it can carry what a struct cannot
// represent, and marshalling would delete it. Store.Patch is that path and carries the
// reasoning; the hole half of it is refused by the helper below.
func (s *Store) Save(e *Extension) error {
	e.Normalize()
	if err := e.Validate(); err != nil {
		return err
	}
	if existing, err := s.Template(e.Name); err == nil {
		if err := refuseHoledTemplate(e.Name, existing); err != nil {
			return err
		}
	}
	if err := s.save(e); err != nil {
		return err
	}
	// THE SWITCH GOES TO ITS OWN FILE, and it goes from HERE rather than from the
	// callers: Save is the one door every write passes through, so a path that
	// forgot to call the state writer would silently drop a person's answer.
	if err := s.saveNamedEnabled(e); err != nil {
		return err
	}
	// ANNOUNCED WITHOUT ANY LOCK HELD: the subscriber reads the template back through
	// this same store, and a callback under a lock is what this file must never do.
	s.notifyChange(e.Name)
	return nil
}

// saveNamedEnabled records the switch when THIS call chose it.
//
// IT IS SEPARATE FROM Save BECAUSE IT IS A DIFFERENT FILE. The template is the
// package's; the answer is this installation's; a write that carried both would put
// them back in one document, which is what state.toml exists to prevent.
func (s *Store) saveNamedEnabled(e *Extension) error {
	if !e.enabledNamed {
		return nil
	}
	return s.SetEnabled(e.Name, e.IsEnabled())
}

// refuseHoledTemplate is the one rule both struct-shaped writes share: a hole is a
// value THIS installation supplies, so a write that marshals a struct into the recipe
// would bake it in — and the next template update could not change it.
func refuseHoledTemplate(name string, document []byte) error {
	_, written, err := TemplateOf(document)
	if err != nil || len(written) == 0 {
		return nil
	}
	return fmt.Errorf("extension %q is a template with values (%s): edit it as a document and set its values",
		name, strings.Join(braceAll(written), ", "))
}

// Patch writes the keys a caller NAMED onto the document that is already there.
//
// THE DOCUMENT IS NOT THE STRUCT, and this is the third place that says so. Parse
// leaves an unknown top-level key alone on purpose ("the file may be one a newer
// termcp wrote, and 'this build is older than the file' must not be reported as 'the
// file is broken'"), and Save refuses a template with holes because a struct cannot
// represent one. A struct cannot represent an unknown key either — so a write that
// re-marshals the struct deletes what it cannot see, which is the same file saying one
// thing and the extension doing another.
//
// THE CHANGE IS A MAP, NOT A STRUCT, for the same reason: only the keys the caller's
// edit produced are touched, so nothing this build does not model is rewritten and no
// zero value it happens to hold is invented (rows = 0, a preset notes nobody asked
// for). A nil value means the caller cleared that key, which is how the document
// spells "remove this line".
//
// WHAT THIS COSTS: comments and key order, because the document is read into a map.
// They already went on the path this replaces, and a TOML writer that keeps them is a
// dependency decision rather than a line of code.
func (s *Store) Patch(name string, changed map[string]any) error {
	if len(changed) == 0 {
		return nil
	}
	p, err := s.configPath(name)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("extension %q %w", name, ErrNotFound)
		}
		return err
	}
	// THE SAME REFUSAL Save MAKES, for the same reason (refuseHoledTemplate).
	if err := refuseHoledTemplate(name, data); err != nil {
		return err
	}
	var doc map[string]any
	if err := toml.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("extension %q: %w", name, err)
	}
	if doc == nil {
		doc = map[string]any{}
	}
	for k, v := range changed {
		if v == nil {
			delete(doc, k)
			continue
		}
		doc[k] = v
	}
	out, err := toml.Marshal(doc)
	if err != nil {
		return fmt.Errorf("marshal extension: %w", err)
	}
	// THE FILE IS THE ONLY COPY, so the result is parsed before it replaces it: a
	// value the encoder accepted and the decoder does not would leave an extension
	// that cannot be read at all.
	if _, err := Parse(out); err != nil {
		return fmt.Errorf("extension %q: this edit would not read back: %w", name, err)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return err
	}
	if err := fsutil.WriteFileAtomic(p, out); err != nil {
		return err
	}
	s.notifyChange(name)
	return nil
}

// save writes one validated plain template.
//
// NO LOCK: one extension is one directory and one file, and WriteFileAtomic makes the
// write whole through write-to-sibling + rename. Two saves of different extensions are
// therefore independent — which is the point: a store-wide lock serialised every
// template behind whichever disk happened to be busy.
func (s *Store) save(e *Extension) error {
	p, err := s.configPath(e.Name)
	if err != nil {
		return err
	}
	if err := e.Validate(); err != nil {
		return err
	}
	// THE SWITCH IS NOT MARSHALLED. A struct write reaches here only for a new
	// extension, and `enabled` in that file would be this installation's answer
	// written into the package's recipe — the exact coupling state.toml removes.
	// It is read back from config.toml for templates that already carry it.
	held := e.Enabled
	e.Enabled = nil
	data, err := toml.Marshal(e)
	e.Enabled = held
	if err != nil {
		return fmt.Errorf("marshal extension: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(p, data)
}

// Delete removes an extension and its directory. A missing one is not an error: the
// caller's intent — this name is gone — already holds.
func (s *Store) Delete(name string) error {
	p, err := s.configPath(name)
	if err != nil {
		return err
	}
	err = s.remove(p)
	if err != nil {
		return err
	}
	if s.OnDelete != nil {
		s.OnDelete(name)
	}
	s.notifyChange(name)
	return nil
}

// remove deletes one template's file and the directory that held it.
func (s *Store) remove(p string) error {
	if err := fsutil.Retry(func() error { return os.Remove(p) }); err != nil && !os.IsNotExist(err) {
		return err
	}
	// The values go with it. Leaving them behind would let a later extension of the
	// same name inherit a stranger's hosts — and a host list is the one thing here a
	// user cannot re-derive from the template.
	_ = fsutil.Retry(func() error { return os.Remove(filepath.Join(filepath.Dir(p), LocalFileName)) })
	// SO DOES THE SWITCH, and for the same reason: an extension re-installed under a
	// name that was parked before must come up, not inherit a stranger's "off".
	_ = fsutil.Retry(func() error { return os.Remove(filepath.Join(filepath.Dir(p), StateName)) })
	// Best effort: leftover empty dirs are harmless, but a directory holding an
	// unrelated file must not be swept away by a delete.
	_ = os.Remove(filepath.Dir(p))
	return nil
}

// holeWord names what a template asks for, for the error a wrong value name gets.
func holeWord(written []string) string {
	if len(written) == 0 {
		return "nothing (it has no holes)"
	}
	return strings.Join(braceAll(written), ", ")
}

// Unrecognised names the keys a template carries that this build does not decode.
//
// IT IS THE PARSER'S OWN ANSWER, not a second list. MetaData.Undecoded is what the
// decoder left on the table, so the answer cannot drift from the struct the way a
// hand-kept allowlist would — add a field and its key stops being reported without
// anyone editing this function.
//
// WHY IT IS WORTH A CALL: config.toml is a document, and a document may hold a table
// for another consumer (`[dsh]` and its plugin list, a field a newer termcp wrote). Those
// keys survive an edit, but a caller reading the file back had no way to tell them from
// fields that do something — so "my key is still there" and "my key is being used" looked
// identical.
//
// A KEY INSIDE [[targets]] IS NOT LISTED, because it is not tolerated: Parse refuses it by
// name (refuseUnknownTomlTargetKeys), so a template that loads has none.
func (s *Store) Unrecognised(name string) []string {
	data, err := s.Template(name)
	if err != nil {
		return nil
	}
	var e Extension
	md, err := toml.Decode(string(data), &e)
	if err != nil {
		return nil
	}
	keys := md.Undecoded()
	if len(keys) == 0 {
		return nil
	}
	// ONLY THE TOP OF A BRANCH IS NAMED. Undecoded reports every path it could not place,
	// so an unknown table arrives as itself AND as each key inside it — "my_own_notes,
	// my_own_notes.owner, my_own_notes.why" names one thing three times and buries the
	// next table in noise. A path whose parent is already listed adds nothing.
	out := make([]string, 0, len(keys))
	seen := make(map[string]bool, len(keys))
	for _, k := range keys {
		if coveredByPrefix(k, seen) {
			continue
		}
		seen[k.String()] = true
		out = append(out, k.String())
	}
	return out
}

// coveredByPrefix reports whether a shorter prefix of key is already listed: the walk
// climbs a path whose pieces are already joined, so it rebuilds them as it goes.
func coveredByPrefix(key toml.Key, seen map[string]bool) bool {
	prefix := ""
	for i, part := range key {
		if i > 0 {
			prefix += "."
		}
		prefix += part
		if i == len(key)-1 {
			return false
		}
		if seen[prefix] {
			return true
		}
	}
	return false
}

// Dir is the directory that holds one extension: its config.toml, its values file, and
// whatever the author keeps beside them.
//
// IT IS EXPORTED BECAUSE THE FILE VERBS NEED AN ADDRESS, not because a caller should build
// paths by hand. `read/write <session> file ext:<name>/notes.md` resolves here, so the
// directory a template lives in is reachable the same way every other file is — with the
// verbs that already exist for reading, listing (a directory target walks it) and editing
// one place in it.
//
// THE NAME IS VALIDATED, so a caller cannot use this to walk out of the extensions tree:
// `..` and separators are refused by ValidateName before the join.
func (s *Store) Dir(name string) (string, error) {
	return s.dir(strings.TrimSpace(name))
}
