//go:build !darwin

package accessor_test

import "testing"

// makeImmutable skips off darwin: Linux's immutable attribute needs
// CAP_LINUX_IMMUTABLE, which an unprivileged test run does not hold. The
// macOS CI leg runs the rename-failure case.
func makeImmutable(t *testing.T, _ string) {
	t.Helper()
	t.Skip("the immutable flag is set only on darwin")
}
