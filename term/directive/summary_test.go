package directive

import (
	"strings"
	"testing"
)

func TestEverySummaryExampleParses(t *testing.T) {
	for name, example := range summaryExamples {
		t.Run(name, func(t *testing.T) {
			for _, line := range strings.Split(example, "\n") {
				var sub Subst
				if strings.Contains(line, "$1") {
					sub.Pos = []string{"echo hi"}
				}
				file, err := ParseGrammar(line, sub, DefaultGrammar)
				if err != nil {
					t.Errorf("summary example %q does not parse: %v", line, err)
				} else if len(file.Statements) != 1 || file.Statements[0].Op != name {
					t.Errorf("expected one %s statement from %q", name, line)
				}
			}
		})
	}
}

func TestRunFlagOrderSuggestionParses(t *testing.T) {
	sub := Subst{Pos: []string{"echo done"}}
	_, err := ParseWithSubst("run a1f3:1 $1 --until done", sub)
	if err == nil {
		t.Fatal("expected misplaced --until to be refused")
	}
	_, after, _ := strings.Cut(err.Error(), `cmd: "`)
	cmd, _, _ := strings.Cut(after, `"`)
	if !strings.Contains(cmd, "--until done $1") {
		t.Fatalf("missing corrected flag order in %v", err)
	}
	if _, err := ParseWithSubst(cmd, sub); err != nil {
		t.Fatalf("suggestion %q: %v", cmd, err)
	}
}
