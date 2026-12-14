package vm

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/opencharly/sdk/vmshared"
	"github.com/opencharly/spec/spec"
)

// vm_clone_test.go — the clone build path (source.kind == "clone").
//
// BuildClone is the VM-on-VM primitive: it materializes a fresh per-VM qcow2
// with the parent snapshot's external disk as backing chain, bumps the parent
// snapshot's refcount, and regenerates the cloud-init seed ISO with a fresh
// instance-id. These tests exercise the guards that keep a malformed clone
// declaration from failing deep inside qemu-img.

// makeSnapshotChain builds a real two-layer qcow2 chain (base + snapshot
// overlay) in a temp dir and returns the snapshot entry pointing at the overlay.
// The base's mtime is set to baseMtime; the snapshot's Created is set to
// snapCreated — the two knobs the staleness guard compares.
func makeSnapshotChain(t *testing.T, baseMtime, snapCreated time.Time) *vmshared.SnapshotEntry {
	t.Helper()
	dir := t.TempDir()
	base := filepath.Join(dir, "base.qcow2")
	snap := filepath.Join(dir, "snap.qcow2")
	for _, p := range []string{base, snap} {
		cmd := exec.Command("qemu-img", "create", "-f", "qcow2", p, "1G")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("qemu-img create %s: %v (%s)", p, err, out)
		}
	}
	// Re-create the snapshot as an overlay on the base (a plain create has no
	// backing; the guard walks the chain, so the overlay must reference it).
	_ = os.Remove(snap)
	cmd := exec.Command("qemu-img", "create", "-f", "qcow2", "-F", "qcow2", "-b", base, snap)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("qemu-img create overlay: %v (%s)", err, out)
	}
	if err := os.Chtimes(base, baseMtime, baseMtime); err != nil {
		t.Fatalf("set base mtime: %v", err)
	}
	return &vmshared.SnapshotEntry{
		Name:     "golden",
		Mode:     "external",
		DiskPath: snap,
		Created:  snapCreated.Format(time.RFC3339),
	}
}

// TestSnapshotBackingStale_DetectsRebuiltBase is the R1 regression gate for the
// grub-rescue stall: a snapshot whose backing base was rebuilt AFTER capture is
// stale and must be reported. The witness: base mtime AFTER the snapshot's
// Created → the guard names the base; base mtime BEFORE the snapshot's Created
// → the guard reports fresh ("").
func TestSnapshotBackingStale_DetectsRebuiltBase(t *testing.T) {
	needTool(t, "qemu-img")
	now := time.Now()
	// Stale: the base was rebuilt after the snapshot was captured.
	stale := makeSnapshotChain(t, now.Add(-time.Minute), now.Add(-time.Hour))
	got, err := snapshotBackingStale(stale)
	if err != nil {
		t.Fatalf("snapshotBackingStale: %v", err)
	}
	if got == "" {
		t.Fatal("a snapshot whose backing base was rebuilt after capture must be reported stale")
	}
	if !strings.HasSuffix(got, "base.qcow2") {
		t.Fatalf("the stale backing file must be named; got %q", got)
	}

	// Fresh: the base predates the snapshot.
	fresh := makeSnapshotChain(t, now.Add(-time.Hour), now.Add(-time.Minute))
	got, err = snapshotBackingStale(fresh)
	if err != nil {
		t.Fatalf("snapshotBackingStale (fresh): %v", err)
	}
	if got != "" {
		t.Fatalf("a snapshot whose backing base predates capture must be fresh; got stale %q", got)
	}
}

// TestSnapshotBackingStale_SameSecondWriteIsNotStale is the precision regression
// gate: the registry stores Created at RFC3339 SECOND precision, but the disk's
// capture-finalization write can land sub-second after that timestamp (e.g. the
// base mtime is 03:17:07.364Z while Created is 03:17:07Z). A same-second write
// must NOT trip the guard — only a genuinely later rebuild (a later second) is
// stale. This is the exact false-STALE the check-instrument-omarchy-vm bed hit
// after a fresh golden re-capture.
func TestSnapshotBackingStale_SameSecondWriteIsNotStale(t *testing.T) {
	needTool(t, "qemu-img")
	now := time.Now().UTC().Truncate(time.Second)
	// The base's final write lands 364ms AFTER the second-truncated Created —
	// the same second, so the snapshot is valid and must be reported fresh.
	baseMtime := now.Add(364 * time.Millisecond)
	entry := makeSnapshotChain(t, baseMtime, now)
	got, err := snapshotBackingStale(entry)
	if err != nil {
		t.Fatalf("snapshotBackingStale: %v", err)
	}
	if got != "" {
		t.Fatalf("a same-second capture-finalization write must be fresh; got stale %q", got)
	}

	// Control: a write in a LATER second is genuinely stale and must trip.
	entry2 := makeSnapshotChain(t, now.Add(time.Second+time.Millisecond), now)
	got, err = snapshotBackingStale(entry2)
	if err != nil {
		t.Fatalf("snapshotBackingStale (later second): %v", err)
	}
	if got == "" {
		t.Fatal("a backing write in a later second must be reported stale")
	}
}

// cloneSpec builds a minimal clone VmSpec. The parent snapshot need not exist
// for the guard tests below — they fail before any registry lookup.
func cloneSpec() *VmSpec {
	s := &VmSpec{}
	s.Source.Kind = "clone"
	s.Source.FromVm = "base-vm"
	s.Source.FromSnapshot = "golden"
	s.DiskSize = "20G"
	return s
}

// The kind guard. Every sibling engine has one, and it is what keeps a dispatch
// bug from silently building the wrong thing.
func TestBuildClone_WrongSourceKindIsRejected(t *testing.T) {
	s := cloneSpec()
	s.Source.Kind = "cloud_image"
	err := BuildClone("clone-vm", s, t.TempDir(), t.TempDir())
	if err == nil {
		t.Fatal("BuildClone must reject a non-clone source.kind")
	}
	if !strings.Contains(err.Error(), "want clone") {
		t.Fatalf("the error must name the expected kind; got: %v", err)
	}
}

// A clone declaration without from_vm is a malformed entity — refuse at the
// top of the build, not after a registry lookup.
func TestBuildClone_RequiresFromVm(t *testing.T) {
	s := cloneSpec()
	s.Source.FromVm = ""
	err := BuildClone("clone-vm", s, t.TempDir(), t.TempDir())
	if err == nil {
		t.Fatal("a clone without source.from_vm must be rejected")
	}
	if !strings.Contains(err.Error(), "from_vm") {
		t.Fatalf("the error must name the missing field; got: %v", err)
	}
}

// A clone declaration without from_snapshot is a malformed entity — the whole
// point of the clone source is that the base is a NAMED snapshot, so an
// unnamed base is an author-time error.
func TestBuildClone_RequiresFromSnapshot(t *testing.T) {
	s := cloneSpec()
	s.Source.FromSnapshot = ""
	err := BuildClone("clone-vm", s, t.TempDir(), t.TempDir())
	if err == nil {
		t.Fatal("a clone without source.from_snapshot must be rejected")
	}
	if !strings.Contains(err.Error(), "from_snapshot") {
		t.Fatalf("the error must name the missing field; got: %v", err)
	}
}

// The build dispatch enumerates the SUPPORTED entity source kinds in knownVmSourceKinds
// for the unsupported-kind error message. clone is NOT a source kind since the entity
// arm retired (Cutover A addendum Phase 3): the clone is the DEPLOY-DRIVEN drive
// (from: name:tag → from_snapshot). An entity with source.kind: clone now errors loudly
// in the resolve switch (the retirement message), never dispatches.
func TestKnownVmSourceKinds_ExcludesClone(t *testing.T) {
	if slices.Contains(knownVmSourceKinds, "clone") {
		t.Fatalf("knownVmSourceKinds must NOT include %q (the entity clone arm is retired; the clone is the deploy-driven from: name:tag drive); got %v", "clone", knownVmSourceKinds)
	}
	if !slices.Contains(knownVmSourceKinds, "cloud_image") {
		t.Fatalf("knownVmSourceKinds must still include cloud_image; got %v", knownVmSourceKinds)
	}
}

// declaredSnapshotsToCapture is the idempotent-capture decision behind
// `charly vm snapshot capture-declared`: a declared snapshot already present
// in the registry is skipped (the existing baseline is kept), so a re-run is a
// no-op. This is the pure logic the command's registry lookup feeds.
func TestDeclaredSnapshotsToCapture(t *testing.T) {
	declared := []spec.VmSnapshot{
		{Name: "golden"},
		{Name: "baseline"},
		{Name: "fresh"},
	}
	existing := map[string]bool{"golden": true, "baseline": true}
	lookup := func(name string) error {
		if existing[name] {
			return nil
		}
		return fmt.Errorf("not found")
	}

	todo, skipped := declaredSnapshotsToCapture(declared, lookup)
	if len(todo) != 1 || todo[0].Name != "fresh" {
		t.Fatalf("only the not-yet-captured snapshot should be todo; got %+v", todo)
	}
	if len(skipped) != 2 || skipped[0].Name != "golden" || skipped[1].Name != "baseline" {
		t.Fatalf("the already-captured snapshots must be reported as skipped; got %+v", skipped)
	}

	// All captured → nothing to do (idempotent re-run), everything skipped.
	all, allSkipped := declaredSnapshotsToCapture(declared, func(string) error { return nil })
	if len(all) != 0 || len(allSkipped) != len(declared) {
		t.Fatalf("a re-run with every snapshot captured must be a no-op; todo=%+v skipped=%+v", all, allSkipped)
	}

	// None captured → everything is todo, nothing skipped.
	none, noneSkipped := declaredSnapshotsToCapture(declared, func(string) error { return fmt.Errorf("missing") })
	if len(none) != len(declared) || len(noneSkipped) != 0 {
		t.Fatalf("with no snapshots captured, every declared snapshot must be todo; todo=%+v skipped=%+v", none, noneSkipped)
	}
}

// cloneDiskFresh is the idempotent-skip gate behind the from: name:tag drive:
// a target that ALREADY materializes the resolved snapshot must keep its shared
// child untouched — rebuilding it is the overlapping-lanes "Failed to get write
// lock" clobber. The gate is also what makes a re-captured snapshot reach NEW
// clones while existing clones keep reading the snapshot they were linked to.
func TestCloneDiskFresh(t *testing.T) {
	needTool(t, "qemu-img")
	dir := t.TempDir()
	snap := filepath.Join(dir, "snap.qcow2")
	if out, err := exec.Command("qemu-img", "create", "-f", "qcow2", snap, "64M").CombinedOutput(); err != nil {
		t.Fatalf("qemu-img create snap: %v (%s)", err, out)
	}

	// A missing target is NOT fresh — the first build must create.
	missing := filepath.Join(dir, "missing.qcow2")
	if fresh, err := cloneDiskFresh(missing, snap); err != nil || fresh {
		t.Fatalf("missing overlay: want (false, nil), got (%v, %v)", fresh, err)
	}

	// A fresh overlay over the snapshot store disk IS fresh (skip the rebuild).
	clone := filepath.Join(dir, "clone.qcow2")
	if err := qemuImgCreateOverlay(snap, clone); err != nil {
		t.Fatalf("create overlay: %v", err)
	}
	if fresh, err := cloneDiskFresh(clone, snap); err != nil || !fresh {
		t.Fatalf("fresh overlay: want (true, nil), got (%v, %v)", fresh, err)
	}

	// A snapshot RE-CAPTURED after the overlay was created (later mtime at the
	// same store path) is NOT fresh — new clones must pick up the new content.
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(snap, future, future); err != nil {
		t.Fatalf("touch snapshot disk: %v", err)
	}
	if fresh, err := cloneDiskFresh(clone, snap); err != nil || fresh {
		t.Fatalf("re-captured snapshot: want (false, nil), got (%v, %v)", fresh, err)
	}

	// An overlay whose backing is a DIFFERENT disk is never assumed fresh.
	other := filepath.Join(dir, "other.qcow2")
	if err := qemuImgCreateOverlay(snap, other); err != nil {
		t.Fatalf("create other overlay: %v", err)
	}
	unrelated := filepath.Join(dir, "unrelated.qcow2")
	if err := qemuImgCreateOverlay(snap, unrelated); err != nil {
		t.Fatalf("create unrelated: %v", err)
	}
	if fresh, err := cloneDiskFresh(other, unrelated); err != nil || fresh {
		t.Fatalf("wrong backing: want (false, nil), got (%v, %v)", fresh, err)
	}

	// A LIVE overlay (guest writes made it newer than the snapshot disk) stays
	// fresh: the snapshot predates it, so a rebuild would clobber a live disk.
	older := time.Now().Add(-time.Hour)
	if err := os.Chtimes(snap, older, older); err != nil {
		t.Fatalf("backdate snapshot disk: %v", err)
	}
	if fresh, err := cloneDiskFresh(clone, snap); err != nil || !fresh {
		t.Fatalf("live overlay: want (true, nil), got (%v, %v)", fresh, err)
	}
}

// TestBuildClone_SecondBuildSkipsOverlayCreate is the race regression gate: two
// overlapping from: name:tag lanes building the SAME clone entity must NOT both
// rewrite <vm.image_dir>/<entity>/disk.qcow2 (the configurable disk root, default
// "image"; sdk#259) — the second build must skip the overlay create (leaving the
// shared child untouched) instead of clobbering it into the sibling lane's live
// domain. The snapshot refcount still goes up per build: every lane holds a live
// reference until its destroy decrements.
func TestBuildClone_SecondBuildSkipsOverlayCreate(t *testing.T) {
	needTool(t, "qemu-img")
	stateRoot := t.TempDir()
	t.Setenv(vmshared.VmStateDirEnv, stateRoot)
	t.Chdir(t.TempDir())

	// The snapshot store: base-vm's registry + the golden EXTERNAL disk
	// (snapshots/golden/disk.qcow2 — the SNAPSHOT STORE path the drive resolves
	// its backing to, never the golden's live output disk).
	snapPath := filepath.Join(stateRoot, "charly-base-vm", "snapshots", "golden", "disk.qcow2")
	if err := os.MkdirAll(filepath.Dir(snapPath), 0o755); err != nil {
		t.Fatalf("mkdir snapshot store: %v", err)
	}
	if out, err := exec.Command("qemu-img", "create", "-f", "qcow2", snapPath, "64M").CombinedOutput(); err != nil {
		t.Fatalf("create golden snapshot disk: %v (%s)", err, out)
	}
	reg := &vmshared.SnapshotRegistry{Version: 1, Snapshots: map[string]*vmshared.SnapshotEntry{
		"golden": {
			Name: "golden", Mode: "external", LibvirtName: "golden",
			DiskPath: snapPath, Created: time.Now().UTC().Format(time.RFC3339),
		},
	}}
	data, err := json.Marshal(reg)
	if err != nil {
		t.Fatalf("marshal registry: %v", err)
	}
	regPath := filepath.Join(stateRoot, "charly-base-vm", "snapshots", "registry.json")
	if err := os.WriteFile(regPath, data, 0o644); err != nil {
		t.Fatalf("write registry: %v", err)
	}

	s := cloneSpec() // kind=clone, from_vm=base-vm, from_snapshot=golden
	if err := BuildClone("clone-vm", s, stateRoot, stateRoot); err != nil {
		t.Fatalf("first BuildClone: %v", err)
	}
	cloneDir, _ := vmDiskDir("clone-vm")
	disk := filepath.Join(cloneDir, "disk.qcow2")
	fi1, err := os.Stat(disk)
	if err != nil {
		t.Fatalf("stat clone disk: %v", err)
	}
	// The overlay must back onto the SNAPSHOT STORE disk (read-only), never the
	// golden's live output disk.
	info, err := exec.Command("qemu-img", "info", "--output=json", disk).Output()
	if err != nil {
		t.Fatalf("qemu-img info clone disk: %v", err)
	}
	var infoParsed struct {
		FullBacking string `json:"full-backing-filename"`
	}
	if err := json.Unmarshal(info, &infoParsed); err != nil {
		t.Fatalf("parse qemu-img info: %v", err)
	}
	if filepath.Clean(infoParsed.FullBacking) != filepath.Clean(snapPath) {
		t.Fatalf("clone overlay must back onto the snapshot store disk %s; got %q", snapPath, infoParsed.FullBacking)
	}

	// Second build (the overlapping lane): must SKIP the overlay create — the
	// file must be byte-touch-identical, so a rewrite (mtime change) is a fail.
	time.Sleep(1100 * time.Millisecond) // a rewrite would visibly change mtime
	if err := BuildClone("clone-vm", s, stateRoot, stateRoot); err != nil {
		t.Fatalf("second BuildClone: %v", err)
	}
	fi2, err := os.Stat(disk)
	if err != nil {
		t.Fatalf("stat clone disk after second build: %v", err)
	}
	if !fi2.ModTime().Equal(fi1.ModTime()) {
		t.Fatalf("second build REWROTE the shared clone overlay (mtime %v -> %v) — the overlapping-lanes race", fi1.ModTime(), fi2.ModTime())
	}

	// Refcount: every build (lane) holds a reference on the snapshot; deletion
	// must refuse while ANY clone depends on it.
	entry, err := vmshared.LookupSnapshot("base-vm", "golden")
	if err != nil {
		t.Fatalf("lookup snapshot: %v", err)
	}
	if entry.Refcount != 2 {
		t.Fatalf("two builds must hold refcount 2 (delete refuses while > 0); got %d", entry.Refcount)
	}
	if err := vmshared.DeleteSnapshot(vmshared.SnapshotDeleteOpts{VmName: "base-vm", SnapName: "golden"}); err == nil {
		t.Fatal("snapshot deletion must refuse while the clones reference it")
	}
	// After both lanes tear down, the snapshot is deletable again.
	if err := vmshared.DecrementSnapshotRefcount("base-vm", "golden"); err != nil {
		t.Fatalf("decrement 1: %v", err)
	}
	if err := vmshared.DecrementSnapshotRefcount("base-vm", "golden"); err != nil {
		t.Fatalf("decrement 2: %v", err)
	}
	if err := vmshared.DeleteSnapshot(vmshared.SnapshotDeleteOpts{VmName: "base-vm", SnapName: "golden"}); err != nil {
		t.Fatalf("snapshot must be deletable once the last clone is gone: %v", err)
	}
}
