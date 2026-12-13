package extensions

import (
	"slices"
	"testing"
)

func TestExtensionTagsPersistence(t *testing.T) {
	store := NewStore(t.TempDir())
	ext := &Extension{Name: "reader", Target: "internal", Mode: "pipe", Command: "example"}
	if err := ApplyArgs(ext, map[string]any{"tags": []any{" OCR ", "", "ocr", "图像", "Σ", "ς"}}, false); err != nil {
		t.Fatal(err)
	}
	if err := SaveStruct(store, ext); err != nil {
		t.Fatal(err)
	}
	before := DocMap(ext)
	if err := ApplyArgs(ext, map[string]any{"description": "Read text"}, true); err != nil {
		t.Fatal(err)
	}
	if err := SaveUpdate(store, ext, before); err != nil {
		t.Fatal(err)
	}
	data, err := store.ExportDocument(nil)
	if err != nil {
		t.Fatal(err)
	}
	other := NewStore(t.TempDir())
	if _, err := other.ImportDocument(data); err != nil {
		t.Fatal(err)
	}
	loaded, err := other.Load("reader")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(loaded.Tags, []string{"OCR", "图像", "Σ"}) || loaded.Description != "Read text" {
		t.Fatalf("tags = %q, description = %q", loaded.Tags, loaded.Description)
	}
	before = DocMap(loaded)
	if err := ApplyArgs(loaded, map[string]any{"tags": []string{}}, true); err != nil {
		t.Fatal(err)
	}
	if err := SaveUpdate(other, loaded, before); err != nil {
		t.Fatal(err)
	}
	if cleared, err := other.Load("reader"); err != nil || len(cleared.Tags) != 0 {
		t.Fatalf("clearing tags failed: %v, %v", cleared, err)
	}
}

func TestExtensionTagsSnapshotDoesNotScheduleForwards(t *testing.T) {
	store := NewStore(t.TempDir())
	ext := &Extension{Name: "relay", Target: "internal", Tags: []string{"media"}, Forwards: []ForwardDecl{{DirectionKind: "dynamic", LocalPort: 1080}}}
	if err := store.Save(ext); err != nil {
		t.Fatal(err)
	}
	r := NewReconciler(store, nil, nil, nil, nil)
	r.SnapshotFor(ext.Name, ext)
	if len(r.syncs) != 0 {
		t.Fatal("metadata read scheduled reconciliation")
	}
	r.StatusFor(ext.Name, ext)
	if len(r.syncs) != 1 {
		t.Fatal("snapshot consumed the first discovery request")
	}
}
