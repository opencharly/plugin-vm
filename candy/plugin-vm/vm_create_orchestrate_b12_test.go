package vm

import (
	"testing"

	"github.com/opencharly/spec/spec"
)

// TestShouldRepackIsoAnswersSkipsGoldenClone gates the golden-clone iso re-pack skip
// (B12): shouldRepackIsoAnswers with a golden-clone disk (isGoldenClone=true) + an iso
// source + perDomain + a seed path must return FALSE (the re-pack is skipped). Removing
// the && !isGoldenClone clause from shouldRepackIsoAnswers makes this case return TRUE
// -> this test FAILS.
func TestShouldRepackIsoAnswersSkipsGoldenClone(t *testing.T) {
	// An UNATTENDED iso spec (it authors source.installer) is the re-pack case.
	unattended := &VmSpec{Source: VmSource{Kind: "iso", Installer: &spec.VmInstaller{Password_hash: "$6$x$y"}}}
	if shouldRepackIsoAnswers(unattended, true, "/some/seed.iso", true) {
		t.Fatal("golden clone must SKIP the iso answers re-pack")
	}
	// Control: a plain (non-clone) disk must re-pack.
	if !shouldRepackIsoAnswers(unattended, true, "/some/seed.iso", false) {
		t.Fatal("a plain disk must re-pack the iso answers")
	}
	// A CONSOLE-mode iso spec (no source.installer) has NO answers volume, so the
	// re-pack must be SKIPPED — RepackPerDomainSeed would fail looking for a seed
	// sidecar the console build never wrote. Removing the isoConsoleMode gate makes
	// this return TRUE -> FAIL.
	con := &VmSpec{Source: VmSource{Kind: "iso"}}
	if shouldRepackIsoAnswers(con, true, "/some/seed.iso", false) {
		t.Fatal("a console-mode iso VM must SKIP the iso answers re-pack (no seed exists)")
	}
}

// TestNeedsPerDomainSeedGatesGoldenClone gates the golden-clone per-domain seed
// regeneration: a from:name:tag golden clone (the disk's backing file marks it) needs
// the per-domain seed even though the spec resolves to the iso entity — the clone is
// POST-INSTALL and must get the DOMAIN's key injection (the iso answers re-pack is
// skipped separately). Removing the || isGoldenClone clause from needsPerDomainSeed
// makes the golden-clone case return FALSE -> this test FAILS.
func TestNeedsPerDomainSeedGatesGoldenClone(t *testing.T) {
	iso := &VmSpec{Source: VmSource{Kind: "iso"}}
	if !needsPerDomainSeed(iso, true) {
		t.Fatal("a golden clone must regenerate the per-domain seed")
	}
	if needsPerDomainSeed(iso, false) {
		t.Fatal("a plain iso install must NOT regenerate the cloud-init seed (the answers re-pack covers it)")
	}
	if !needsPerDomainSeed(&VmSpec{Source: VmSource{Kind: "cloud_image"}}, false) {
		t.Fatal("cloud_image always regenerates the per-domain seed")
	}
	if !needsPerDomainSeed(&VmSpec{Source: VmSource{Kind: "clone"}}, false) {
		t.Fatal("clone always regenerates the per-domain seed")
	}
}

// TestPerDomainSeedISOAttachesABootstrapSeed pins opencharly/plugin-vm#115: a deployed
// bootstrap VM that declares cloud_init gets its OWN seed, like a cloud_image VM, and
// needsPerDomainSeed regenerates it. Removing the bootstrap arm from perDomainSeedISO
// returns "" -> this test FAILS, and the deployed domain boots with no cloud-init
// datasource.
func TestPerDomainSeedISOAttachesABootstrapSeed(t *testing.T) {
	const stateDir = "/state/charly-check-fedora-dnf-vm"
	withCloudInit := &VmSpec{Source: VmSource{Kind: "bootstrap"}, CloudInit: &VmCloudInit{}}
	if got := perDomainSeedISO(withCloudInit, stateDir); got != stateDir+"/seed.iso" {
		t.Fatalf("perDomainSeedISO(bootstrap with cloud_init) = %q, want the domain's own seed %q", got, stateDir+"/seed.iso")
	}
	if !needsPerDomainSeed(withCloudInit, false) {
		t.Fatal("a bootstrap VM's per-domain seed must be regenerated for the domain")
	}
	// Its ssh key rides SMBIOS credentials, so a bootstrap VM without cloud_init gets no
	// seed: a domain must never reference a seed.iso nothing renders.
	if got := perDomainSeedISO(&VmSpec{Source: VmSource{Kind: "bootstrap"}}, stateDir); got != "" {
		t.Fatalf("perDomainSeedISO(bootstrap without cloud_init) = %q, want no seed", got)
	}
	// …and the create renders none for it: needsPerDomainSeed and perDomainSeedISO answer the
	// same predicate (bootstrapSeeded), so a domain is never rendered a seed it does not attach.
	if needsPerDomainSeed(&VmSpec{Source: VmSource{Kind: "bootstrap"}}, false) {
		t.Fatal("needsPerDomainSeed(bootstrap without cloud_init) = true, want false: no seed is attached, so none is rendered")
	}
	// Controls: the kinds that had an arm before keep it.
	if got := perDomainSeedISO(&VmSpec{Source: VmSource{Kind: "cloud_image"}, CloudInit: &VmCloudInit{}}, stateDir); got == "" {
		t.Fatal("cloud_image with cloud_init lost its per-domain seed")
	}
	if got := perDomainSeedISO(&VmSpec{Source: VmSource{Kind: "clone"}}, stateDir); got == "" {
		t.Fatal("clone lost its per-domain seed")
	}
}
