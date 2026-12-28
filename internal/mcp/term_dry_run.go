package mcp

import (
	"strings"

	"github.com/open-mcp-ai/termcp/internal/session"

	"github.com/open-mcp-ai/termcp/term/directive"
	"github.com/open-mcp-ai/termcp/term/envelope"
)

// dryRunSlots assembles preview-only slots for a list of statements (#241).
//
// IT CONNECTS TO NOTHING AND SENDS NO BYTES. The statements passed here have
// already survived AST parsing, $1/$NAME substitution and shell-control checks.
// What remains is alias expansion and syntax presentation.
//
// Hard rules (from issue #241 §4):
//
//  1. Zero side effects: no dial (including `use` hosts), no stdin, no audit span.
//  2. No synthesized output: never emit Content-Range, Input-At, Exit-Code, Waited,
//     Sampled, or dummy output bodies.
//  3. Expansion stops at termcp: shell wildcards/globbing are left untouched.
//  4. Secrets are NEVER echoed in Expanded: replace each known secret value with
//     its $[NAME] placeholder.
func (s *Server) dryRunSlots(stmts []directive.Statement, win termArgs) []envelope.Slot {
	out := make([]envelope.Slot, 0, len(stmts))
	for _, stmt := range stmts {
		expanded, cycle, expansionErr := s.aliases.Expand(stmt)
		if expansionErr != nil {
			slot := s.parseErrorSlot(expansionErr)
			if slot.Headers == nil {
				slot.Headers = map[string]string{}
			}
			slot.Headers["Dry-Run"] = "true"
			slot.Headers["Verdict"] = "invalid"
			out = append(out, slot)
			continue
		}
		if cycle != nil {
			slot := aliasCycleSlot(stmt, cycle)
			if slot.Headers == nil {
				slot.Headers = map[string]string{}
			}
			slot.Headers["Dry-Run"] = "true"
			slot.Headers["Verdict"] = "invalid"
			out = append(out, slot)
			continue
		}

		for _, expanded := range expanded {
			// VALIDATE WHAT CAN BE KNOWN SYNTACTICALLY. `key` takes an enumerated set;
			// letting an unknown key pass dry-run as "valid-syntax" makes a green verdict
			// into a lie the real call exposes.
			// Key names live in expanded.Args[0], not Key (Key is for statements that
			// take a resource name, like `get <host> file <path>`).
			keyName := expanded.Key
			if len(expanded.Args) > 0 {
				keyName = expanded.Args[0]
			}
			if expanded.Op == "key" && keyName != "" {
				if _, err := session.KeyBytes(keyName, true, false); err != nil {
					// MASK BEFORE REFUSING. The key name can be a $VAR that expanded to a
					// secret, and a refusal is not exempt from the rule the rest of dry-run
					// follows: the reply must not be the place the credential appears.
					maskedKey := maskSecrets(keyName, win.Secrets)
					slot := badRequest(expanded,
						strings.Replace(err.Error(), keyName, maskedKey, 1))
					if slot.Headers == nil {
						slot.Headers = map[string]string{}
					}
					slot.Headers["Path"] = maskSecrets(expanded.Path, win.Secrets)
					slot.Headers["Dry-Run"] = "true"
					slot.Headers["Verdict"] = "invalid"
					out = append(out, slot)
					continue
				}
			}
			// A FLAG THAT KIND DOES NOT TAKE IS KNOWABLE FROM THE LINE ALONE, so dry-run
			// answers it rather than blessing it: `create ext x --host h` answered
			// Verdict: valid-syntax and the real call refused it (`--host is not an
			// extension flag`). A preview whose green verdict the handler then
			// contradicts is worse than no preview.
			if slot, bad := notifyOnBesidePipe(expanded); bad {
				if slot.Headers == nil {
					slot.Headers = map[string]string{}
				}
				slot.Headers["Path"] = maskSecrets(expanded.Path, win.Secrets)
				slot.Headers["Dry-Run"] = "true"
				slot.Headers["Verdict"] = "invalid"
				out = append(out, slot)
				continue
			}
			// THE SINK IS ONE SINK: the refusal the handler gives `read … | write …` and
			// `call … | write …` is the verdict dry-run gives them too. Without it a
			// preview blessed `call ext:x tool | write internal` (no `file <path>`) — a
			// green verdict the real call then contradicts by name.
			if expanded.Pipe != nil && expanded.Pipe.Op == "write" {
				if slot := pipeFileSink(expanded); slot != nil {
					slot.Headers["Path"] = maskSecrets(expanded.Path, win.Secrets)
					slot.Headers["Dry-Run"] = "true"
					slot.Headers["Verdict"] = "invalid"
					out = append(out, *slot)
					continue
				}
			}
			// --local-path AND --mode file ARE A PAIR, and which verb owns the pair is
			// decidable from the line: dry-run blessed `write … --local-path /x` while
			// the handler refuses it by name (dogfood round 15).
			if expanded.Kind == "file" && (expanded.Op == "read" || expanded.Op == "write") {
				modeWord, _ := expanded.Flag("mode")
				localWord, _ := expanded.Flag("local-path")
				var msg string
				if localWord != "" && modeWord != "file" {
					if expanded.Op == "write" {
						msg = "`write --local-path` is DECLARED and REFUSED, not unknown: bytes going INTO a session come from `--data` " +
							"(text, hex:… for binary, or a pipeline `read a1f3 file /src | write b2c4 file /dst`). " +
							"`--local-path` only names where a download LANDS, on this machine."
					} else {
						msg = "`--local-path` names where a DOWNLOAD lands, so it goes with `--mode file`: " +
							"`read <session> file <path> --mode file --local-path <local path>`"
					}
				} else if expanded.Op == "read" && modeWord == "file" && localWord == "" {
					msg = "`--mode file` writes the bytes to a file on THIS machine, so it needs the name: " +
						"`read <session> file <path> --mode file --local-path copy.bin`. " +
						"Text without a destination is `--mode text` (or `--raw`), and bytes inline are `--mode hex`."
				}
				if msg != "" {
					slot := badRequest(expanded, msg)
					if slot.Headers == nil {
						slot.Headers = map[string]string{}
					}
					slot.Headers["Path"] = maskSecrets(expanded.Path, win.Secrets)
					slot.Headers["Dry-Run"] = "true"
					slot.Headers["Verdict"] = "invalid"
					out = append(out, slot)
					continue
				}
			}
			// A FLAG THAT BELONGS TO ONE NODE OF A VERB IS ALSO DECIDABLE FROM THE LINE:
			// `ls --json` was previewed valid-syntax and refused by the handler.
			// `ls ext --json --tools` IS REFUSED BY NAME (dogfood round 16 M2), so the preview
			// refuses the pair too rather than blessing what the call will refuse.
			if expanded.Op == "ls" && expanded.Kind == "ext" && boolFlag(expanded, "json") && boolFlag(expanded, "tools") {
				slot := badRequest(expanded, "`--json` and `--tools` answer the same question in two bodies: "+
					"`--json` is the handler's own JSON and carries no tool names, so `--tools` would be dropped. "+
					"Ask for one: `ls ext --tools` for the tool names, `ls ext --json` for the raw body.")
				if slot.Headers == nil {
					slot.Headers = map[string]string{}
				}
				slot.Headers["Path"] = maskSecrets(expanded.Path, win.Secrets)
				slot.Headers["Dry-Run"] = "true"
				slot.Headers["Verdict"] = "invalid"
				out = append(out, slot)
				continue
			}
			if expanded.Op == "ls" && expanded.Kind != "ext" {
				bad := false
				for _, f := range []string{"json", "tools"} {
					if expanded.FlagState(f) == directive.FlagAbsent {
						continue
					}
					slot := badRequest(expanded, "`--"+f+"` is a flag of `ls ext` (`ls ext --"+f+
						"`); the other listings have one shape, so this one would be accepted and ignored.")
					if slot.Headers == nil {
						slot.Headers = map[string]string{}
					}
					slot.Headers["Path"] = maskSecrets(expanded.Path, win.Secrets)
					slot.Headers["Dry-Run"] = "true"
					slot.Headers["Verdict"] = "invalid"
					out = append(out, slot)
					bad = true
					break
				}
				if bad {
					continue
				}
				// `--all` IS READ BY `ls`, `ls <session>` AND `ls ext` (dogfood round 15 M3).
				if expanded.Kind != "" && expanded.FlagState("all") != directive.FlagAbsent {
					slot := badRequest(expanded, "`--all` is read by `ls`, `ls <session>` and `ls ext`: this "+
						"listing already answers every row it holds, so the flag would be accepted and ignored.")
					if slot.Headers == nil {
						slot.Headers = map[string]string{}
					}
					slot.Headers["Path"] = maskSecrets(expanded.Path, win.Secrets)
					slot.Headers["Dry-Run"] = "true"
					slot.Headers["Verdict"] = "invalid"
					out = append(out, slot)
					continue
				}
			}
			// THE SAME REASON FOR notify's TWO FLAG RULES: both are decidable from the
			// line, and the handler refuses them, so a preview that blessed
			// `notify --quiet hi` was halfway to a second refused call (dogfood round 11).
			if expanded.Op == "notify" {
				_, hasShow := expanded.Flag("show")
				_, hasQuiet := expanded.Flag("quiet")
				_, hasOn := expanded.Flag("on")
				var msg string
				if hasQuiet && !hasShow {
					msg = "`--quiet` skips the toast, so it needs `--show` to have something left to do: " +
						"notify --on <session> --show --quiet"
				} else if hasShow && !hasOn {
					msg = "`--show` brings one session's window forward, so it needs `--on <session>`"
				}
				// `--level`'s FOUR WORDS ARE DECIDABLE FROM THE LINE, and the handler refuses any
				// other (dogfood round 16 M1: `notify --level bogus hi` previewed valid-syntax and
				// the call answered 400 "level must be info, success, warn, or error").
				if msg == "" {
					if lv, ok := expanded.Flag("level"); ok {
						switch strings.TrimSpace(lv) {
						case "info", "success", "warn", "error":
						default:
							msg = "`--level` takes info, success, warn, or error: `notify --level warn hi`"
						}
					}
				}
				if msg != "" {
					slot := badRequest(expanded, msg)
					if slot.Headers == nil {
						slot.Headers = map[string]string{}
					}
					slot.Headers["Path"] = maskSecrets(expanded.Path, win.Secrets)
					slot.Headers["Dry-Run"] = "true"
					slot.Headers["Verdict"] = "invalid"
					out = append(out, slot)
					continue
				}
			}
			if (expanded.Op == "create" || expanded.Op == "edit") && expanded.Kind == "ext" {
				if bad := refuseNonDocumentFlags(expanded); bad != nil {
					if bad.Headers == nil {
						bad.Headers = map[string]string{}
					}
					bad.Headers["Path"] = maskSecrets(expanded.Path, win.Secrets)
					bad.Headers["Dry-Run"] = "true"
					bad.Headers["Verdict"] = "invalid"
					out = append(out, *bad)
					continue
				}
			}
			headers := map[string]string{
				"Dry-Run": "true",
				"Verdict": "valid-syntax",
				// PATH IS MASKED TOO, AND THAT IS NOT REDUNDANT. The parser expands
				// the whole line, echo included (subst.go sets `Path` from the same
				// table that fills the payload), so `input s1:1 $PASS` reaches here
				// with the credential ALREADY WRITTEN INTO the echo. Masking only the
				// payload would leak through the more prominent header — measured, not
				// theorised (#241 §4.4).
				"Path": maskSecrets(expanded.Path, win.Secrets),
			}
			if expanded.Target != "" {
				headers["Target"] = maskSecrets(expanded.Target, win.Secrets)
			}
			if expanded.Payload != "" {
				headers["Expanded"] = maskSecrets(expanded.Payload, win.Secrets)
			}
			out = append(out, envelope.Slot{
				Code:    200,
				Headers: headers,
			})
		}
	}
	return out
}

// maskSecrets prevents credential leakage in dry-run's Expanded: header (#241 §4.4).
func maskSecrets(text string, secrets map[string]string) string {
	if len(secrets) == 0 {
		return text
	}
	out := text
	for k, v := range secrets {
		if v != "" {
			out = strings.ReplaceAll(out, v, "$"+k)
		}
	}
	return out
}
