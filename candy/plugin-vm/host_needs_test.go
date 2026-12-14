package vm

import (
	"os/exec"
	"testing"
)

// The tests that drive a real host service or tool skip, visibly, on a host that lacks it
// (D-CODE-5: a live boundary is tested against the real service or skipped visibly).

// needTool skips the test unless one of the named executables is on PATH.
func needTool(t *testing.T, names ...string) {
	t.Helper()
	for _, name := range names {
		if _, err := exec.LookPath(name); err == nil {
			return
		}
	}
	t.Skipf("needs one of %q on PATH", names)
}

// needLibvirtSession skips the test unless a libvirt session daemon socket exists.
func needLibvirtSession(t *testing.T) {
	t.Helper()
	if libvirtSessionSocket() == "" {
		t.Skip("needs a libvirt session daemon (qemu:///session)")
	}
}
