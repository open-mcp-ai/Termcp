package mcp

import "strings"

// helpVersion is `help version`: which build this instance is serving.
//
// IT IS NOT PROSE, SO IT IS NOT A TOPIC PAGE. Every other page answers a question about
// the grammar and is a constant; this one answers a question about THIS PROCESS, and a
// constant would be a lie the first time a binary is rebuilt. It exists because the
// alternative was `GET /api/version` — a second surface, one the caller was told about
// only in a table cell, for a value it needs the moment it reports a bug or matches a
// behaviour against a changelog.
//
// The placeholder is stated plainly: a build that carries no version is `dev`, which
// means "nobody injected one", not "this is a git checkout". A caller quoting `dev` in a
// bug report should know it identifies nothing.
func versionPage(version string) string {
	version = strings.TrimSpace(version)
	if version == "" {
		version = "dev"
	}
	var b strings.Builder
	b.WriteString("version — which build this instance is serving\n\n  termcp ")
	b.WriteString(version)
	b.WriteString("\n\n")
	b.WriteString(`The same string ` + "`termcp -version`" + ` prints and GET /api/version returns, so a
screenshot, a log line and this reply agree.

THERE IS NO ` + "`get version`" + `: ` + "`get`" + ` addresses nodes (a session, a host, an extension) and
the build is not one, so that call answers 404 session_not_found. This page is the
spelling.

WHY A CALLER ASKS. Two builds of the same directive can answer differently — a page that
appeared, a flag that changed meaning. Quoting the version with a surprise is what makes a
report actionable; without it the answer is "the interface said so", which no changelog can
confirm.

WHAT "dev" MEANS: the binary carries no version information — built from a source tree with
no release tag, or with -buildvcs=false. It is not a claim that this is a development
checkout, and it will not match any changelog entry.

ANY OTHER STRING IS THE BUILDER'S OWN LABEL: ` + "`-ldflags -X main.version=…`" + ` sets it, so a
name like ` + "`dogfood`" + ` is whatever the person who built this binary chose to call it. It
identifies the build to them, not a release to you — only a ` + "`vX.Y.Z`" + ` (or ` + "`vX.Y.Z-rc.N`" + `)
matching a changelog section names a published build.

A BUILD FROM AN UNTAGGED COMMIT LOOKS LIKE THIS: ` + "`v0.2.11-0.20261222040112-83c7aa3e9acc`" + ` — Go's
pseudo-version, built by ` + "`go build`" + ` inside the repository, where the middle number is
the commit's timestamp and the last is its hash. A ` + "`+dirty`" + ` suffix means the tree had
uncommitted changes, so the hash names the commit it started from and NOT the code that
ran. Neither is a release: nothing published carries either form.

The Web UI shows the same value in its header, and the daemon's own start line prints it.
`)
	return strings.TrimRight(b.String(), "\n")
}
