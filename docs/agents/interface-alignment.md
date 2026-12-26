# Interface alignment (the dogfood pass)

The interface is the product. `help`, the `term` schema, the guide in an empty `term()`
call and every refusal are the only description of termcp that an agent ever reads — the
source, `docs/` and the CHANGELOG are written for us. So the description has to be
**checked against the implementation**, and the cheapest instrument is the reader itself:
an agent that has nothing but the interface.

This page is the procedure, the report format, and the gate. It runs whenever the
**grammar or the vocabulary moves** — a verb, a flag, a node kind, an argument, a help
page, a refusal, the guide — and again before a release candidate, because an rc is the
first build people and agents actually use, and because an interface claim that is wrong
in an rc becomes a habit in the release.

**THE GATE IS "THE READER STOPPED GETTING IT WRONG", NOT "A PASS WAS RUN".** One round
reports; the `wrong` findings are fixed; the round runs again on the fixed build. A
grammar change is not done until a fresh agent uses the new spelling without being misled
by it, and the coverage table has no `unknown` — a module the reader neither claimed nor
asked about is a capability that does not exist as far as an agent is concerned. The cost
is several rounds of a subagent; the cost of skipping it is a term or a refusal that
becomes a habit in the release.

## Why a reader and not a diff

Two failure modes, and neither shows up in a code review:

| failure | shape | why review misses it |
|---|---|---|
| **says the wrong thing** | `get host` answers 500 for a locked profile while `help ui` says 409; `ps` is offered as a verb that does not exist; `help create` counts three alias sources where there are two | both sides look right in isolation — the text and the code were each true once |
| **says nothing** | `--local-path` was required by `--mode file` and declared nowhere; the capability vocabulary appears in replies but on no page; `resize` had a usage line and no contract | absence has no line to review; it reads as "nothing to say" instead of "a hole" |

A reader with no source cannot fill either hole from context, which is exactly the
condition a new agent connects in.

## The loop

1. **Derive the inventory from the source** into `.pi/dogfood/inventory.md`: verbs, node
   kinds, tool arguments, peer kinds, routes, needles (numbers, flags, ids that must
   appear somewhere). This is the answer key; it never goes into the prompt.
2. **Spawn a dogfood agent** from `.pi/agents/termcp-dogfood.md`: working directory empty,
   no repository files, no shell, no URLs, no browser — only the termcp tools. It must not
   change state (`rm`, `close`, `create`, `edit`, `write` are off; `dry_run: true` is on).
   The prompt asks for a **report**, not an exploration: a coverage table
   (module → covered / partial / unknown), every contradiction **quoted from both sides**,
   and the remaining gaps ordered by how likely they are to cause a wrong action.
3. **Triage every finding into one of three buckets**, and be strict about which:
   - **wrong** → fix the code or the text that lied. A contradiction is a defect, not a
     wording preference: pick the side that is the **accident**, not the side that is
     easier. Behaviour that is a deliberate choice — a rationale in the code, a worse
     failure it prevents — is the answer key and the sentence is what gets fixed. Behaviour
     that contradicts its own stated intent is the defect and the code gets fixed: a header
     printing a string that never ran, a refusal carrying an example for a different
     statement, a typo-hint for a non-word. Where neither side states intent, prefer the
     side that leaves the reader fewer rules to remember. (Round 14: five of twelve
     findings were the code, seven the page. Deciding by "easier" would have made every one
     a sentence edit and left the reader with two rules to reconcile.)
   - **missing** → add the sentence, on the page a caller would reach for. One line in the
     reply that already refuses is worth a page nobody opens, and one sentence on the right
     page is worth a paragraph on the wrong one.
   - **drift-prone** → make it a test that rings, never a generator. `help ui` names panel
     ids that must exist in `internal/webui/assets`; every topic page must appear in the
     `help` index; the capability list is *generated* from `capability.All()` because it is
     a table, while prose stays hand-written because generated prose is unreadable.
4. **Re-run the pass** on the fixed build. The pass is done when the coverage table has no
   `unknown` and every quoted contradiction is either fixed or has an issue number.
5. **Record what is left** in an issue (see #361 for the shape): the acceptance criterion,
   the method, one row per round, and the remaining list ordered by damage.

## A reader is a witness, not a designer

This is the rule the first passes cost us, and it is the cheapest one to keep:

**Act on what the reader says is WRONG. Never on what it says is MISSING.**

A fresh agent is excellent at catching a lie — it quotes both sides, and the quote is
checkable in a minute (`get host` answering 500 while `help ui` says 409). It is bad at
deciding what should exist: asked "what would help you?", it answers with the thing the
product already refuses to be. One pass reported that the onboarding material "exists only
in an agent's context window", which was true; the remedy I built from it — a second page
for people, a header link, and its own tests — was a new surface a person never asked for.
It was reverted the same day.

So a finding of the form "I could not find X" is a prompt to put ONE SENTENCE into the page
a caller already reads — never to add a tool, a resource, a route, or a page of its own.
If the only way to answer it is a new surface, the honest answer is that this is the user's
decision, not the reader's.

## What the agent is allowed to see

The point is to test the interface, not the agent's resourcefulness. If the dogfood agent
may read the source, every gap closes by reading instead of by being discoverable, and the
pass measures nothing.

- allowed: `termcp_term` (empty call first), `help` and its pages, `ls`/`get`,
  `dry_run: true`
- refused: repository files, `bash`/`read`/`grep`/`find`, URLs, a browser, anything that
  changes state

One caveat worth repeating to the reviewer: an agent that says "I could not find X" may be
wrong, so a claim is only a finding when it is **quoted** — both the text it read and what
it expected instead.

## The gate

The gate, in two sizes. **A grammar or vocabulary change** (a verb, a flag, an argument,
its spelling, a refusal that names one) needs the pass on the working build, with every
`wrong` finding fixed and the round re-run. **Before tagging `vX.Y.Z-rc.N`** it needs the
same pass on that exact build, plus:

- `go test ./...` green (the interface tests are part of it: `topics_test.go`,
  `answer_shapes_test.go`, `help_ui_drift_test.go`, the schema budget tests)
- the coverage table pasted into the release PR description or the rc's issue
- every `wrong` finding fixed in the same branch; every `missing` finding either fixed or
  listed in the PR as deferred with the sentence it needs

The token budgets are part of this gate rather than a style note: `tools/list` must stay
under 2500 bytes and the instructions under 1800, because both are paid by every session
that connects. A page that grows the schema instead of the reply is the wrong lever.

## The artefacts

| file | what it is |
|---|---|
| `.pi/agents/termcp-dogfood.md` | the reader's brief (gitignored — it is tooling, not product) |
| `.pi/dogfood/inventory.md` | the source-derived answer key for the current build (gitignored) |
| `internal/mcp/topics_test.go` | each topic page exists, is indexed, and names the facts it owes |
| `internal/webui/help_ui_drift_test.go` | every panel id `help ui` names exists in the UI assets |
| `internal/mcp/help_capability.go` | the capability list, generated from the table the gates consult |
| #361 | the acceptance criterion and the current remaining list |
