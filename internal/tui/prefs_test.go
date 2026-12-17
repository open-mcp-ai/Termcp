package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLangPrefsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	for _, choice := range []string{LangAuto, LangEN, LangZhHans, LangZhHant} {
		if err := saveLangChoice(dir, choice); err != nil {
			t.Fatalf("saveLangChoice(%q): %v", choice, err)
		}
		if got := loadLangChoice(dir); got != choice {
			t.Errorf("loadLangChoice after saving %q = %q", choice, got)
		}
	}
	// The file is the documented shape: {"lang":"..."}.
	b, err := os.ReadFile(filepath.Join(dir, prefsFileName))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"lang":"zh-Hant"`) {
		t.Errorf("tui.json is not the documented shape: %s", b)
	}
}

func TestLangPrefsMissingDoesNotCreate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data") // does not exist yet
	if got := loadLangChoice(dir); got != LangAuto {
		t.Errorf("missing prefs loaded as %q, want auto", got)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("reading the language preference created %s (err = %v)", dir, err)
	}
	// Saving creates the data dir on demand.
	if err := saveLangChoice(dir, LangEN); err != nil {
		t.Fatalf("saveLangChoice into a missing dir: %v", err)
	}
	if got := loadLangChoice(dir); got != LangEN {
		t.Errorf("loadLangChoice after creating the dir = %q, want en", got)
	}
}

func TestLangPrefsCorruptFallsBackToAuto(t *testing.T) {
	cases := map[string]string{
		"not json":         "{{{",
		"wrong type":       `{"lang":42}`,
		"unknown choice":   `{"lang":"klingon"}`,
		"empty":            ``,
		"missing field":    `{}`,
		"trailing garbage": `{"lang":"en"} oops`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, prefsFileName), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := loadLangChoice(dir); got != LangAuto {
				t.Errorf("corrupt prefs (%s) loaded as %q, want auto", name, got)
			}
		})
	}
}

func TestLangPrefsEmptyDataDirIsNoOp(t *testing.T) {
	if err := saveLangChoice("", LangEN); err != nil {
		t.Errorf("saveLangChoice with no data dir: %v", err)
	}
	if got := loadLangChoice(""); got != LangAuto {
		t.Errorf("loadLangChoice with no data dir = %q, want auto", got)
	}
}

func TestInitialLangChoicePrecedence(t *testing.T) {
	cases := []struct {
		name             string
		flag, env, store string
		want             string
	}{
		{"all empty", "", "", "", LangAuto},
		{"stored only", "", "", LangZhHant, LangZhHant},
		{"env beats stored", "", LangEN, LangZhHant, LangEN},
		{"flag beats env", LangZhHans, LangEN, LangZhHant, LangZhHans},
		{"flag auto still wins", LangAuto, LangEN, LangZhHant, LangAuto},
		{"unknown flag falls through", "klingon", LangEN, LangZhHant, LangEN},
		{"unknown env falls through", "", "klingon", LangZhHans, LangZhHans},
		{"unknown stored falls back to auto", "en", "", "klingon", LangEN},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := initialLangChoice(c.flag, c.env, c.store); got != c.want {
				t.Errorf("initialLangChoice(%q, %q, %q) = %q, want %q", c.flag, c.env, c.store, got, c.want)
			}
		})
	}
}
