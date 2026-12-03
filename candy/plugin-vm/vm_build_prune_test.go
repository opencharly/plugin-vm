package vm

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"google.golang.org/grpc"

	"github.com/opencharly/spec/exec"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// TestVmBoxPruneRequestIsBuildPrune pins the request the post-build prune actually issues:
// the BuildPrune retention scope (tag retention + .build staging only, matching
// plugin-box's pruneAfterBuild), the project dir, and the retention it was given. This is
// the behavior of the new prune — not merely that it no-ops — so the request that reclaims
// the VM box tags (opencharly/charly#808) is asserted, not the early return.
func TestVmBoxPruneRequestIsBuildPrune(t *testing.T) {
	raw, err := vmBoxPruneRequestJSON("/proj/dir", &spec.Retention{Image: new(3)})
	if err != nil {
		t.Fatalf("vmBoxPruneRequestJSON: %v", err)
	}
	var req spec.RetentionRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !req.BuildPrune {
		t.Errorf("the VM box prune must use the BuildPrune retention scope (matching plugin-box), got BuildPrune=false")
	}
	if req.Dir != "/proj/dir" {
		t.Errorf("retention dir = %q, want the project dir", req.Dir)
	}
	if req.Retention == nil || req.Retention.Image == nil || *req.Retention.Image != 3 {
		t.Errorf("Retention = %+v, want the given retention (image 3)", req.Retention)
	}
}

// TestPruneAfterVmBuildNoReverseChannelIsNoOp: the prune is BEST-EFFORT and must be a
// clean no-op with no host reverse channel (out-of-process placement) — never a panic.
func TestPruneAfterVmBuildNoReverseChannelIsNoOp(t *testing.T) {
	oldCtx, oldExec := cmdCtx, cmdExec
	t.Cleanup(func() { cmdCtx, cmdExec = oldCtx, oldExec })
	cmdExec = nil
	pruneAfterVmBuild()
}

// retentionCapture is an in-proc ExecutorService client that records the verb:retention request
// the prune sends and answers it with an empty reply. Every other RPC is the embedded nil
// interface: the prune must not reach one.
type retentionCapture struct {
	pb.ExecutorServiceClient
	reqs []spec.RetentionRequest
}

func (c *retentionCapture) InvokeProvider(_ context.Context, in *pb.InvokeProviderRequest, _ ...grpc.CallOption) (*pb.InvokeReply, error) {
	var req spec.RetentionRequest
	if err := json.Unmarshal(in.GetParamsJson(), &req); err != nil {
		return nil, err
	}
	c.reqs = append(c.reqs, req)
	return &pb.InvokeReply{ResultJson: []byte(`{}`)}, nil
}

// TestPruneAfterVmBuildSendsLocalRetention: what `charly vm build`'s prune keeps is the local
// document's `section.operations.retention` (DESIGN D-STORE-16: "Every command that prunes reads
// that one section"), sent verbatim; with no local document it sends none (the engine keeps the
// image category disabled); an unreadable section skips the prune rather than run it as if
// nothing were set.
func TestPruneAfterVmBuildSendsLocalRetention(t *testing.T) {
	doc := filepath.Join(t.TempDir(), "charly.yml")
	t.Setenv(spec.DeployConfigEnv, doc)
	t.Chdir(t.TempDir())
	oldCtx, oldExec := cmdCtx, cmdExec
	t.Cleanup(func() { cmdCtx, cmdExec = oldCtx, oldExec })
	capture := &retentionCapture{}
	cmdCtx, cmdExec = context.Background(), exec.NewInProcExecutor(capture)

	pruneAfterVmBuild()
	if len(capture.reqs) != 1 || capture.reqs[0].Retention != nil || !capture.reqs[0].BuildPrune {
		t.Fatalf("no local document: want one BuildPrune request with no retention, got %+v", capture.reqs)
	}

	if err := os.WriteFile(doc, []byte("section: {operations: {retention: {image: 2}}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pruneAfterVmBuild()
	if len(capture.reqs) != 2 {
		t.Fatalf("want 2 requests, got %d", len(capture.reqs))
	}
	if r := capture.reqs[1].Retention; r == nil || r.Image == nil || *r.Image != 2 {
		t.Fatalf("retention sent = %+v, want the local document's {image: 2}", r)
	}

	if err := os.WriteFile(doc, []byte("section: [not, a, mapping]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pruneAfterVmBuild()
	if len(capture.reqs) != 2 {
		t.Fatalf("an unreadable section must skip the prune, got %d requests", len(capture.reqs))
	}
}

// TestRetainedImages covers the count the prune reports.
func TestRetainedImages(t *testing.T) {
	if got := retainedImages(nil); got != 0 {
		t.Errorf("nil retention = %d, want 0", got)
	}
	if got := retainedImages(&spec.Retention{CheckRun: new(3)}); got != 0 {
		t.Errorf("no image count = %d, want 0", got)
	}
	if got := retainedImages(&spec.Retention{Image: new(5)}); got != 5 {
		t.Errorf("image 5 = %d, want 5", got)
	}
}
