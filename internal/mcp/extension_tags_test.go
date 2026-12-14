package mcp

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/open-mcp-ai/termcp/internal/extensions"
	"github.com/open-mcp-ai/termcp/internal/message"
	"github.com/open-mcp-ai/termcp/internal/session"
	"github.com/open-mcp-ai/termcp/internal/sshconfig"
	"github.com/open-mcp-ai/termcp/internal/storage"
)

func TestExtensionTagsDiscovery(t *testing.T) {
	dir := t.TempDir()
	disk := storage.New(dir)
	messages := message.NewManager(disk)
	sessions := session.NewManager(messages, disk, nil)
	s := New(sessions, messages, sshconfig.NewStore(dir), nil, "test")
	store := extensions.NewStore(dir)
	for i := 0; i < 12; i++ {
		ext := &extensions.Extension{Name: fmt.Sprintf("item-%02d", i), Target: "internal", Command: "example", Mode: "pipe", Description: "scan"}
		if i > 0 {
			ext.Tags = []string{"media"}
		}
		if i == 11 {
			ext.Name = "z-last"
			ext.Description = "Scan." + strings.Repeat("图", 65)
			ext.Tags = []string{" media ", "OCR", "ocr", "", "图片"}
		}
		if err := store.Save(ext); err != nil {
			t.Fatal(err)
		}
	}
	s.SetExtensionReconciler(extensions.NewReconciler(store, sessions, messages, s.sshConfigs, nil))
	run := func(cmd string) string { return termText(t, s, map[string]any{"cmd": cmd}) }
	for _, q := range []string{"--tag oCr", "--search cr", "--search 图片", "--search LAST", "--tag MEDIA --search scan."} {
		if got := run("ls ext " + q); !strings.Contains(got, "Scan."+strings.Repeat("图", 55)+"… [media, OCR, 图片]") || strings.Contains(got, "item-") {
			t.Errorf("%s: %s", q, got)
		}
	}
	for _, q := range []string{"--tag oc", "--tag OCR --search item", "--search .* --tools"} {
		if got := run("ls ext " + q); !strings.Contains(got, "no matching extensions") {
			t.Errorf("%s: %s", q, got)
		}
	}
	for cmd, want := range map[string]string{"ls ext --tag media": "1 more not shown", "ls ext --tag media --all": "z-last", "ls ext --search ITEM-00": "item-00", "get ext z-last": "OCR", "help ls": "--search"} {
		if got := run(cmd); !strings.Contains(got, want) {
			t.Errorf("%s: %s", cmd, got)
		}
	}
	got := run("ls ext --tag media --search scan --json --tools")
	_, body, _ := strings.Cut(got, "\n\n")
	var doc struct {
		Extensions []struct {
			Name string
			Tags []string
		}
	}
	if err := json.Unmarshal([]byte(body), &doc); err != nil || len(doc.Extensions) != 11 || doc.Extensions[10].Name != "z-last" || len(doc.Extensions[10].Tags) != 3 {
		t.Fatalf("filtered JSON: %v %s", err, got)
	}
	for _, cmd := range []string{"ls host --tag media", "ls s1 ext --tag media", "ls s1 forward --search scan", "ls --search scan", "ls task --search scan", "ls ext --tag", "ls ext --search \"  \"", "ls ext --tag \"\""} {
		if got := run(cmd); !strings.Contains(got, "TERM/1 400") {
			t.Errorf("%s: %s", cmd, got)
		}
	}
	if len(sessions.ListAll()) != 0 {
		t.Error("discovery started a session")
	}
}

func TestExtensionSearchRanking(t *testing.T) {
	s := newExtensionTestServer(t)
	for _, ext := range []extensions.Extension{
		{Name: "scan"},
		{Name: "z-tag", Tags: []string{"Scan"}, Description: "read pdf"},
		{Name: "y-key", Keywords: []string{"SCAN", "hidden-alias"}},
		{Name: "x-scanner", Tags: []string{"scanning"}, Keywords: []string{"scanner"}, Description: "scan"},
		{Name: "a-tag-part", Tags: []string{"pdf", "rescan"}},
		{Name: "b-key-part", Keywords: []string{"reScan", "A.*[b]"}},
		{Name: "d-phrase", Description: "a Scan PDF reader"},
		{Name: "e-spaces", Description: "a Scan  PDF reader"},
		{Name: "f-desc", Description: "scan"},
		{Name: "g-desc", Description: "scan"},
		{Name: "h-desc", Description: "scan"},
		{Name: "i-desc", Description: "scan"},
	} {
		ext.Target, ext.Mode, ext.Command = "internal", "pipe", "example"
		if err := s.extensions.Store().Save(&ext); err != nil {
			t.Fatal(err)
		}
	}
	run := func(cmd string) string { return termText(t, s, map[string]any{"cmd": cmd}) }
	for _, tc := range []struct{ flags, want string }{
		{"", "a-tag-part b-key-part d-phrase e-spaces f-desc g-desc h-desc i-desc scan x-scanner y-key z-tag"},
		{`--search ScAn`, "scan z-tag y-key x-scanner a-tag-part b-key-part d-phrase e-spaces f-desc g-desc h-desc i-desc"},
		{`--search "scan PdF"`, "d-phrase a-tag-part z-tag e-spaces"},
		{`--search "scan  PdF"`, "e-spaces a-tag-part z-tag d-phrase"},
		// 30+80 beats 80+20; counting SCAN twice would reverse the first two.
		{`--search "scan SCAN pdf"`, "a-tag-part z-tag d-phrase e-spaces"},
		{`--search "a.*[B]"`, "b-key-part"},
		{`--tag scan --search PDF`, "z-tag"},
		{`--tag hidden-alias`, ""},
		{`--tag pdf --search hidden-alias`, ""},
	} {
		got := run("ls ext --json " + tc.flags)
		_, body, _ := strings.Cut(got, "\n\n")
		var doc struct{ Extensions []struct{ Name string } }
		if err := json.Unmarshal([]byte(body), &doc); err != nil {
			t.Fatalf("%s: %v: %s", tc.flags, err, got)
		}
		var names []string
		for _, ext := range doc.Extensions {
			names = append(names, ext.Name)
		}
		if strings.Join(names, " ") != tc.want || strings.Contains(body, `"keywords"`) || strings.Contains(body, `"score"`) {
			t.Errorf("%s: want %q without search metadata, got %s", tc.flags, tc.want, body)
		}
	}
	got := run("ls ext --search scan")
	if !strings.Contains(got, "z-tag") || !strings.Contains(got, "y-key") || strings.Contains(got, "hidden-alias") ||
		strings.Contains(got, "h-desc") || !strings.Contains(got, "2 more not shown") {
		t.Errorf("expected ranked first page without keywords: %s", got)
	}
	if got := run("ls ext"); strings.Contains(got, "z-tag") || !strings.Contains(got, "h-desc") || strings.Contains(got, "hidden-alias") {
		t.Errorf("plain listing lost name order: %s", got)
	}
}

func TestExtensionKeywordsConfigAndDormantSearch(t *testing.T) {
	s := newExtensionTestServer(t)
	created := callExtension(t, s, map[string]any{
		"action": "create", "name": "reader", "target": "internal", "mode": "pipe", "command": "example",
		"tags": []any{"media"}, "keywords": []any{" Photo ", "photo", "识别"},
	})
	if got := getStringSlice(created, "keywords"); !slices.Equal(got, []string{"Photo", "识别"}) {
		t.Fatalf("create keywords = %q", got)
	}
	waitForExtensionStatus(t, s, "reader", extensions.StatusIdle)
	got := termText(t, s, map[string]any{"cmd": `ls ext --tag Media --search "READER Media PhOtO 识别"`})
	if !strings.Contains(got, "reader\tidle\t") || strings.Contains(got, "Photo") || len(s.sessMgr.ListAll()) != 0 {
		t.Fatalf("expected one dormant match without keywords or a new session: %s", got)
	}
	updated := callExtension(t, s, map[string]any{"action": "update", "name": "reader", "keywords": []any{"image"}})
	read := callExtension(t, s, map[string]any{"action": "get", "name": "reader"})
	for _, entry := range []map[string]any{updated, read} {
		if got := getStringSlice(entry, "keywords"); !slices.Equal(got, []string{"image"}) {
			t.Errorf("updated keywords = %q", got)
		}
	}
}
