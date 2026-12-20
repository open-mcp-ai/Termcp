package tui

import (
	"regexp"
	"strconv"
	"strings"
)

// The client's languages. LangAuto is a choice rather than a language: it
// resolves through the system locale, and falls back to English when the
// locale names nothing this catalog carries.
const (
	LangAuto   = "auto"
	LangEN     = "en"
	LangZhHans = "zh-Hans"
	LangZhHant = "zh-Hant"

	// EnvLang names the environment variable that picks the initial language
	// when --lang is not given. It sits below the flag and above the choice
	// F12 remembers (see Run).
	EnvLang = "TERMCP_LANG"
)

// langChoices is the F12 cycle order.
var langChoices = []string{LangAuto, LangEN, LangZhHans, LangZhHant}

// normalizeLangChoice folds a user-supplied language name into one of the four
// choices. Case, surrounding space and the hyphen/underscore spellings of the
// Chinese tags are accepted; anything else returns "".
func normalizeLangChoice(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "auto":
		return LangAuto
	case "en":
		return LangEN
	case "zh-hans", "zh_hans", "zh-cn", "zh_cn", "zh-sg", "zh_sg":
		return LangZhHans
	case "zh-hant", "zh_hant", "zh-tw", "zh_tw", "zh-hk", "zh_hk", "zh-mo", "zh_mo":
		return LangZhHant
	}
	return ""
}

// ValidLangChoice reports whether s names one of the four choices. The CLI
// uses it to reject a --lang typo instead of silently falling back to auto.
func ValidLangChoice(s string) bool {
	return s != "" && normalizeLangChoice(s) != ""
}

// isConcreteLang reports whether choice names a catalog rather than "auto".
func isConcreteLang(choice string) bool {
	return choice == LangEN || choice == LangZhHans || choice == LangZhHant
}

// resolveLang turns a stored choice into a concrete catalog language. A
// concrete choice wins; "auto", empty or unknown resolve through the system
// locale and fall back to English.
func resolveLang(choice string) string {
	if c := normalizeLangChoice(choice); isConcreteLang(c) {
		return c
	}
	return langFromLocale(systemLocale())
}

// langFromLocale maps a POSIX locale (zh_CN.UTF-8, zh_TW.Big5@euro) or a BCP 47
// tag (zh-CN, zh-TW, en-US) to a catalog language. Taiwan, Hong Kong, Macau and
// zh-Hant tags are Traditional Chinese; any other zh tag is Simplified; en tags
// are English; everything else, including an empty tag, is English.
func langFromLocale(locale string) string {
	s := strings.TrimSpace(locale)
	if i := strings.IndexAny(s, ".@"); i >= 0 {
		s = s[:i]
	}
	s = strings.ToLower(strings.ReplaceAll(s, "_", "-"))
	switch {
	case s == "zh-tw" || s == "zh-hk" || s == "zh-mo" || strings.HasPrefix(s, "zh-hant"):
		return LangZhHant
	case strings.HasPrefix(s, "zh"):
		return LangZhHans
	case strings.HasPrefix(s, "en"):
		return LangEN
	}
	return LangEN
}

// catalogFor returns the table for a concrete language. Unknown languages read
// the English table, which is the authoritative one.
func catalogFor(lang string) map[string]string {
	switch lang {
	case LangZhHans:
		return catalogZhHans
	case LangZhHant:
		return catalogZhHant
	default:
		return catalogEN
	}
}

// T looks key up for lang, falling back to English and then to the key itself
// (so a missing translation shows as the key rather than as a blank), and
// substitutes {name} placeholders from params. A placeholder with no matching
// param is left verbatim, as in the Web UI's i18nInterpolate.
func T(lang, key string, params map[string]string) string {
	if s, ok := catalogFor(lang)[key]; ok {
		return interpolate(s, params)
	}
	if s, ok := catalogEN[key]; ok {
		return interpolate(s, params)
	}
	return key
}

// TCount picks oneKey when count is 1 and otherKey otherwise, with {count}
// bound to the number. It is for the few entries English actually inflects.
func TCount(lang, oneKey, otherKey string, count int, params map[string]string) string {
	key := otherKey
	if count == 1 {
		key = oneKey
	}
	p := map[string]string{"count": strconv.Itoa(count)}
	for k, v := range params {
		p[k] = v
	}
	return T(lang, key, p)
}

var placeholderRe = regexp.MustCompile(`\{(\w+)\}`)

// interpolate replaces {name} with params[name]; unknown placeholders stay.
func interpolate(s string, params map[string]string) string {
	if len(params) == 0 || !strings.Contains(s, "{") {
		return s
	}
	return placeholderRe.ReplaceAllStringFunc(s, func(m string) string {
		name := m[1 : len(m)-1]
		if v, ok := params[name]; ok {
			return v
		}
		return m
	})
}

// langLabel is the name F12's toast shows for a choice: each language in its
// own script (ENG / 简中 / 繁中), and "auto" in the resolved language
// (Auto / 自动 / 自動), matching the Web UI's picker.
func langLabel(lang, choice string) string {
	switch choice {
	case LangEN:
		return T(lang, "tui.lang.en", nil)
	case LangZhHans:
		return T(lang, "tui.lang.zhHans", nil)
	case LangZhHant:
		return T(lang, "tui.lang.zhHant", nil)
	}
	return T(lang, "lang.auto", nil)
}

// nextLangChoice walks the F12 cycle auto -> en -> zh-Hans -> zh-Hant -> auto.
func nextLangChoice(choice string) string {
	c := normalizeLangChoice(choice)
	for i, v := range langChoices {
		if v == c {
			return langChoices[(i+1)%len(langChoices)]
		}
	}
	return LangAuto
}
