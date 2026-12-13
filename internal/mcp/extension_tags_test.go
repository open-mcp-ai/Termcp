package mcp

import (
	"encoding/json"
	"fmt"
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
