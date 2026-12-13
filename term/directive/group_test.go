package directive

import (
	"strings"
	"testing"
)

func TestGroupGrammar(t *testing.T) {
	for _, tc := range []struct{ cmd, op, kind, key, args, flag, value string }{
		{`group add ext build --description "Build tools"`, "group", "", "", "add ext build", "description", "Build tools"},
		{`group set ext build --members lint,pack`, "group", "", "", "set ext build", "members", "lint,pack"},
		{`group move host box --to prod`, "group", "", "", "move host box", "to", "prod"},
		{`group rm session review`, "group", "", "", "rm session review", "", ""},
		{`ls group ext`, "ls", "group", "ext", "", "", ""},
		{`get group ext build`, "get", "group", "ext", "build", "", ""},
		{`ls host --group ''`, "ls", "host", "", "", "group", ""},
	} {
		f, err := Parse(tc.cmd)
		if err != nil {
			t.Fatalf("%s: %v", tc.cmd, err)
		}
		st := f.Statements[0]
		if st.Op != tc.op || st.Kind != tc.kind || st.Key != tc.key || strings.Join(st.Args, " ") != tc.args {
			t.Errorf("%s: %+v", tc.cmd, st)
		}
		if v, ok := st.Flag(tc.flag); tc.flag != "" && (!ok || v != tc.value) {
			t.Errorf("%s: %q, %v", tc.cmd, v, ok)
		}
	}
	for _, cmd := range []string{"ls ext --group", "ls host --group --all", "ls s1 --group"} {
		if _, err := Parse(cmd); err == nil || !strings.Contains(err.Error(), "--group ''") {
			t.Errorf("%s: %v", cmd, err)
		}
	}
}
