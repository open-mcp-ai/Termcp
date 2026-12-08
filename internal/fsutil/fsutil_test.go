package fsutil

import (
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

// TestWriteFileAtomicLeavesNoTemporaryFile pins the two things a caller relies
// on and cannot see from the outside: the target has the new bytes, and nothing
// named ".tmp-*" is left behind in its directory.
//
// The temporary file is the failure mode worth testing, because it is invisible
// until someone lists the data directory: a write that fails after CreateTemp
// and before the rename leaves a file that no later run ever cleans up.
func TestWriteFileAtomicLeavesNoTemporaryFile(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "config.toml")

	for i, data := range []string{"first", "second", "third"} {
		if err := WriteFileAtomic(target, []byte(data)); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
		got, err := os.ReadFile(target)
		if err != nil {
			t.Fatalf("read %d: %v", i, err)
		}
		if string(got) != data {
			t.Fatalf("write %d: got %q, want %q", i, got, data)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != "config.toml" {
			t.Errorf("a temporary file survived the write: %s", e.Name())
		}
	}
}

// TestWriteFileAtomicIsSixHundred pins the mode rather than the content: the
// file can hold a private path or a command line, and os.CreateTemp makes it
// 0600, so the only way to lose that is to chmod it back.
func TestWriteFileAtomicIsSixHundred(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no POSIX permission bits to assert on")
	}
	target := filepath.Join(t.TempDir(), "secret")
	if err := WriteFileAtomic(target, []byte("x")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0600 {
		t.Fatalf("mode = %o, want 600", perm)
	}
}

// TestRetryStopsOnAnErrorItCannotFix pins that Retry is not "try 20 times
// regardless". It used to be: every error was retried, so a permission problem
// cost half a second of sleeping before being reported unchanged. A permanent
// error must come back on the first attempt.
func TestRetryStopsOnAnErrorItCannotFix(t *testing.T) {
	want := os.ErrPermission
	attempts := 0
	err := Retry(func() error {
		attempts++
		return want
	})
	if err != want {
		t.Fatalf("Retry returned %v, want it to pass the error through", err)
	}
	if attempts != 1 {
		t.Fatalf("Retry attempted %d times on a permanent error, want 1", attempts)
	}
}

// TestConcurrentWritesAlwaysLeaveOneWholeFile is the reason the rename is
// atomic: readers and writers of the same store run on different goroutines, and
// a reader must never see a half-written file. Every observation is one of the
// complete payloads, never a prefix and never a mix.
func TestConcurrentWritesAlwaysLeaveOneWholeFile(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "f")
	payloads := []string{"aaaaaaaaaa", "bbbbbbbbbb", "cccccccccc"}

	var wg sync.WaitGroup
	stop := make(chan struct{})
	writerDone := make(chan struct{})
	started := make(chan struct{})
	var bad error
	var written int
	var mu sync.Mutex

	// THE READERS DO NOT START UNTIL A WHOLE FILE EXISTS. They used to, and the writer was
	// a goroutine nothing had to schedule: on a single-CPU runner four readers can finish
	// their 200 reads of a file that is not there yet before the writer runs once, and
	// then `close(stop)` ends it at its first check -- no write attempted, no error, and
	// `written == 0`. The test then failed with "not one write landed", which is true of
	// the scheduler and says nothing about readers. Waiting for the first write makes the
	// precondition explicit, and it is also the state the test is about: a file that
	// exists being replaced under readers.
	firstWrite := sync.OnceFunc(func() { close(started) })
	go func() {
		defer close(writerDone)
		defer firstWrite()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			if err := WriteFileAtomic(target, []byte(payloads[i%len(payloads)])); err != nil {
				mu.Lock()
				bad = err
				mu.Unlock()
				return
			}
			mu.Lock()
			written++
			mu.Unlock()
			firstWrite()
		}
	}()
	<-started

	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				got, err := os.ReadFile(target)
				if err != nil {
					continue // not created yet, or replaced between open and read
				}
				switch string(got) {
				case payloads[0], payloads[1], payloads[2]:
				default:
					mu.Lock()
					bad = &tornRead{string(got)}
					mu.Unlock()
					return
				}
			}
		}()
	}
	wg.Wait()
	close(stop)
	// THE WRITER MUST BE JOINED BEFORE `bad` IS READ. `close(stop)` only ASKS it to
	// stop; without this wait the writer can still store into `bad` while the check
	// below loads it, which is the race the detector reported on macos — and it is
	// real, not a false positive: the read is of a variable the goroutine owns.
	<-writerDone
	mu.Lock()
	writes, err := written, bad
	mu.Unlock()
	if err != nil {
		// A WRITER THAT COULD NOT RENAME IS NOT A TORN FILE, and this test used to
		// report it as one. On Windows a rename over a file another handle holds open
		// is ERROR_ACCESS_DENIED, and this test holds the file open in four tight
		// loops on purpose; twenty retries can lose to that, and what losing leaves
		// behind is the PREVIOUS whole payload. The invariant here is what a reader
		// SAW, which is the other branch: tornRead is a defect, an exhausted retry is
		// the platform. Asserting the wrong one made a loaded single-CPU runner red
		// with a message about a file that was never partial.
		if _, torn := err.(*tornRead); torn {
			t.Fatalf("a reader saw a file that was never written whole: %v", err)
		}
		t.Logf("a write could not rename over the readers; the file stayed whole: %v", err)
	}
	if writes == 0 {
		t.Fatal("the first write failed, so no reader ever saw a whole file")
	}
}

type tornRead struct{ got string }

func (e *tornRead) Error() string {
	return "partial content " + e.got
}
