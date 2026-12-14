package vm

import (
	"testing"

	"github.com/opencharly/sdk/deploykit"

	"github.com/opencharly/spec/spec"
)

// A VM always publishes its guest ssh (derived unless authored); its other guest ports are the
// endpoints its deploy node provides, published as `publish:` asks (D-PUB-1, D-CAP-3).
func TestVmPublishInputs(t *testing.T) {
	pub, eps := vmPublishInputs(nil)
	if len(pub) != 1 || !pub["ssh"].Port.IsDerived() || eps["ssh"].Port != 22 {
		t.Fatalf("nil node: publish %+v endpoints %+v", pub, eps)
	}
	node := &DeployNode{
		Provide: &spec.Provide{},
		Publish: map[string]spec.Publication{
			"ssh":     {Address: "127.0.0.1", Port: &spec.PublicationPort{Pinned: 2244}},
			"k8s-api": {Address: "127.0.0.1", Port: &spec.PublicationPort{Auto: true}},
		},
	}
	node.Provide.Endpoint = map[string]struct {
		Port      spec.Port     `yaml:"port,omitempty" json:"port"`
		Transport string        `yaml:"transport,omitempty" json:"transport"`
		Protocol  string        `yaml:"protocol,omitempty" json:"protocol,omitempty"`
		Path      spec.AbsPath  `yaml:"path,omitempty" json:"path,omitempty"`
		Host      spec.Hostname `yaml:"host,omitempty" json:"host,omitempty"`
		Listen    string        `yaml:"listen,omitempty" json:"listen,omitempty"`
	}{"k8s-api": {Port: 6443, Transport: "tcp", Protocol: "http"}}
	// An empty resolved publish map publishes only the always-published ssh; "publish every
	// provided endpoint" is the entry default `publish: {default: {}}`, expanded by charly's
	// linker before the plugin sees the node (D-DEF-6), not an implicit plugin rule.
	unnamed := &DeployNode{Provide: node.Provide}
	if pub, _ := vmPublishInputs(unnamed); len(pub) != 1 || !pub["ssh"].Port.IsDerived() {
		t.Fatalf("provide without publish: got %+v, want only the always-published ssh", pub)
	}
	// A resolved publish map that names the provided endpoint publishes it beside ssh.
	named := &DeployNode{Provide: node.Provide, Publish: map[string]spec.Publication{"k8s-api": {}}}
	if pub, _ := vmPublishInputs(named); len(pub) != 2 || !pub["ssh"].Port.IsDerived() || !pub["k8s-api"].Port.IsDerived() {
		t.Fatalf("provide with a resolved publish: got %+v, want ssh and k8s-api both derived", pub)
	}
	pub, eps = vmPublishInputs(node)
	if pub["ssh"].Port.Pinned != 2244 || !pub["k8s-api"].Port.Auto || eps["k8s-api"].Port != 6443 || eps["ssh"].Port != 22 {
		t.Fatalf("node: publish %+v endpoints %+v", pub, eps)
	}
}

// The realized records split into the ssh host port and the other forwards as sorted
// "<host>:<guest>" strings — the renderers' rt.ExtraPortForwards input; a record naming no
// endpoint is dropped.
func TestVmForwards(t *testing.T) {
	eps := map[string]spec.Endpoint{"ssh": {Port: 22}, "k8s-api": {Port: 6443}, "web": {Port: 80}}
	ssh, extra, err := vmForwards(map[string]spec.PublicationRecord{
		"ssh":     {Address: "127.0.0.1", Port: 41022, Mode: "derived"},
		"k8s-api": {Address: "127.0.0.1", Port: 41443, Mode: "auto"},
		"web":     {Address: "127.0.0.1", Port: 41080, Mode: "pinned"},
		"ghost":   {Address: "127.0.0.1", Port: 41999, Mode: "pinned"},
	}, eps)
	if err != nil || ssh != 41022 || len(extra) != 2 || extra[0] != "41080:80" || extra[1] != "41443:6443" {
		t.Fatalf("vmForwards = %d %q %v", ssh, extra, err)
	}
	if _, _, err := vmForwards(map[string]spec.PublicationRecord{"web": {Address: "0.0.0.0", Port: 41080}}, eps); err == nil {
		t.Fatal("a non-loopback vm publication must be refused, not bound to loopback")
	}
}

// TestBuildDefaultInterface_ForwardsFromResolvedRtOnly proves the libvirt renderer
// emits passt <portForward> ranges ONLY from the RESOLVED rt.ExtraPortForwards, never
// from the deployment's realized publications (D-PUB-1), never from the vm spec.
func TestBuildDefaultInterface_ForwardsFromResolvedRtOnly(t *testing.T) {
	spec := &VmSpec{Network: &VmNetwork{Mode: "user"}}
	rt := VmRuntimeParams{SSHPort: 2299, ExtraPortForwards: []string{"45000:6443"}}

	out := buildDefaultInterface(spec, rt)
	if len(out.PortForward) != 1 {
		t.Fatalf("expected one <portForward>; got %d", len(out.PortForward))
	}
	starts := map[uint]uint{} // Start(host) → To(guest)
	for _, r := range out.PortForward[0].Ranges {
		starts[r.Start] = r.To
	}
	if starts[2299] != 22 {
		t.Errorf("ssh forward range 2299→22 missing; got %v", starts)
	}
	if starts[45000] != 6443 {
		t.Errorf("resolved rt.ExtraPortForwards range 45000→6443 missing; got %v", starts)
	}
}

// TestRecordVmPublications_WritesAVmEntry proves the publication writer's first write of a deploy
// creates a vm node (Target "vm", the vm cross-ref) through deploykit.VmDeployEntry, with the
// derived ssh publication recorded — never a from-only entry, which loads as a pod and fails the
// box-required check (the check-substrate bed's deploy-add failure).
func TestRecordVmPublications_WritesAVmEntry(t *testing.T) {
	dc := &deploykit.DeployConfig{}
	publish, endpoints := vmPublishInputs(&DeployNode{})
	recs, err := recordVmPublications(dc, "check-substrate", "eval-vm", publish, endpoints)
	if err != nil {
		t.Fatal(err)
	}
	e := dc.Deploy["check-substrate"]
	if e.Target != "vm" || e.From != "eval-vm" {
		t.Fatalf("entry = target %q from %q, want vm / eval-vm", e.Target, e.From)
	}
	if recs["ssh"].Port == 0 || e.Publication["ssh"].Port != recs["ssh"].Port {
		t.Fatalf("ssh publication not recorded: recs %+v entry %+v", recs, e.Publication)
	}
}
