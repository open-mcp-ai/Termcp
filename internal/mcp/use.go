package mcp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/open-mcp-ai/termcp/internal/session"
	"github.com/open-mcp-ai/termcp/internal/sshconfig"
	"golang.org/x/crypto/ssh"
)

// parseUseHost recognizes short-circuit connection targets (#237).
//
// `use <host>`, `use:<host>` and `connect <host>` are explicit locators; a bare
// configured host name is the concise form. An explicit locator always names the
// profile; for a bare name, an existing session id wins to preserve old behavior.
func (s *Server) parseUseHost(raw string) (string, bool) {
	t := strings.Trim(strings.TrimSpace(raw), "`\"'")
	for _, prefix := range []string{"use:", "connect:", "use ", "connect "} {
		if host, ok := strings.CutPrefix(t, prefix); ok {
			host = strings.TrimSpace(host)
			return host, host != ""
		}
	}

	if s.sessMgr != nil && s.sessMgr.Get(t) != nil {
		return "", false
	}
	if t == "internal" {
		return t, true
	}
	if s.sshConfigs != nil {
		if _, err := s.sshConfigs.Load(t); err == nil {
			return t, true
		}
	}
	return "", false
}

// useHostRecord resolves `use:<host>` to the records the pool keeps for a host: the
// LIVE container when there is one, else EVERY retained record that still carries the
// pool's marker for that host (dogfood round 13).
//
// THE NAME OUTLIVES THE CONTAINER. `close use:internal` ends the container but keeps
// the record (close stops, rm erases), and `ls --all` lists its channels while `get
// <id>` prints `name: use:internal` — yet `ls use:internal` and `get use:internal`
// answered 404 "no pooled session yet", because this looked only at LiveUseHost.
// A caller read that as "never made" about records it could see, and the page had
// promised `use:<host>` is the one spelling that always reaches the pool.
//
// Several matches is the same ambiguity every other name gets: the caller is told the
// ids rather than given an arbitrary record (dogfood round 27's one-target-one-link
// rule). The live container answers alone when there is one — the pool reuses it.
func (s *Server) useHostRecords(host string) []*session.Session {
	if c := s.sessMgr.LiveUseHost(host); c != nil {
		return []*session.Session{c}
	}
	var out []*session.Session
	for _, info := range s.sessMgr.ListAll() {
		if !info.UseHost || info.SSHConfig != host {
			continue
		}
		if sess := s.sessMgr.Get(info.ID); sess != nil {
			out = append(out, sess)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Info().CreatedAt > out[j].Info().CreatedAt })
	return out
}

// useHostAmbiguity is the refusal for several retained pool records under one host's
// locator: the ids, and the two ways forward.
func useHostAmbiguity(host string, matches []*session.Session) string {
	ids := make([]string, 0, len(matches))
	for _, m := range matches {
		ids = append(ids, m.Info().ID)
	}
	sort.Strings(ids)
	return fmt.Sprintf("%d records carry the name %q, so it does not say which one: %s. "+
		"Address one by id (`ls %s` lists its channels). `run use:%s $1` is the other way: it starts a NEW "+
		"container, which is not one of these records, and nothing marks which record is the newest — compare "+
		"`created` on each with `get <id>`.",
		len(matches), session.UseHostSessionName(host), strings.Join(ids, ", "), ids[0], host)
}

// Acquire acquires an SSH client for a session or a `use` host.
// Session targets carry a no-op release; `use` targets hold a pool lease that
// the caller must release after the operation completes.
func (s *Server) acquireSSHTransport(ctx context.Context, target string) (*ssh.Client, func(), error) {
	host, isUse := s.parseUseHost(target)
	if !isUse {
		// A SESSION IS NAMED THREE WAYS (issue #320): full id, the display name it was
		// created with, or a unique id prefix. This is the door `run` comes through, and it
		// used to know only the first — so `read web:1` resolved and `run web:1` answered
		// `session "web" not found`.
		sess, err := s.resolveSessionRef(target)
		if err != nil {
			return nil, nil, err
		}
		if sess == nil {
			return nil, nil, fmt.Errorf("session %q not found", target)
		}
		cli := sess.SSHClient()
		if cli == nil {
			return nil, nil, fmt.Errorf("session %q has no active SSH connection", target)
		}
		return cli, func() {}, nil
	}

	cfg := session.Config{Ctx: ctx}
	if host != "internal" {
		if s.sshConfigs == nil {
			return nil, nil, fmt.Errorf("SSH config store is not available")
		}
		entry, err := s.sshConfigs.Load(host)
		if err != nil {
			if errors.Is(err, sshconfig.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
				// A MISSING PROFILE IS A CALLER MISTAKE, NOT A SERVER FAULT, and the
				// answer has to say so: `use:nosuchhost` used to answer 500
				// operation_failed, which reads as an outage and invites a retry that
				// cannot succeed. The same error also answers `read`/`write`/`get`.
				return nil, nil, fmt.Errorf("%w: %q. `ls host` lists the saved profiles; a profile name is also accepted without the `use` prefix", sshconfig.ErrNotFound, host)
			}
			return nil, nil, err
		}
		if entry.Kind == sshconfig.KindInternal {
			if s.NoInternal {
				return nil, nil, fmt.Errorf("internal profile is disabled")
			}
		} else {
			remote, err := sshconfig.RemoteFromEntry(entry, s.sshConfigs.ConfigDir(host))
			if err != nil {
				return nil, nil, err
			}
			cfg.Remote = remote
			cfg.SSHConfig = host
		}
	} else if s.NoInternal {
		return nil, nil, fmt.Errorf("internal profile is disabled")
	}

	// A HOST THAT ASKS A QUESTION DURING THE HANDSHAKE CANNOT BE POOLED, and the
	// refusal has to say that by name. Keyboard-interactive needs somebody to answer,
	// and a pooled transport is held by whatever call happened to dial it: the pool
	// has no caller to ask, so the dial answered `500 operation_failed: session has
	// exited` — a server fault for a configuration this caller can see and change.
	if cfg.Remote != nil && cfg.Remote.KeyboardInteractiveWanted() {
		return nil, nil, fmt.Errorf("use:%s needs a keyboard-interactive answer during the handshake, "+
			"and a pooled connection has nobody to ask: `connect %s` answers 202 with the question, "+
			"then `auth <session> --answer $1` finishes it — and from then on that session's channels "+
			"serve the commands you would have sent through the pool", host, host)
	}

	lease, err := s.sessMgr.AcquireTransport(ctx, cfg)
	if err != nil {
		return nil, nil, err
	}
	return lease.Client, lease.Release, nil
}
