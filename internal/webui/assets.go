package webui

import (
	"io/fs"
	"os"
	"sync/atomic"
)

// dirPair is the operator-supplied override directories, as one immutable value so
// a reader takes them in one atomic load instead of two (a reader that saw the new
// assets directory beside the old themes directory would serve a mix).
//
// TWO FIELDS, ONE STORE. The pair is read on every asset request and written once at
// startup, which is exactly the shape atomic.Pointer is for: no lock to hold, and no
// way to read half of the update.
type dirPair struct {
	assets string
	themes string
}

var dirs atomic.Pointer[dirPair]

// overrideDirs returns the current pair, empty when nothing was configured.
func overrideDirs() dirPair {
	if p := dirs.Load(); p != nil {
		return *p
	}
	return dirPair{}
}

// setOverrideDirs applies one change to the pair with a compare-and-swap, so two
// concurrent setters cannot lose each other's field.
func setOverrideDirs(apply func(*dirPair)) {
	for {
		cur := dirs.Load()
		next := dirPair{}
		if cur != nil {
			next = *cur
		}
		apply(&next)
		if dirs.CompareAndSwap(cur, &next) {
			return
		}
	}
}

// SetAssetsDir points the static asset surface at an external directory whose
// files take precedence over the copies embedded in the binary. A file missing
// from that directory — or the directory itself missing — is not an error: the
// embedded asset serves instead, so an empty or absent override changes nothing
// and never fails a request. Both the browser UI and the MCP document resources
// read through Assets(), so they always show the same bytes. Call before any
// consumer (HTTP server, MCP server) reads the FS.
func SetAssetsDir(dir string) {
	setOverrideDirs(func(p *dirPair) { p.assets = dir })
	// The ETag cache is keyed by path only; a new override directory serves
	// different bytes under the same paths, so the old hashes must not survive
	// the switch (tests repoint this freely).
	clearAssetETags()
}

// SetThemesDir configures application resources independently of the data dir.
// Only the path is captured; theme files and directory entries are read on demand.
func SetThemesDir(dir string) {
	setOverrideDirs(func(p *dirPair) { p.themes = dir })
	clearAssetETags()
}

// Assets returns the asset FS rooted at the assets directory. Besides the
// browser UI it holds the agent-facing document (api.md) that the
// static server publishes
// and that the MCP server registers as resources.
// Embedded reports whether this build carries the browser UI. A `no_webui`
// build carries only the agent documents, so a caller that would mount the UI
// routes can ask instead of checking a build tag of its own.
func Embedded() bool { return uiEmbedded }

func Assets() fs.FS {
	root, err := fs.Sub(embeddedAssets, "assets")
	if err != nil {
		panic("webui: embed assets: " + err.Error())
	}
	pair := overrideDirs()
	dir, themeDir := pair.assets, pair.themes
	var base fs.FS = root
	var external fs.FS
	if dir != "" {
		external = os.DirFS(dir)
		base = overrideFS{external: external, embedded: root}
	}
	var themes fs.FS
	if themeDir != "" {
		themes = os.DirFS(themeDir)
	}
	var fsys fs.FS = themeFS{base: base, externalAssets: external, externalThemes: themes, embedded: root}
	// The vendored browser terminal is served from its own package, not from the
	// asset tree: that is what lets the licence and the provenance sit beside the
	// bytes without shipping (see vendored.go and third_party/xterm/embed.go).
	// Outermost, so its two paths are answered here and everything else falls
	// through unchanged.
	if v := vendoredAssets(); v != nil {
		fsys = vendoredFS{base: fsys, vendored: v}
	}
	return fsys
}

// overrideFS composes an external directory with the embedded assets, file by
// file: a file that exists externally is served from there, everything else
// falls back to the embedded copy. Overrides are therefore selective — replacing
// one CSS file leaves the rest of the UI on the embedded version.
type overrideFS struct {
	external fs.FS
	embedded fs.FS
}

// Open refuses any name that could escape the override directory ("..", a
// leading slash, an absolute Windows path): every caller routes through here —
// including the HTTP server, which hands over the request path — so the guard
// sits at the single point of entry. os.DirFS applies its own second line of
// defence: on Windows it rejects ':' and absolute paths outright).
func (o overrideFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	// Any failure on the external copy — no such file, no such directory,
	// unreadable directory — means "not overridden". An override directory is an
	// operator convenience and must never break a page the embedded copy can
	// serve, so it cannot turn a 200 into a 404.
	if f, err := o.external.Open(name); err == nil {
		return f, nil
	}
	return o.embedded.Open(name)
}
