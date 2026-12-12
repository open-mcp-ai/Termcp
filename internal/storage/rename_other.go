//go:build !windows

package storage

import (
	"errors"
	"syscall"
	"time"
)

// renameAttempts and renameBackoff configure the bounded retry shared by renameOver
// and removeAllRetrying. On POSIX the retry exists but can never trigger: renaming over
// an open file and unlinking one succeed, so the first attempt returns and nothing is
// ever waited out. The single attempt and the zero backoff are what guarantee that - a
// shared budget here would add latency to every write on the two platforms that never
// needed it.
//
// removeAttempts and removeBackoff shape removeAllRetrying. They are declared on both
// platforms because the loop that reads them is not built per-OS: leaving them in the
// Windows file alone broke every POSIX build, which is how CI found it and a Windows
// checkout never could.
// THE BACKOFFS ARE TYPED time.Duration ON BOTH PLATFORMS, and that is not decoration.
// The loop that reads them is shared, so `wait := renameBackoff << attempt` has to
// have the same type wherever it is compiled: an untyped 0 here made `wait` an int on
// POSIX while the Windows build made it a Duration, and `time.Sleep(wait)` then
// refused to compile on the two platforms CI runs that a Windows checkout never
// builds. The comment above records the same class of failure once already; the type
// is what stops it recurring.
const (
	renameAttempts   = 1
	renameBackoff    = time.Duration(0)
	renameBackoffMax = time.Duration(0)

	removeAttempts = 1
	removeBackoff  = time.Duration(0)

	// The reader's budget is here for the same reason the others are: the loop that reads
	// it is not built per-OS.
	readManifestAttempts   = 1
	readManifestBackoff    = time.Duration(0)
	readManifestBackoffMax = time.Duration(0)
)

// isSharingViolation is always false on POSIX: there is no "the target is busy"
// failure to recover from, so no error is retried and a real one (a missing
// directory, a full disk) reaches the caller immediately.
func isSharingViolation(error) bool { return false }

// isTemporaryLockFailure names the one removal error POSIX can report for a file that
// is still open elsewhere: NFS replaces it with a silly-rename entry (.nfsXXXX) that
// outlives the unlink, so the parent's rmdir sees ENOTEMPTY and the tree is not gone
// yet. Retrying is correct there for the same reason it is on Windows - the entry
// disappears when the last handle closes - and no other error qualifies.
func isTemporaryLockFailure(err error) bool {
	return errors.Is(err, syscall.ENOTEMPTY)
}
