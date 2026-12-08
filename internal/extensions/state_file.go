package extensions

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"
	"github.com/open-mcp-ai/termcp/internal/fsutil"
)

// StateName is the file an extension's LOCAL state lives in, beside the two the
// extension is made of.
//
// THREE FILES, THREE OWNERS. `config.toml` is the package's recipe and is replaced
// wholesale when the package is upgraded — it is the file that gets committed to a
// repository and distributed. `config.local.toml` is this installation's answers to the
// recipe's holes. This one is what a PERSON decided about this installation: whether to
// run it, and nothing that the package could ever want to know.
//
// THE REASON IT IS ITS OWN FILE is `git`. An extension distributed as a repository has
// its `config.toml` under version control, and a local flag written into that file would
// be overwritten by the next `git pull` — or, worse, pushed back as a change to the
// package. Keeping the flag in a file the package never contains means a checkout stays
// clean, a pull never conflicts, and "enable this on my machine" never leaves the
// machine. `config.local.toml` would have served as well, but it is defined as one entry
// per hole: mixing a flag into it would make a values file that is not only values.
const StateName = "state.toml"

// localState is the whole of that file. It is a struct rather than a map so a key
// written by a newer build survives a save: only the fields this build knows are
// marshalled, and unknown ones are dropped with the file — which is why every field
// that exists here is one this build acts on.
type localState struct {
	// Enabled is *bool so an explicit false survives the round trip; absent means
	// "follow the package's default", which is what an installation that has never
	// touched the switch should do.
	Enabled *bool `toml:"enabled,omitempty"`
}

// statePath is where an extension's local state lives.
func (s *Store) statePath(name string) (string, error) {
	dir, err := s.dir(name)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, StateName), nil
}

// State returns this installation's decisions about an extension.
//
// AN ABSENT FILE IS THE ZERO STATE, not an error: every extension that was installed
// before this file existed has no decisions, and answering "not found" for it would turn
// "nothing chosen" into a failure. A file that does not parse IS an error, for the same
// reason the values file is: it is the only copy of what somebody decided.
func (s *Store) State(name string) (localState, error) {
	p, err := s.statePath(name)
	if err != nil {
		return localState{}, err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return localState{}, nil
		}
		return localState{}, err
	}
	if len(data) > MaxConfigSize {
		return localState{}, fmt.Errorf("extension %q state is too large (max %d bytes)", name, MaxConfigSize)
	}
	var st localState
	if err := toml.Unmarshal(data, &st); err != nil {
		return localState{}, fmt.Errorf("extension %q state: %w", name, err)
	}
	return st, nil
}

// SetEnabled records the answer to "run this here" in state.toml.
//
// THE TEMPLATE IS NOT TOUCHED. That is the whole point: `config.toml` belongs to
// whoever packaged the extension, and a local toggle that rewrote it would show up as a
// modification in their repository and be lost by their next update.
func (s *Store) SetEnabled(name string, enabled bool) error {
	st, err := s.State(name)
	if err != nil {
		return err
	}
	st.Enabled = &enabled
	return s.writeState(name, st)
}

// ClearEnabled removes this installation's answer, so the package's own `enabled` (or
// its absence, which means on) decides again.
func (s *Store) ClearEnabled(name string) error {
	st, err := s.State(name)
	if err != nil {
		return err
	}
	st.Enabled = nil
	return s.writeState(name, st)
}

// writeState replaces the file atomically and drops it when it says nothing, so an
// extension that has never been toggled leaves no file behind — a directory with three
// files where two say everything is a directory whose third one has to be explained.
func (s *Store) writeState(name string, st localState) error {
	p, err := s.statePath(name)
	if err != nil {
		return err
	}
	if st.Enabled == nil {
		if err := fsutil.Retry(func() error { return os.Remove(p) }); err != nil && !os.IsNotExist(err) {
			return err
		}
		s.notifyChange(name)
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return err
	}
	data, err := toml.Marshal(st)
	if err != nil {
		return fmt.Errorf("extension %q state: %w", name, err)
	}
	if err := fsutil.WriteFileAtomic(p, data); err != nil {
		return err
	}
	s.notifyChange(name)
	return nil
}

// enabledWithState applies the precedence rule, in one place so the reconciler and the
// reply cannot disagree: THIS INSTALLATION WINS, the package supplies the default.
//
// The package's `enabled` is the author's opinion about a fresh install — a debugging
// helper that ships parked, say. It is not a decision about this machine, so a local
// file overrides it in both directions: explicit true turns on what shipped off, and
// explicit false parks what shipped on.
func enabledWithState(ext *Extension, st localState) bool {
	if st.Enabled != nil {
		return *st.Enabled
	}
	return ext.IsEnabled()
}

// EnabledState answers "is this extension switched on here" WITHOUT requiring the
// template to load, which is the whole reason it exists.
//
// `enabled` is a fact about this machine, kept in state.toml, and it is the one thing
// a person must be able to change about a package this build cannot read: that is
// exactly the card they want to park. Asking the loaded extension was a dead end —
// Load fails on a template with no capability or no target, so the panel reported the
// switch as off whatever the files said, and the write that would have turned it off
// 404'd on the same Load.
//
// The precedence is enabledWithState's — this installation first, the package's own
// answer as the default — but the package's answer comes from a PARSE rather than a
// build: the failures that get here are in validation (no capability, no target, a
// [[targets]] entry with no host), and the field is readable anyway. A template that
// does not even parse, or that is not there, has said nothing, and saying nothing
// means on.
func (s *Store) EnabledState(name string) bool {
	if st := s.stateOf(name); st.Enabled != nil {
		return *st.Enabled
	}
	raw, err := s.Template(name)
	if err != nil {
		return true
	}
	ext, err := Parse(raw)
	if err != nil {
		return true
	}
	return ext.IsEnabled()
}

// stateOf is State with the error folded away for the callers that only need the answer:
// a broken state file must not take the whole listing down, and the extension's own
// status already reports what went wrong.
func (s *Store) stateOf(name string) localState {
	st, err := s.State(name)
	if err != nil {
		return localState{}
	}
	return st
}
