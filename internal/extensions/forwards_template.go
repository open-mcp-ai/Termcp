package extensions

import (
	"fmt"
	"net"

	"github.com/BurntSushi/toml"

	"github.com/open-mcp-ai/termcp/internal/forward"
)

// TemplateFromForwards renders the tunnels a session is running as a template that
// declares them again on host.
//
// THE PANEL IS WHERE SOMEBODY DECIDES THEY WANT TO KEEP A TUNNEL: they open one by
// hand, it works, and the next question is "do that again next time" — which in this
// product means a template, because a template is what comes back with its session.
// The text is returned rather than stored so the caller can show it first: what gets
// saved is what the person read and edited, not what a button decided.
//
// THE DECLARATION IS REBUILT FROM THE BOUND ADDRESSES. A running forward reports where
// it is listening and where it dials, and that is all a template needs; the request that
// created it is gone, so the addresses are the record. A port the kernel picked (0 in
// the original request) is therefore written as the port it actually got — the panel
// shows that number, and a template that promised a different one would not be the
// tunnel the person is looking at.
func TemplateFromForwards(host string, fwds []forward.ForwardInfo) (string, error) {
	decls := make([]ForwardDecl, 0, len(fwds))
	for _, fw := range fwds {
		decl, err := forwardDeclFrom(fw)
		if err != nil {
			return "", fmt.Errorf("%s forward %s: %w", fw.Direction, fw.ForwardID, err)
		}
		decls = append(decls, decl)
	}
	// THE DOCUMENT IS WRITTEN NARROW, not by marshalling an Extension: that struct carries
	// every field the layer has, and a template about tunnels would open with `rows = 0` and
	// `cols = 0` — settings this document has no opinion about, in a body a person is about
	// to read and edit. Ports are pointers for the same reason: a dynamic forward has no
	// remote_port, and `remote_port = 0` reads like a decision somebody made.
	doc := templateDoc{Target: host}
	for _, d := range decls {
		doc.Forwards = append(doc.Forwards, declDocFrom(d))
	}
	data, err := toml.Marshal(doc)
	if err != nil {
		return "", fmt.Errorf("marshal extension: %w", err)
	}
	return string(data), nil
}

// templateDoc is the part of a template this generator has an opinion about. Everything
// else (mode, command, restrictions, holes) is either unset or the author's business.
type templateDoc struct {
	Target   string    `toml:"target"`
	Forwards []declDoc `toml:"forward,omitempty"`
}

type declDoc struct {
	Kind       string `toml:"kind"`
	BindHost   string `toml:"bind_host,omitempty"`
	LocalHost  string `toml:"local_host,omitempty"`
	LocalPort  *int   `toml:"local_port,omitempty"`
	RemoteHost string `toml:"remote_host,omitempty"`
	RemotePort *int   `toml:"remote_port,omitempty"`
	Via        string `toml:"via,omitempty"`
}

// declDocFrom is the one place a declaration becomes a table, so everything written about
// a tunnel is written the same way.
//
// THE PORTS ARE POINTERS BECAUSE THE ENCODER TREATS 0 AS A VALUE, not as absence: a
// dynamic forward that wrote `remote_port = 0` would publish a destination it does not
// have, and a person reading the document would take it for a decision somebody made.
func declDocFrom(d ForwardDecl) declDoc {
	entry := declDoc{
		Kind:       d.DirectionKind,
		BindHost:   d.BindHost,
		LocalHost:  d.LocalHost,
		RemoteHost: d.RemoteHost,
		Via:        d.Via,
	}
	if d.LocalPort != 0 {
		port := d.LocalPort
		entry.LocalPort = &port
	}
	if d.RemotePort != 0 {
		port := d.RemotePort
		entry.RemotePort = &port
	}
	return entry
}

// forwardDeclFrom reverses one running forward into the declaration that would build
// it again. The direction decides which address is which:
//
//	local   — bind_host/local_port listen here, remote_host/remote_port are dialed
//	remote  — local_host/local_port listen on the target, remote_host/remote_port are dialed
//	dynamic — bind_host/local_port listen here, and there is no fixed target
//
// The listening side is the same pair in every direction, which is why the switch only
// decides which field names it.
func forwardDeclFrom(fw forward.ForwardInfo) (ForwardDecl, error) {
	listenHost, listenPort, err := splitHostPort(fw.ListenAddr)
	if err != nil {
		return ForwardDecl{}, fmt.Errorf("listen address: %w", err)
	}
	decl := ForwardDecl{DirectionKind: string(fw.Direction), LocalPort: listenPort}
	switch fw.Direction {
	case forward.DirectionLocal:
		decl.BindHost = bindHostFor(listenHost)
		decl.RemoteHost, decl.RemotePort, err = splitHostPort(fw.TargetAddr)
		if err != nil {
			return ForwardDecl{}, fmt.Errorf("target address: %w", err)
		}
	case forward.DirectionRemote:
		decl.LocalHost = bindHostFor(listenHost)
		decl.RemoteHost, decl.RemotePort, err = splitHostPort(fw.TargetAddr)
		if err != nil {
			return ForwardDecl{}, fmt.Errorf("target address: %w", err)
		}
	case forward.DirectionDynamic:
		decl.BindHost = bindHostFor(listenHost)
	default:
		return ForwardDecl{}, fmt.Errorf("unknown direction %q", fw.Direction)
	}
	return decl, nil
}

// splitHostPort reads the two addresses a forward reports. The addresses always carry
// a host, so this is strict: a value that does not split is not guessed at.
func splitHostPort(addr string) (string, int, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", 0, fmt.Errorf("%q is not host:port: %w", addr, err)
	}
	n, err := net.LookupPort("tcp", port)
	if err != nil {
		return "", 0, fmt.Errorf("port in %q: %w", addr, err)
	}
	return host, n, nil
}

// bindHostFor keeps the document in its canonical form: a loopback listener is what an
// empty bind host means, so writing "127.0.0.1" would make every generated template look
// like it had asked for something specific. A wildcard or a real address is kept,
// because it is a decision the person made.
func bindHostFor(host string) string {
	switch host {
	case "", "127.0.0.1", "::1", "localhost":
		return ""
	}
	return host
}
