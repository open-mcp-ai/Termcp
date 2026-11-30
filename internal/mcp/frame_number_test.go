package mcp

// A FRAME'S NUMBERS ARE FORWARDED, SO THEY MAY NOT BE REWRITTEN.
//
// Decoding JSON into `map[string]any` and encoding it again is a rewrite, and the default
// decoder makes every number a float64: past 53 bits the digits are gone. The ids real
// peers take are 18–19 digits, so a correct frame left termcp as a different id and the
// peer answered "no such user" about a request nobody wrote.

import (
	"encoding/json"
	"testing"

	"github.com/open-mcp-ai/termcp/term/directive"
)

// The inline form `call <peer> <tool> {json}` decodes its arguments with the rule, and
// what it hands the peer is that same literal.
func TestSplitToolCallKeepsEveryDigit(t *testing.T) {
	const id = "1234567890123456789"
	stmt := directive.Statement{Path: "call s1:0 mcp:1"}

	_, args, slot := splitToolCallAt(stmt, `tool {"user_id":`+id+`}`, "")
	if slot != nil {
		t.Fatalf("refused: %s", slot.Body)
	}
	num, ok := args["user_id"].(json.Number)
	if !ok {
		t.Fatalf("the argument is %T, not the number as written: %+v", args["user_id"], args)
	}
	if num.String() != id {
		t.Fatalf("argument became %s", num)
	}
}
