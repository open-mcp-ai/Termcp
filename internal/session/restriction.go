package session

import (
	"fmt"
	"github.com/open-mcp-ai/termcp/internal/sftp"
	"path"
	"regexp"
	"strings"

	"github.com/open-mcp-ai/termcp/internal/capability"
)

// Restriction trims what may act on a session, across every surface that can
// act on one: the MCP tools, the REST endpoints, and the WebSocket the browser
// terminal speaks. It is the mechanism behind extensions: an extension is an
// ordinary session whose capabilities were narrowed at creation time, so a
// handle handed to an agent can only do what the extension's author decided —
// and nothing the author did not list is silently reachable.
//
// The allow list holds CAPABILITY ids ("shell.input", "file.read"), not tool
// names. A tool name is one surface's spelling of an operation; the capability
// is the operation, so a template that grants "file.read" grants it on the MCP
// tool, the REST route and the WebSocket alike without the author naming three
// things. internal/capability owns the name → id mapping in both directions.
//
// Enforcing it on one transport only would make the whitelist a matter of which
// door the caller picked, so each surface asks these same questions rather than
// restating the rule. internal/mcp's guard and internal/webui's REST and
// WebSocket refusals are thin wrappers over Allows/AllowsPath.
//
// Both halves are whitelists and the zero value means unrestricted: an ordinary
// session carries a Restriction{} and every operation behaves exactly as before.
// Building one through NewRestriction is the only supported route, because path
// patterns must be validated once, at extension-load time, rather than failing
// mid-conversation on a pattern nobody has looked at.
//
// AN EMPTY LIST IS NOT THE ZERO VALUE. `allow = []` in an extension's config says "this
// extension may do nothing", which is a statement someone can mean; an absent key says
// nothing at all and gets the set its shape needs (extensions.ApplyDerivedAllow). The two
// used to be the same value — `len(allow) == 0` meant unrestricted — because a plain slice
// cannot tell nil from empty, and the result was a file that read as "nothing allowed"
// while the process treated it as "everything allowed". Nil is the ordinary-session
// default; non-nil empty is a whitelist with no entries.
type Restriction struct {
	allow []string
	paths []pathRule
}

// NewRestriction copies the capability whitelist and compiles every path pattern
// so a malformed one is reported when an extension is saved, not when an agent
// first reaches for a file. Blank patterns are dropped rather than counted as
// rules.
//
// An entry that is neither a capability id nor a name the capability table can
// resolve is kept as written and matches only that exact string. The reason is
// compatibility, not leniency: extensions saved before the switch hold tool
// names, and a manifest on disk outlives the process that wrote it. Allows
// translates a tool name onto its capability id, so those templates keep
// granting exactly what they always granted.
func NewRestriction(allow []string, paths []string) (Restriction, error) {
	// NIL AND EMPTY ARE DIFFERENT REQUESTS and the copy has to keep them apart:
	// `append([]string(nil), allow...)` on an empty list returns nil, which would turn
	// "may do nothing" back into "unrestricted" one line after it was read.
	r := Restriction{}
	if allow != nil {
		r.allow = append([]string{}, allow...)
	}
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		rule, err := compilePathRule(p)
		if err != nil {
			return Restriction{}, err
		}
		r.paths = append(r.paths, rule)
	}
	return r, nil
}

// Allows reports whether a capability may run against this session. A NIL allow list is
// the unrestricted default (the zero value, which every ordinary session carries); a
// NON-NIL list is an exact-id whitelist, so an explicitly empty list allows nothing.
//
// Both spellings exist because both are meanable: "nobody said" and "somebody said none".
// Collapsing them into one value — which `len(allow) == 0` did — made `allow = []` in a
// config file read as a closed door while behaving as an open one.
//
// id is normally a capability id. A tool name is accepted as well and translated
// first, and an entry that holds a tool name (a template written before the
// switch, which is what is on disk on an upgraded instance) matches the
// capability that name belongs to. Both spellings resolve to the same operation,
// so a template grants exactly what it always granted — see NewRestriction.
//
// THE ENTRY IS WHAT GETS NORMALISED, not the id being checked. This used to
// translate the query and then compare the allow list against the two spellings of
// the query — so which legacy tool names worked depended on which name
// ToolForID happened to pick, and `allow = [file_write]` granted nothing on a build
// where it picked file_replace (issue #399). Every entry goes through the same
// translation the query does, and then both sides are capability ids.
func (r Restriction) Allows(id string) bool {
	if r.allow == nil {
		return true
	}
	canonical := id
	if mapped, ok := capability.IDForTool(id); ok {
		canonical = mapped
	}
	for _, a := range r.allow {
		if a == canonical {
			return true
		}
		if mapped, ok := capability.IDForTool(a); ok && mapped == canonical {
			return true
		}
	}
	return false
}

// AllowsTool reports whether the capability behind an MCP tool name may run
// against this session. It is Allows with the name resolved first, kept as a
// separate call because the surfaces hold different things: internal/mcp has a
// tool name in hand, internal/webui has a route shape.
func (r Restriction) AllowsTool(toolName string) bool {
	if id, ok := capability.IDForTool(toolName); ok {
		return r.Allows(id)
	}
	// A CAPABILITY ID IS ACCEPTED TOO: the WebSocket gate hands this method
	// capability.ShellInput and capability.ShellResize, and reading those as unknown
	// tools refused typing and resizing on every restricted session whose allow
	// list carried them. They are the same question with the other spelling.
	if _, ok := capability.Lookup(toolName); ok {
		return r.Allows(toolName)
	}
	// An unknown name has no capability, so a whitelist cannot name it; only an
	// unrestricted session lets it through. Nil, not empty: `allow = []` is a
	// whitelist that permits nothing, and it must not answer true here either.
	return r.allow == nil
}

// AllowsPath reports whether a remote path is inside the whitelist. An empty rule
// set is the unrestricted default; otherwise the first matching rule grants it
// and no match denies it. Rules are alternatives (OR), not a conjunction: pair a
// tree entry with a glob by listing both.
func (r Restriction) AllowsPath(p string) bool {
	if len(r.paths) == 0 {
		return true
	}
	// THE REQUEST IS READ THE SAME WAY THE RULE WAS (see compilePathRule). Both halves
	// matter: adapting only the rule leaves a backslash request refused, and adapting
	// only the request would let a spelling the rule never granted through.
	if spelled, adapted := sftp.WireSpelling(p); adapted {
		p = spelled
	}
	clean := path.Clean(p)
	for _, rule := range r.paths {
		switch rule.kind {
		case ruleTree:
			// A component-boundary prefix, not a string one: granting /srv/data must
			// never let an agent reach /srv/database by name adjacency.
			if clean == rule.literal || strings.HasPrefix(clean, rule.literal+"/") {
				return true
			}
		case ruleGlob:
			if ok, _ := path.Match(rule.glob, clean); ok {
				return true
			}
		case ruleRegexp:
			if rule.re.MatchString(clean) {
				return true
			}
		}
	}
	return false
}

// ForbiddenTool renders the refusal for a tool a session's whitelist does not
// carry. Both surfaces that can act on a session — the MCP guard and the REST
// handlers — answer with this text, so a caller who meets the whitelist on
// either one reads the same sentence and is pointed at the same remedy.
//
// The wording is unchanged from when the whitelist held tool names: it is part of
// the contract an extension's author and an agent both read, and a refactor that
// silently reworded a refusal would make two otherwise identical deployments
// disagree in their logs.
// The wording names BOTH surfaces' spelling, because a refusal is read on whichever
// one produced it. It used to name only `extension(action=get)`, which is the MCP
// tool: a caller driving the DSL read that advice, ran it, and got "unknown
// directive" — a second error from following the first one's instructions (issue
// #172). The DSL's spelling comes first because the DSL is the surface this project
// points a caller at, and the tool name is what an MCP client has instead.
func ForbiddenTool(toolName string) string {
	return ForbiddenToolOn(toolName, "", "")
}

// ForbiddenToolOn is ForbiddenTool when the caller knows which extension and capability
// were denied (issue #323). Saying only "not permitted" tells the caller what this
// session cannot do, not how to finish the task: naming the extension (`edit ext <name>`)
// and the capability (`--allow`) gives one concrete next step — or `get ext` / Web UI
// operator if this agent does not hold edit permission.
func ForbiddenToolOn(toolName, extName, capID string) string {
	who := "<name>"
	if extName != "" {
		who = extName
	}
	what := ""
	if capID != "" {
		what = " (capability `" + capID + "`)"
	}
	return "tool " + toolName + what + " is not permitted on this session: it is an extension session whose capability list does not include it.\n" +
		ExtensionAllowHint(who, capIDOr(capID, toolName))
}

// ExtensionAllowHint explains how to inspect and update a template's allow list.
func ExtensionAllowHint(who, capability string) string {
	// THE WAY TO CHANGE THIS IS THE DOCUMENT, and this hint used to teach `edit ext …
	// --allow`, a flag that no longer exists: the reader followed the refusal and got
	// `unknown flag for edit: --allow`. An extension is its config.toml, so the fix is to
	// read that file, put the capability in its allow list, and send it back.
	return "Next: `get ext " + who + " --all` says what it does allow (and whether its allow is an empty list, which permits nothing). " +
		"To change it: `get ext " + who + " --template`, add `" + capability + "` to its allow, " +
		"`edit ext " + who + " --template $F`, then `apply ext " + who + "` so the running extension matches the file. " +
		"A missing allow key is not the cause: an extension with no allow key gets the narrow set its shape implies, " +
		"so the list you are reading was either made narrower by hand or derived from that shape."
}

func capIDOr(capID, toolName string) string {
	if capID != "" {
		return capID
	}
	return toolName
}

// ForbiddenPath renders the refusal for a path argument outside the whitelist.
// arg is the argument that carried the path, so the caller learns which of a
// file tool's several paths was the offending one.
func ForbiddenPath(arg, path string) string {
	return ForbiddenPathOn(arg, path, "")
}

// ForbiddenPathOn is ForbiddenPath naming the extension when known (issue #323).
func ForbiddenPathOn(arg, path, extName string) string {
	who := "<name>"
	if extName != "" {
		who = extName
	}
	return "path argument " + arg + " is outside the directories this extension session may reach: " + path + ".\n" +
		"Next: `get ext " + who + "` (`extension` with `action=get`) lists the allowed paths. " +
		"An operator can widen them with `edit ext " + who + " --paths <the list plus this>`, or the Web UI Extensions panel."
}

// ruleKind selects the matcher a pathPattern compiled into.
type ruleKind int

const (
	ruleTree ruleKind = iota
	ruleGlob
	ruleRegexp
)

// pathRule is one entry of the path whitelist. Exactly one field is meaningful,
// per kind.
type pathRule struct {
	kind    ruleKind
	literal string         // ruleTree: the cleaned directory whose subtree is granted
	glob    string         // ruleGlob: a slash-based pattern for path.Match
	re      *regexp.Regexp // ruleRegexp: the compiled expression
}

// compilePathRule picks a matcher from the pattern's own shape:
//
//	~/skills/foo/   no magic characters → a directory subtree
//	*.md            * ? [ present       → a slash-based glob
//	re:^/srv/.*\.md$ re: prefix         → a regular expression
//
// Globs and trees are slash-based — the form SFTP reports a remote POSIX path
// in — regardless of the termcp host's own OS, and path.Match has no **, so a
// recursive match is expressed as a tree entry rather than a glob. The regex
// branch is safe to hand to an agent that writes its own patterns: Go's regexp
// is RE2, linear-time with no catastrophic backtracking, so a pattern cannot
// burn CPU here the way a backtracking engine would let it.
func compilePathRule(p string) (pathRule, error) {
	if rest, ok := strings.CutPrefix(p, "re:"); ok {
		re, err := regexp.Compile(rest)
		if err != nil {
			return pathRule{}, fmt.Errorf("invalid regex %q: %w", p, err)
		}
		return pathRule{kind: ruleRegexp, re: re}, nil
	}
	// A RULE AND THE REQUEST ARE COMPARED AS STRINGS, so a rule written the way Windows
	// shows a path would never match a request carrying the wire form — the extension
	// would grant `/C:/tc` and refuse `C:\tc\x` before the SFTP layer ever saw it. The
	// same narrow rewrite is applied to both sides, and only for a drive-prefixed path
	// (see sftp.WireSpelling for why the rest is left alone).
	if spelled, adapted := sftp.WireSpelling(p); adapted {
		p = spelled
	}
	if strings.ContainsAny(p, "*?[") {
		if _, err := path.Match(p, "probe"); err != nil {
			return pathRule{}, fmt.Errorf("invalid glob %q: %w", p, err)
		}
		return pathRule{kind: ruleGlob, glob: p}, nil
	}
	return pathRule{kind: ruleTree, literal: path.Clean(p)}, nil
}
