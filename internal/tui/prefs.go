package tui

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/open-mcp-ai/termcp/internal/fsutil"
)

// prefsFileName is the per-user TUI preferences file under the data dir. It is
// written only when the user switches the language (F12): attaching to a
// running instance creates nothing locally.
const prefsFileName = "tui.json"

// prefs is the on-disk shape. It is deliberately tiny and additive: unknown
// fields are ignored on read and only lang is written.
type prefs struct {
	Lang string `json:"lang,omitempty"`
}

// loadLangChoice returns the remembered language choice, or LangAuto when the
// file is missing, unreadable, corrupt or names an unknown choice. Reading
// never creates the file or the directory.
func loadLangChoice(dataDir string) string {
	if dataDir == "" {
		return LangAuto
	}
	b, err := os.ReadFile(filepath.Join(dataDir, prefsFileName))
	if err != nil {
		return LangAuto
	}
	var p prefs
	if err := json.Unmarshal(b, &p); err != nil {
		return LangAuto
	}
	if c := normalizeLangChoice(p.Lang); c != "" {
		return c
	}
	return LangAuto
}

// saveLangChoice remembers choice in <dataDir>/tui.json, creating the data
// directory on demand and replacing the file atomically.
func saveLangChoice(dataDir, choice string) error {
	if dataDir == "" {
		return nil
	}
	c := normalizeLangChoice(choice)
	if c == "" {
		c = LangAuto
	}
	b, err := json.Marshal(prefs{Lang: c})
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(filepath.Join(dataDir, prefsFileName), b)
}

// initialLangChoice applies the startup precedence: --lang flag, then
// $TERMCP_LANG, then the remembered choice, then auto. Empty and unrecognised
// values are skipped rather than treated as a choice.
func initialLangChoice(flagValue, envValue, stored string) string {
	for _, v := range []string{flagValue, envValue, stored} {
		if c := normalizeLangChoice(v); v != "" && c != "" {
			return c
		}
	}
	return LangAuto
}
