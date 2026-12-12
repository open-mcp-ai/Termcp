package extensions

import (
	"fmt"
	"strings"

	"github.com/open-mcp-ai/termcp/internal/sshconfig"
)

// SetTemplateTarget names the one host a template runs on, in the document itself.
//
// THE EDITOR COLLECTS A NAME, NOT A LINE. `target` is a top-level key with a string
// value, so writing it looks like string work — but the document in the box may have the
// key anywhere before its first table, spelled with any spacing, and a form that
// hand-spliced a line into it would be a second reader of the format. Here the line is
// replaced (or added) and the result is read back, the same way the forward tables are.
//
// A TEMPLATE THAT NAMES ITS HOSTS AS A LIST HAS NO SINGLE ONE TO SET. `[[targets]]`
// entries and a `targets` hole are the multi-host form; both are refused by name, because
// a field that silently did nothing would look like it had worked.
func SetTemplateTarget(doc, target string) (string, error) {
	target = strings.TrimSpace(target)
	if err := sshconfig.ValidateName(target); err != nil {
		return "", fmt.Errorf("target must be an ssh_config profile name or \"internal\": %w", err)
	}
	ext, err := Parse([]byte(doc))
	if err != nil {
		return "", err
	}
	if len(ext.Targets) > 0 {
		return "", fmt.Errorf("this template names its hosts with [[targets]] (%s): set them in the text, "+
			"since a single target cannot stand for several", templateHostList(ext))
	}

	// A HOST THAT IS A HOLE IS THE PACKAGE'S ANSWER, NOT THIS INSTALLATION'S: replacing
	// `target = "{{target}}"` with a name would quietly turn a template into one person's
	// copy, and the package would stop being installable anywhere else.
	if strings.Contains(ext.Target, "{{") {
		return "", fmt.Errorf("this template takes its host as a parameter (target = %q): fill the value in instead of "+
			"naming one here", ext.Target)
	}

	line := "target = " + tomlString(target)
	lines := strings.Split(doc, "\n")
	at := -1
	for i, l := range lines {
		trimmed := strings.TrimSpace(l)
		if isTableHeader(trimmed) {
			break // tables start here; a `target` under one is not this key
		}
		if key, _, ok := strings.Cut(trimmed, "="); ok && strings.TrimSpace(key) == "target" {
			at = i
			break
		}
	}
	out := ""
	switch {
	case at >= 0:
		lines[at] = line
		out = strings.Join(lines, "\n")
	case strings.TrimSpace(doc) == "":
		out = line + "\n"
	default:
		// No target yet: it is the first thing a reader looks for, so it goes on top,
		// ahead of whatever the document already opens with.
		out = line + "\n\n" + doc
	}
	back, err := Parse([]byte(out))
	if err != nil {
		return "", fmt.Errorf("the edited document does not read back: %w", err)
	}
	if back.Target != target {
		return "", fmt.Errorf("the edit did not take: the document reads back with target = %q", back.Target)
	}
	return out, nil
}

// templateHostList renders the hosts of a [[targets]] template for an error message.
func templateHostList(e *Extension) string {
	hosts := make([]string, 0, len(e.Targets))
	for _, t := range e.Targets {
		hosts = append(hosts, t.Host)
	}
	return strings.Join(hosts, ", ")
}

// tomlString writes a string value the way the format spells one.
func tomlString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\t':
			b.WriteString(`\t`)
		case '\r':
			b.WriteString(`\r`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// TemplateTarget names the host a document runs on, or "" for a template that declares
// its hosts as a list. The editor shows it as a field, so the answer is read from the
// document rather than restated in the page.
func TemplateTarget(doc string) (string, error) {
	ext, err := Parse([]byte(doc))
	if err != nil {
		return "", err
	}
	return ext.Target, nil
}
