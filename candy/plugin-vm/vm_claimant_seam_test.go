package vm

// vm_claimant_seam_test.go — the identity-scoped claimant-resolve seam.
//
// Regression (RCA): MANY deploys share one kind:vm entity (a 16-bed omarchy suite all
// `from: omarchy-vm`), and exactly one carries `requires_exclusive: [nvidia-gpu]`. An
// ENTITY-WIDE claimant scan made every sibling inherit that claim: `check-omarchy-iso-vm`,
// a GPU-free bed, failed `charly vm create` demanding an NVIDIA card present only on the
// hybrid-GPU bed's host. The fix threads the deploy's DOMAIN IDENTITY (the --domain value)
// into spec/deploy.FindVMClaimant so the resolve is scoped to THIS deploy.
//
// These tests pin the SEAM the create/stop/destroy paths share (resolveClaimant):
//   - create  → acquires the lease for the resolved claimant;
//   - stop/destroy → releases it, with the SAME identity (so a sibling's lease is never
//     touched and this deploy's is never leaked).
// They FAIL if resolveClaimant drops the identity (reverting to the entity-wide scan).

import (
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/opencharly/sdk/deploykit"
	"github.com/opencharly/spec/spec"
)

func claimantNode(from string, excl ...string) spec.DeployNode {
	n := spec.DeployNode{From: from}
	n.Descent = &spec.DescentDescriptor{Venue: "ssh", Transport: "ssh"}
	n.RequiresExclusive = excl
	return n
}

// noOverlay is the placement-invariant reader with no per-host overlay — the project tree
// stands alone, which is the case the bug surfaced in.
func noOverlay() (*deploykit.DeployConfig, error) { return nil, nil }

// The bug: an identity-less resolve must NOT hand a GPU-free sibling the hybrid bed's claim.
func TestResolveClaimant_IdentityScopedNotSibling(t *testing.T) {
	project := map[string]DeployNode{
		"check-omarchy-hybrid-gpu-vm": claimantNode("omarchy-vm", "nvidia-gpu"),
		"check-omarchy-iso-vm":        claimantNode("omarchy-vm"),
	}
	if name, _, ok := resolveClaimant(project, "omarchy-vm", "check-omarchy-iso-vm", noOverlay); ok {
		t.Fatalf("the GPU-free iso bed must resolve NO claimant, got %q — the identity was dropped (entity-wide scan)", name)
	}
	name, _, ok := resolveClaimant(project, "omarchy-vm", "check-omarchy-hybrid-gpu-vm", noOverlay)
	if !ok || name != "check-omarchy-hybrid-gpu-vm" {
		t.Fatalf("the hybrid bed must resolve its OWN claim, got name=%q ok=%v", name, ok)
	}
}

// stop/destroy pass the same --domain as create; the resolved claimant is the deploy's OWN
// node, so the release brackets the lease it acquired (never a sibling's).
func TestResolveClaimant_StopDestroySameIdentity(t *testing.T) {
	project := map[string]DeployNode{
		"check-omarchy-hybrid-gpu-vm": claimantNode("omarchy-vm", "nvidia-gpu"),
		"check-omarchy-iso-vm":        claimantNode("omarchy-vm"),
	}
	// The identity a stop/destroy carries is the deploy's domain (bare bed name here).
	createClaim, _, createOK := resolveClaimant(project, "omarchy-vm", "check-omarchy-hybrid-gpu-vm", noOverlay)
	stopClaim, _, stopOK := resolveClaimant(project, "omarchy-vm", "check-omarchy-hybrid-gpu-vm", noOverlay)
	if !createOK || !stopOK || createClaim != stopClaim {
		t.Fatalf("create/stop must resolve the SAME claimant; got create=(%q,%v) stop=(%q,%v)", createClaim, createOK, stopClaim, stopOK)
	}
}

// A per-host overlay's exclusive claim on the SAME identity also resolves (the merge leg of
// the seam), so the identity is honoured through overlay merging — not only the project tree.
func TestResolveClaimant_IdentityThroughOverlay(t *testing.T) {
	overlay := &deploykit.DeployConfig{
		Deploy: map[string]spec.DeployNode{
			"check-omarchy-hybrid-gpu-vm": claimantNode("omarchy-vm", "nvidia-gpu"),
		},
	}
	read := func() (*deploykit.DeployConfig, error) { return overlay, nil }
	name, _, ok := resolveClaimant(nil, "omarchy-vm", "check-omarchy-hybrid-gpu-vm", read)
	if !ok || name != "check-omarchy-hybrid-gpu-vm" {
		t.Fatalf("the overlay's identity-scoped claim must resolve, got name=%q ok=%v", name, ok)
	}
	if _, _, ok := resolveClaimant(nil, "omarchy-vm", "check-omarchy-iso-vm", read); ok {
		t.Fatalf("a different identity must NOT inherit the overlay claim")
	}
}

// TestResolveVmNodes_DeployNodePublishesWhatItProvides pins the D-PUB defect the k3s beds hit: a VM
// deployment WITHOUT an exclusive resource is no claimant, and publishing from the claimant node
// published only `ssh` (its `provide: endpoint` never reached the resolver). The deployment node is
// resolved by identity whatever it requires, from the project tree merged with the per-host entry,
// and its provided endpoint is among the publish inputs. A sibling sharing the template never
// substitutes for it, and a create with no deployment identity has none.
func TestResolveVmNodes_DeployNodePublishesWhatItProvides(t *testing.T) {
	provided := claimantNode("k3s-vm") // no exclusive resource: never a claimant
	provided.Provide = &spec.Provide{}
	if err := yaml.Unmarshal([]byte("endpoint: {k8s-api: {port: 6443, protocol: http}}"), provided.Provide); err != nil {
		t.Fatal(err)
	}
	// The endpoint is published because the node's resolved `publish:` map names it (the box
	// default `publish: {default: {}}` is expanded by charly's linker, D-DEF-6); an empty map
	// alone publishes nothing.
	provided.Publish = map[string]spec.Publication{"k8s-api": {}}
	project := map[string]DeployNode{
		"check-k3s-vm":     provided,
		"check-k8s-deploy": claimantNode("k3s-vm"), // a sibling on the same template, providing nothing
	}
	overlay := func() (*deploykit.DeployConfig, error) {
		return &deploykit.DeployConfig{Deploy: map[string]spec.DeployNode{
			"check-k3s-vm": {Target: "vm", From: "k3s-vm", Publication: map[string]spec.PublicationRecord{"ssh": {Address: "127.0.0.1", Port: 43079, Mode: "derived"}}},
		}}, nil
	}

	n := resolveVmNodes(project, "k3s-vm", "check-k3s-vm", overlay)
	if n.hasClaimant {
		t.Fatalf("a deployment without an exclusive resource resolved as claimant %q", n.claimant)
	}
	if n.deployNode == nil {
		t.Fatal("the deployment's own node did not resolve (the claimant-only lookup's defect)")
	}
	publish, endpoints := vmPublishInputs(n.deployNode)
	if _, ok := publish["k8s-api"]; !ok {
		t.Fatalf("publish inputs = %v; want the provided k8s-api published, not only ssh", publish)
	}
	if endpoints["k8s-api"].Port != 6443 {
		t.Fatalf("endpoints = %v; want k8s-api on guest 6443", endpoints)
	}
	if n := resolveVmNodes(project, "k3s-vm", "", overlay); n.deployNode != nil {
		t.Fatalf("a create with no deployment identity resolved deploy node %+v", n.deployNode)
	}
}
