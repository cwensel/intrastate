package accessor_test

import (
	"syscall"
	"testing"
)

// ufImmutable is darwin's UF_IMMUTABLE from <sys/stat.h>; the syscall
// package exports Chflags but not the flag.
const ufImmutable = 0x00000002

// makeImmutable sets the user immutable flag on path, so a rename over it
// fails with EPERM while its directory still admits a staged file. The
// flag is cleared on cleanup, before the temp directory is removed.
func makeImmutable(t *testing.T, path string) {
	t.Helper()

	if err := syscall.Chflags(path, ufImmutable); err != nil {
		t.Skipf("cannot set the immutable flag on %s: %v", path, err)
	}
	t.Cleanup(func() { _ = syscall.Chflags(path, 0) })
}
