package webui

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/open-mcp-ai/termcp/internal/extensions"
	"github.com/open-mcp-ai/termcp/internal/fsutil"
)

// writeTemplateBehindTheStore puts a template on disk without going through the
// store, which is how one arrives from an editor, a git pull or an scp: no event,
// no invalidation, nothing knows it exists.
func writeTemplateBehindTheStore(t *testing.T, h *Handler, name, body string) {
	t.Helper()
	dir, err := h.Extensions.Store().Dir(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestAFrameReusesWhatDidNotMove pins the point of the row cache: the second frame
// reads no template again, and the files it serves are the ones it read.
//
// IT ALSO PINS THE WIRING, because a cache nobody invalidates is a panel that lies:
// the write at the end goes through the store, the store's subscriber is the one
// registered by Register, and the frame after it must show the new description. A
// test that called invalidate() by hand would pass with the subscriber disconnected.
func TestAFrameReusesWhatDidNotMove(t *testing.T) {
	h := extensionTestHandler(t)
	h.Register(http.NewServeMux())
	writeTemplateBehindTheStore(t, h, "docs", "target = \"internal\"\nmode = \"pty\"\nenabled = false\ncommand = \"true\"\n")

	/* SETTLE FIRST. The first read of a template nobody has reconciled IS a reconcile
	   (StatusFor → askOnce → syncNamed), and the reconcile announces itself, so it
	   invalidates the row it just built — correctly. The cache reuse below is about the
	   frames after that, when the state has an answer and nothing is queued. */
	waitFor(t, func() bool {
		row := findExtension(h.extensionRows(), "docs")
		return row != nil && row.Status == extensions.StatusDisabled
	})

	/* THE FILES ARE NOW WRONG ON DISK, and the next frame must still serve what it
	   read — that IS the cache, and asserting it is the only way to know the frame
	   skipped the read rather than quietly re-reading. The write through the store at
	   the end is what makes it right again, and that is the other half. */
	writeTemplateBehindTheStore(t, h, "docs", "target = \"internal\"\nmode = \"pty\"\nenabled = false\ncommand = \"true\"\ndescription = \"behind the store\"\n")

	if row := findExtension(h.extensionRows(), "docs"); row.Description == "behind the store" {
		t.Fatal("the frame re-read the template: the cache is not being used")
	}

	ext, err := h.Extensions.Store().Load("docs")
	if err != nil {
		t.Fatal(err)
	}
	ext.Description = "through the store"
	if err := h.Extensions.Store().Save(ext); err != nil {
		t.Fatal(err)
	}
	if row := findExtension(h.extensionRows(), "docs"); row == nil || row.Description != "through the store" {
		t.Fatalf("a write through the store did not invalidate the cached template, got %+v", row)
	}
}

// TestAFrameStillNoticesWhatArrivedOnDisk pins that the cache did not cost the one
// thing the per-frame List buys: a template that appeared with no event is listed on
// the very next frame, and one that was deleted stops being listed.
//
// A CACHE KEYED ONLY ON WHAT THE RECONCILER SAID WOULD SERVE A STALE LIST FOREVER for
// a directory nobody told it about — which is the exact bug the first-read reconcile
// exists to close, one layer up.
func TestAFrameStillNoticesWhatArrivedOnDisk(t *testing.T) {
	h := extensionTestHandler(t)
	if rows := h.extensionRows(); len(rows) != 0 {
		t.Fatalf("a handler with no extensions listed %+v", rows)
	}

	writeTemplateBehindTheStore(t, h, "dropped", "target = \"internal\"\nmode = \"pty\"\nenabled = false\ncommand = \"true\"\n")
	if findExtension(h.extensionRows(), "dropped") == nil {
		t.Fatal("a template that appeared on disk is not listed by the next frame")
	}

	dir, err := h.Extensions.Store().Dir("dropped")
	if err != nil {
		t.Fatal(err)
	}
	// THE SAME RETRY THE PRODUCT USES, for the same reason: a frame reads these
	// files, and on Windows a read holds the handle against a delete until it
	// finishes (os.Open does not ask for FILE_SHARE_DELETE). The window is bounded
	// by that read, so removing without it is a test that fails when the machine is
	// busy — which is exactly where it failed, on the Windows CI leg.
	if err := fsutil.Retry(func() error { return os.Remove(filepath.Join(dir, "config.toml")) }); err != nil {
		t.Fatal(err)
	}
	if findExtension(h.extensionRows(), "dropped") != nil {
		t.Fatal("a template that was deleted is still listed")
	}
}

// TestAFrameReportsTheCurrentStatusNotTheCachedOne pins the half of the design that
// was deliberately NOT cached.
//
// Reading a status is where a dead channel is retired and a never-reconciled template
// is picked up (StatusFor → reapEnded/askOnce). A cached ROW would skip both, and the
// panel would show a shell that is gone as available for as long as nothing else
// happened to that extension. The state word moves here with no file change at all,
// and the frame that has the files cached must still report the new word.
func TestAFrameReportsTheCurrentStatusNotTheCachedOne(t *testing.T) {
	h := extensionTestHandler(t)
	writeTemplateBehindTheStore(t, h, "docs", "target = \"internal\"\nmode = \"pty\"\nenabled = false\ncommand = \"true\"\n")

	deadline := func() string {
		if row := findExtension(h.extensionRows(), "docs"); row != nil {
			return row.Status
		}
		return ""
	}

	// Settle: the reconciler has to reach the template and mark it disabled.
	waitFor(t, func() bool { return deadline() == extensions.StatusDisabled })

	// A ROW cache would still answer `disabled` forever, however long this waits: the
	// word lives in the reconciler's state, the files did not change, and nothing
	// invalidates the entry. Turning the switch on through the store changes the state
	// with the same template bytes, so only a fresh status read can show it.
	if err := h.Extensions.Store().SetEnabled("docs", true); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		got := deadline()
		return got != "" && got != extensions.StatusDisabled
	})
}

// waitFor polls until cond holds, with a deadline that bounds a FAILURE rather than
// the event: the poll returns on the first observation, so a loaded machine costs
// extra iterations and nothing else.
func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition never held")
}
