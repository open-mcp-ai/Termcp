package sftp

import (
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	pkgsftp "github.com/pkg/sftp"
)

type transferCommands struct {
	pkgsftp.FileCmder
	failRetry         bool
	installs, backups atomic.Int32
}

func (c *transferCommands) Filecmd(r *pkgsftp.Request) error {
	if r.Method == "Rename" {
		switch {
		case r.Target == "/dst.termcp-bak":
			c.backups.Add(1)
		case r.Target == "/dst" && r.Filepath != "/dst.termcp-bak":
			// InMemHandler rejects the first rename onto an existing file.
			if c.installs.Add(1) == 2 && c.failRetry {
				return os.ErrPermission
			}
		}
	}
	return c.FileCmder.Filecmd(r)
}

type shortSource struct{ pkgsftp.FileReader }

func (s shortSource) Fileread(r *pkgsftp.Request) (io.ReaderAt, error) {
	f, err := s.FileReader.Fileread(r)
	if err != nil {
		return nil, err
	}
	return io.NewSectionReader(f, 0, 40), nil
}

func transferClient(t *testing.T, h pkgsftp.Handlers) *Client {
	t.Helper()
	a, b := net.Pipe()
	server := pkgsftp.NewRequestServer(a, h)
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Serve() }()
	t.Cleanup(func() { b.Close(); server.Close(); <-done })
	client, err := pkgsftp.NewClientPipe(b, b)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	return &Client{client: client}
}

func seedRemote(t *testing.T, c *Client, path, data string) {
	t.Helper()
	f, err := c.client.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.WriteString(f, data)
	if err := errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
}

func checkRemoteTarget(t *testing.T, c *Client, want string) {
	t.Helper()
	files, err := c.client.ReadDir("/")
	if err != nil || len(files) != 1 || files[0].Name() != "dst" {
		t.Errorf("remote files = %v, %v", files, err)
	}
	f, err := c.client.Open("/dst")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	got, err := io.ReadAll(f)
	if err != nil || string(got) != want {
		t.Fatalf("remote content = %.20q (%d bytes), %v; want %q", got, len(got), err, want)
	}
}

func TestRemoteCommit(t *testing.T) {
	for _, op := range []string{"upload", "replace"} {
		for _, want := range []string{"old", "new"} {
			t.Run(op+"/"+want, func(t *testing.T) {
				h := pkgsftp.InMemHandler()
				cmd := &transferCommands{FileCmder: h.FileCmd, failRetry: want == "old"}
				h.FileCmd = cmd
				c := transferClient(t, h)
				seedRemote(t, c, "/dst", "old")
				var err error
				if op == "upload" {
					src := filepath.Join(t.TempDir(), "src")
					if err := os.WriteFile(src, []byte("new"), 0600); err != nil {
						t.Fatal(err)
					}
					_, err = c.writeFromLocal("/dst", nil, src, 0, 0)
				} else {
					_, err = c.ReplaceInFile("/dst", "old", "new")
				}
				if (err != nil) != cmd.failRetry || cmd.installs.Load() != 2 || cmd.backups.Load() != 1 {
					t.Errorf("installs=%d backups=%d err=%v", cmd.installs.Load(), cmd.backups.Load(), err)
				}
				checkRemoteTarget(t, c, want)
			})
		}
	}
}

func localTarget(t *testing.T, dst string) string {
	t.Helper()
	files, err := os.ReadDir(filepath.Dir(dst))
	if err != nil || len(files) != 1 {
		t.Errorf("local files = %v, %v", files, err)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	return string(got)
}

func TestDownloadConcurrentCommit(t *testing.T) {
	c := transferClient(t, pkgsftp.InMemHandler())
	dst := filepath.Join(t.TempDir(), "dst")
	a, b := strings.Repeat("a", 66000), strings.Repeat("b", 45000)
	seedRemote(t, c, "/a", a)
	seedRemote(t, c, "/b", b)
	// Keep the first part open until the second download commits.
	ready, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 2)
	ctx := t.Context()
	go func() {
		first := true
		_, err := c.ReadToLocalProgress(ctx, "/a", dst, 0, 0, func(int64) {
			if first {
				first = false
				close(ready)
				<-release
			}
		})
		done <- err
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("ended before progress: %v", err)
	case <-time.After(10 * time.Second):
		close(release)
		t.Fatal("no progress")
	}
	go func() {
		_, err := c.ReadToLocalProgress(ctx, "/b", dst, 0, 0, nil)
		close(release)
		done <- err
	}()
	for range 2 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	if got := localTarget(t, dst); got != a && got != b {
		t.Errorf("mixed download (%d bytes)", len(got))
	}
}

func TestDownloadShortCommit(t *testing.T) {
	h := pkgsftp.InMemHandler()
	h.FileGet = shortSource{h.FileGet}
	c := transferClient(t, h)
	seedRemote(t, c, "/src", strings.Repeat("x", 100))
	dst := filepath.Join(t.TempDir(), "dst")
	if err := os.WriteFile(dst, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	n, err := c.ReadToLocalProgress(t.Context(), "/src", dst, 0, 100, nil)
	if n != 40 || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("download = %d, %v", n, err)
	}
	if got := localTarget(t, dst); got != "old" {
		t.Errorf("target = %q", got)
	}
}

func TestUploadShortCommit(t *testing.T) {
	c := transferClient(t, pkgsftp.InMemHandler())
	seedRemote(t, c, "/dst", "old")
	src := filepath.Join(t.TempDir(), "src")
	if err := os.WriteFile(src, make([]byte, 65536), 0600); err != nil {
		t.Fatal(err)
	}
	n, err := c.WriteFromLocalProgress(t.Context(), "/dst", nil, src, 0, 0, func(int64) {
		if err := os.Truncate(src, 0); err != nil {
			t.Fatal(err)
		}
	})
	if n <= 0 || n >= 65536 || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("upload = %d, %v", n, err)
	}
	checkRemoteTarget(t, c, "old")
}

func TestDownloadWindowsCommit(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows drive paths")
	}
	c := transferClient(t, pkgsftp.InMemHandler())
	dst := filepath.Join(t.TempDir(), "dst")
	if len(filepath.VolumeName(dst)) != 2 {
		t.Skip("requires a drive letter")
	}
	msys := "/" + strings.ToLower(dst[:1]) + filepath.ToSlash(dst[2:])
	for i, path := range []string{dst, msys} {
		data := []string{"native", "msys"}[i]
		seedRemote(t, c, "/src", data)
		if _, err := c.ReadToLocalProgress(t.Context(), "/src", path, 0, 0, nil); err != nil {
			t.Fatal(err)
		}
		if localTarget(t, dst) != data {
			t.Fatal("wrong download target")
		}
	}
}

// TestDecodePayloadTrimsTheHexPrefixInHexMode: `--mode hex --data hex:00ff` used to
// answer 500 "hex decode: invalid hex at position 0" — the same request written twice
// was a server error (dogfood round 11). Both spellings now decode to the same bytes.
func TestDecodePayloadTrimsTheHexPrefixInHexMode(t *testing.T) {
	for _, in := range []string{"00ff", "hex:00ff"} {
		got, _, err := DecodePayload(in, "hex")
		if err != nil {
			t.Fatalf("DecodePayload(%q, hex) error: %v", in, err)
		}
		if len(got) != 2 || got[0] != 0x00 || got[1] != 0xff {
			t.Errorf("DecodePayload(%q, hex) = % x, want 00 ff", in, got)
		}
	}
	// TEXT KEEPS ITS PREFIX READING, and raw never looks at it.
	if got, _, err := DecodePayload("hex:4142", "text"); err != nil || string(got) != "AB" {
		t.Errorf("DecodePayload hex:4142 as text = %q, %v; want AB", got, err)
	}
	if got, _, err := DecodePayload("hex:4142", "raw"); err != nil || string(got) != "hex:4142" {
		t.Errorf("DecodePayload hex:4142 as raw = %q, %v; want the characters", got, err)
	}
}
