package mcpbridge

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// argv parsing
// ---------------------------------------------------------------------------

// The argv is what a template's fields are rendered into, so it has to accept
// the shapes the template can produce: one URL, then any number of headers.
func TestParseArgs(t *testing.T) {
	tests := []struct {
		name    string
		argv    []string
		wantURL string
		wantSSE bool
		wantHdr map[string]string
		wantErr string
	}{
		{
			name:    "url only",
			argv:    []string{"https://mcp.example.com/mcp"},
			wantURL: "https://mcp.example.com/mcp",
		},
		{
			name:    "sse by path suffix",
			argv:    []string{"https://mcp.example.com/sse"},
			wantURL: "https://mcp.example.com/sse",
			wantSSE: true,
		},
		{
			name:    "sse with a query still reads the path",
			argv:    []string{"https://mcp.example.com/sse?tenant=1"},
			wantURL: "https://mcp.example.com/sse?tenant=1",
			wantSSE: true,
		},
		{
			name:    "a path that merely contains sse is not sse",
			argv:    []string{"https://mcp.example.com/asset"},
			wantURL: "https://mcp.example.com/asset",
		},
		{
			name:    "separate header flag",
			argv:    []string{"https://x/mcp", "--header", "X-Api-Key=sekrit"},
			wantURL: "https://x/mcp",
			wantHdr: map[string]string{"X-Api-Key": "sekrit"},
		},
		{
			name:    "joined header flag",
			argv:    []string{"--header=X-Api-Key=sekrit", "https://x/mcp"},
			wantURL: "https://x/mcp",
			wantHdr: map[string]string{"X-Api-Key": "sekrit"},
		},
		{
			name:    "several headers",
			argv:    []string{"https://x/mcp", "--header", "A=1", "--header", "B=2"},
			wantURL: "https://x/mcp",
			wantHdr: map[string]string{"A": "1", "B": "2"},
		},
		{
			name:    "a value may contain an equals",
			argv:    []string{"https://x/mcp", "--header", "A=b=c"},
			wantURL: "https://x/mcp",
			wantHdr: map[string]string{"A": "b=c"},
		},
		{
			name:    "a value keeps its own spaces",
			argv:    []string{"https://x/mcp", "--header", "A= padded "},
			wantURL: "https://x/mcp",
			wantHdr: map[string]string{"A": " padded "},
		},
		{name: "no url", argv: []string{"--header", "A=1"}, wantErr: "endpoint URL is required"},
		{name: "two urls", argv: []string{"https://x/mcp", "https://y/mcp"}, wantErr: "extra argument"},
		{name: "unknown flag", argv: []string{"https://x/mcp", "--verbose"}, wantErr: "unknown argument"},
		{name: "header with no value", argv: []string{"https://x/mcp", "--header", "novalue"}, wantErr: "Name=Value"},
		{name: "header flag with nothing after it", argv: []string{"https://x/mcp", "--header"}, wantErr: "Name=Value"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := ParseArgs(tc.argv)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want one containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if cfg.URL != tc.wantURL {
				t.Errorf("URL = %q, want %q", cfg.URL, tc.wantURL)
			}
			if cfg.SSE != tc.wantSSE {
				t.Errorf("SSE = %v, want %v", cfg.SSE, tc.wantSSE)
			}
			if len(cfg.Headers) != len(tc.wantHdr) {
				t.Fatalf("headers = %v, want %v", cfg.Headers, tc.wantHdr)
			}
			for name, want := range tc.wantHdr {
				if got := cfg.Headers[name]; got != want {
					t.Errorf("header %q = %q, want %q", name, got, want)
				}
			}
		})
	}
}

// A header the bridge sends has to reach the server on the requests the relay
// makes, not just the first one: a credential that stopped after initialize
// would leave the rest of the conversation unauthenticated.
func TestCommandHandlerSendsHeaders(t *testing.T) {
	baseURL, _ := newMCPEndpoint(t)
	seen := make(chan map[string]string, 16)

	// The endpoint, wrapped so each request reports the headers it carried.
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hdr := map[string]string{":method": r.Method}
		for name, values := range r.Header {
			if len(values) > 0 {
				hdr[name] = values[0]
			}
		}
		select {
		case seen <- hdr:
		default:
		}
		forwardTo(t, baseURL, w, r)
	})
	proxy := httptest.NewServer(inner)
	t.Cleanup(proxy.Close)

	out := &syncBuffer{}
	errOut := &syncBuffer{}
	in := strings.NewReader(initMessage + "\n" +
		`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}` + "\n")

	code := CommandHandler(context.Background(), in, out, errOut,
		[]string{proxy.URL + "/stream", "--header", "X-Api-Key=sekrit"}, nil)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr: %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), `"tools"`) {
		t.Errorf("tools/list reply missing from stdout: %s", out.String())
	}

	// Every recorded request carried the header, whichever method it used.
	deadline := time.After(2 * time.Second)
	requests := 0
	for {
		select {
		case hdr := <-seen:
			requests++
			if hdr["X-Api-Key"] != "sekrit" {
				t.Fatalf("request without the configured header (method %s): %v", hdr[":method"], hdr)
			}
		case <-deadline:
			if requests == 0 {
				t.Fatal("the relay made no request through the proxy")
			}
			return
		}
	}
}

// forwardTo relays one proxied request to the real endpoint. The test only
// needs the headers, but the relay still needs a working server, so the request
// is replayed verbatim.
func forwardTo(t *testing.T, baseURL string, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	req, err := http.NewRequestWithContext(r.Context(), r.Method, baseURL+r.URL.Path, r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	req.Header = r.Header.Clone()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	for name, values := range resp.Header {
		for _, v := range values {
			w.Header().Add(name, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}
