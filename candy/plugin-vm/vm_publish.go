package vm

import (
	"fmt"
	"sort"

	"github.com/opencharly/sdk/deploykit"
	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/spec/spec"
)

// vm_publish.go — a VM's host ports are its deployment's publications (DESIGN D-PUB-1..3). The
// guest's sshd is the `ssh` endpoint (kit.VmSshEndpoint); every other guest port is an endpoint
// the deploy node provides (`provide: {endpoint: …}`, D-CAP-3), since a vm composes no candy
// chain to inherit one from. `publish:` names which are published and how; `ssh` is always
// published, derived when unauthored. The ONE sdk resolver realizes them, inside the deploy-config
// lock so two concurrent creates can never be handed one port, and records them as the
// deployment's `publication` state, which a re-create reuses.

// vmPublishInputs returns the publications a VM deployment asks for and the endpoints they name:
// the guest's `ssh` (always published) plus the deployment's resolved `publish:` map
// (deploykit.DeploymentPublish). An empty map publishes nothing; "publish every provided
// endpoint" is the entry default `publish: {default: {}}`, expanded by charly's linker before the
// plugin sees the node (D-DEF-6).
func vmPublishInputs(node *DeployNode) (map[string]spec.Publication, map[string]spec.Endpoint) {
	endpoints := map[string]spec.Endpoint{"ssh": kit.VmSshEndpoint}
	var authored map[string]spec.Publication
	if node != nil {
		if node.Provide != nil {
			for name, ep := range node.Provide.Endpoint {
				endpoints[name] = spec.Endpoint(ep)
			}
		}
		authored = node.Publish
	}
	publish := deploykit.DeploymentPublish(authored, nil)
	if _, ok := publish["ssh"]; !ok {
		// A VM is reached over its ssh, so it is published even when `publish:` names only others.
		publish["ssh"] = spec.Publication{Address: "127.0.0.1"}
	}
	return publish, endpoints
}

// realizeVmPublications resolves a VM deployment's publications and records them on its deploy
// entry, under the deploy-config lock. key is the deploy identity the entry is keyed by; entity
// is the vm template it cross-references.
func realizeVmPublications(key, entity string, node *DeployNode) (map[string]spec.PublicationRecord, error) {
	publish, endpoints := vmPublishInputs(node)
	var realized map[string]spec.PublicationRecord
	_, err := deploykit.MutateDeployConfig(vmLoadDeployConfig, vmSaveDeployConfig, func(dc *deploykit.DeployConfig) (bool, error) {
		recs, rerr := recordVmPublications(dc, key, entity, publish, endpoints)
		realized = recs
		return rerr == nil, rerr
	}, cmdCtx)
	if err != nil {
		return nil, fmt.Errorf("vm %q: publishing: %w", key, err)
	}
	return realized, nil
}

// recordVmPublications resolves a vm deploy's publications against dc and records them on its
// entry — the pure half of realizeVmPublications, run under the deploy-config lock. The entry comes
// from deploykit.VmDeployEntry, the one vm-entry constructor, so it is a vm node (Target "vm" with
// its `vm:` cross-ref) even when this is the deploy's first write.
func recordVmPublications(dc *deploykit.DeployConfig, key, entity string, publish map[string]spec.Publication, endpoints map[string]spec.Endpoint) (map[string]spec.PublicationRecord, error) {
	recs, err := deploykit.ResolveDeployPublications(dc, key, publish, endpoints)
	if err != nil {
		return nil, err
	}
	if dc.Deploy == nil {
		dc.Deploy = map[string]DeployNode{}
	}
	entry := deploykit.VmDeployEntry(dc, key, entity)
	entry.Publication = recs
	dc.Deploy[key] = entry
	return recs, nil
}

// realizeVmForwards realizes (and records) a VM deployment's publications, then splits them into
// the guest ssh host port and the other "<host>:<guest>" forwards: the ONE sequence every VM
// backend (libvirt/qemu and krun) runs before rendering its port forwards.
func realizeVmForwards(key, entity string, node *DeployNode) (sshPort int, forwards []string, err error) {
	realized, err := realizeVmPublications(key, entity, node)
	if err != nil {
		return 0, nil, err
	}
	_, endpoints := vmPublishInputs(node)
	return vmForwards(realized, endpoints)
}

// vmForwards splits realized publications into the guest ssh host port and the other forwards as
// "<host>:<guest>" strings (the renderers' rt.ExtraPortForwards input), sorted. A VM's forwards
// are bound on the host loopback (the passt and krun renderers), so a publication naming another
// address is refused rather than silently bound to loopback.
func vmForwards(realized map[string]spec.PublicationRecord, endpoints map[string]spec.Endpoint) (sshPort int, extra []string, err error) {
	for name, rec := range realized {
		if rec.Address != "127.0.0.1" {
			return 0, nil, fmt.Errorf("vm publication %q: address %s is not supported; a vm's ports are published on 127.0.0.1", name, rec.Address)
		}
		if name == "ssh" {
			sshPort = rec.Port
			continue
		}
		if ep, ok := endpoints[name]; ok && ep.Port > 0 {
			extra = append(extra, fmt.Sprintf("%d:%d", rec.Port, ep.Port))
		}
	}
	sort.Strings(extra)
	return sshPort, extra, nil
}
