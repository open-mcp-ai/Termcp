package extensions

import (
	"slices"
	"testing"
)

func TestExtensionTagsPersistence(t *testing.T) {
	store := NewStore(t.TempDir())
	ext := &Extension{Name: "reader", Target: "internal", Mode: "pipe", Command: "example"}
	if err := ApplyArgs(ext, map[string]any{
		"tags":     []any{" OCR ", "", "ocr", "图像", "Σ", "ς"},
		"keywords": []any{" ocr ", " ", "OCR", "识别", "ς", "Σ"},
	}, false); err != nil {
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
	wantKeywords := []string{"ocr", "识别", "ς"}
	if !slices.Equal(loaded.Keywords, wantKeywords) {
		t.Fatalf("keywords after import = %q, want %q", loaded.Keywords, wantKeywords)
	}
	before = DocMap(loaded)
	if err := ApplyArgs(loaded, map[string]any{"tags": []string{}}, true); err != nil {
		t.Fatal(err)
	}
	if err := SaveUpdate(other, loaded, before); err != nil {
		t.Fatal(err)
	}
	if cleared, err := other.Load("reader"); err != nil || len(cleared.Tags) != 0 || !slices.Equal(cleared.Keywords, wantKeywords) {
		t.Fatalf("clearing tags failed: %v, %v", cleared, err)
	}
}

func TestExtensionKeywordsPatch(t *testing.T) {
	store := NewStore(t.TempDir())
	ext := &Extension{Name: "reader", Target: "internal", Mode: "pipe", Command: "example", Tags: []string{"OCR"}}
	if err := SaveStruct(store, ext); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		input any
		want  []string
	}{
		{[]string{" scan ", "SCAN", "ocr"}, []string{"scan", "ocr"}},
		{[]any{"识别"}, []string{"识别"}},
		{[]any{}, nil},
	} {
		before := DocMap(ext)
		if err := ApplyArgs(ext, map[string]any{"keywords": tc.input}, true); err != nil {
			t.Fatal(err)
		}
		if err := SaveUpdate(store, ext, before); err != nil {
			t.Fatal(err)
		}
		loaded, err := store.Load(ext.Name)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(loaded.Keywords, tc.want) || !slices.Equal(loaded.Tags, []string{"OCR"}) {
			t.Fatalf("patch %v: keywords = %q, tags = %q", tc.input, loaded.Keywords, loaded.Tags)
		}
		ext = loaded
	}
	if err := ApplyArgs(ext, map[string]any{"keywords": []any{1}}, true); err == nil {
		t.Fatal("accepted a non-string keyword")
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
