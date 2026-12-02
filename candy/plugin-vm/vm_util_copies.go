package vm

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/opencharly/spec/spec"
)

// vm_util_copies.go — small pure host helpers the moved VM CLI handlers reference by their former core
// short names. These carry NO core coupling (they read the resolved spec / the host env / pure paths),
// so they are copied verbatim from core rather than routed through a seam (the vm_phaseA_shims trivia
// line — below the bar for cross-module export). The guest's host ports are NOT here: they are the
// deployment's publications, realized by vm_publish.go through the one sdk resolver.

// UnifiedFileName is the project config filename ("charly.yml") — kit owns the one copy.
const UnifiedFileName = spec.UnifiedFileName

// resolveVmSshUser picks the guest SSH user from the resolved spec (verbatim from core).
func resolveVmSshUser(spec *VmSpec) string {
	if spec.SSH != nil && spec.SSH.User != "" {
		return spec.SSH.User
	}
	if spec.Source.BaseUser != "" {
		return spec.Source.BaseUser
	}
	if spec.Source.Kind == "bootc" {
		return "root"
	}
	return ""
}

// hostArchRuntime maps GOARCH to the libvirt/qemu arch string (verbatim from core).
func hostArchRuntime() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x86_64"
	case "arm64":
		return "aarch64"
	default:
		return runtime.GOARCH
	}
}

// substTilde expands a leading ~ against home (verbatim from core).
func substTilde(p, home string) string {
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") {
		return filepath.Join(home, p[2:])
	}
	return p
}

// expandHostPath resolves a leading ~ against the host home (verbatim from core).
func expandHostPath(p string) (string, error) {
	if p == "" {
		return "", errors.New("empty path")
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve ~ in %q: %w", p, err)
		}
		if p == "~" {
			return home, nil
		}
		return filepath.Join(home, p[2:]), nil
	}
	return p, nil
}

// memlockUnlimited reports whether a hard RLIMIT_MEMLOCK is effectively unlimited (verbatim from core).
func memlockUnlimited(hard uint64) bool { return hard >= 1<<62 }
