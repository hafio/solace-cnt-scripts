package k8s

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/hafio/go-deploy-utility/kube"
	"github.com/hafio/go-deploy-utility/runner/runnertest"
)

// newCluster builds a Cluster over a fresh Fake for argv/behaviour assertions.
func newCluster(rr *runnertest.Fake) *Cluster {
	return NewCluster(rr, haCfg(), nil, nil)
}

func TestOperatorNSExplicit(t *testing.T) {
	rr := fakeFrom(replies{})
	c := newCluster(rr)
	c.Cfg.K8s.Operator.Namespace = "chosen-ns"
	if got := c.operatorNS(context.Background()); got != "chosen-ns" {
		t.Errorf("operatorNS = %q, want chosen-ns", got)
	}
	if len(rr.Calls()) != 0 {
		t.Errorf("explicit namespace must not probe the cluster; got %d calls", len(rr.Calls()))
	}
}

// TestOperatorNSNeverProbesTheCluster is what replaced the three
// discovery tests (derived / default-when-absent / default-on-error). Resolving
// the operator namespace used to list Deployments in EVERY namespace and take the
// first line CONTAINING the operator's name -- an unanchored substring match with
// no uniqueness check, which on a cluster running two operator installs could
// resolve to another team's and have `remove operator` delete it.
//
// Now there are two local rules and no cluster call at all, which is the property
// worth pinning: whatever the cluster looks like, and whatever a scripted reply
// says, resolution cannot be steered by anything outside the env file.
func TestOperatorNSNeverProbesTheCluster(t *testing.T) {
	operatorRow := []byte(
		"NS            NAME\n" +
			"kube-system   coredns\n" +
			"my-op-ns      pubsubplus-eventbroker-operator\n")
	for _, tc := range []struct {
		name string
		rr   *runnertest.Fake
		want string
	}{
		{"an operator running elsewhere is ignored", fakeFrom(replies{out: operatorRow}), defaultOperatorNS},
		{"so is an empty cluster", fakeFrom(replies{out: []byte("NS   NAME\n")}), defaultOperatorNS},
		{"so is an unreachable one", fakeFrom(replies{outErr: errors.New("connection refused")}), defaultOperatorNS},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCluster(tc.rr) // haCfg leaves Operator.Namespace unset
			if got := c.operatorNS(context.Background()); got != tc.want {
				t.Errorf("operatorNS = %q, want %q", got, tc.want)
			}
			if len(tc.rr.Calls()) != 0 {
				t.Errorf("resolving the operator namespace must not talk to the cluster; got %d calls: %+v",
					len(tc.rr.Calls()), tc.rr.Calls())
			}
		})
	}
}

func TestApplyOnStdin(t *testing.T) {
	rr := fakeFrom(replies{})
	c := newCluster(rr)
	manifest := []byte("kind: Namespace\n")
	if err := c.apply(context.Background(), manifest); err != nil {
		t.Fatalf("apply: %v", err)
	}
	got := rr.Last()
	if !viaRunInput(got) || got.Argv[0] != "kubectl" ||
		!slices.Equal(got.Args(), []string{"apply", "-f", "-"}) || string(got.Stdin) != string(manifest) {
		t.Errorf("apply\n got: %+v\nwant RunInput kubectl [apply -f -] with manifest on stdin", got)
	}
}

// TestDeleteManifest: the manifest rides stdin to `delete -f - --ignore-not-found` with the
// client's default timeout, and a CustomResourceDefinition in the stream is refused by the
// client unless the caller says it may hold one (the operator's CRD removal only).
func TestDeleteManifest(t *testing.T) {
	rr := fakeFrom(replies{})
	c := newCluster(rr)
	manifest := []byte("kind: ConfigMap\nmetadata:\n  name: x\n")
	if err := c.deleteManifest(context.Background(), manifest, false); err != nil {
		t.Fatalf("deleteManifest: %v", err)
	}
	got := rr.Last()
	if !viaRunInput(got) || got.Argv[0] != "kubectl" ||
		!slices.Equal(got.Args(), []string{"delete", "-f", "-", "--ignore-not-found", "--timeout=300s"}) ||
		string(got.Stdin) != string(manifest) {
		t.Errorf("deleteManifest\n got: %+v\nwant RunInput kubectl [delete -f - --ignore-not-found --timeout=300s]", got)
	}

	crd := []byte("kind: CustomResourceDefinition\nmetadata:\n  name: x.example.com\n")
	rr = fakeFrom(replies{})
	c = newCluster(rr)
	if err := c.deleteManifest(context.Background(), crd, false); err == nil {
		t.Error("a CRD in the stream must be refused without crds")
	}
	if len(rr.Calls()) != 0 {
		t.Errorf("a refused delete ran %d command(s), want none", len(rr.Calls()))
	}
	if err := c.deleteManifest(context.Background(), crd, true); err != nil {
		t.Errorf("a CRD with crds set: %v", err)
	}
	if len(rr.Calls()) != 1 {
		t.Errorf("the allowed CRD delete ran %d command(s), want 1", len(rr.Calls()))
	}
}

// TestKubeBuildsTheClientFromTheKeys: Kube builds the client from the kubernetes section's
// three client keys over the runner the Cluster holds, so the program and its flags follow
// the keys, and a key the client refuses is the error of the call that needed it.
func TestKubeBuildsTheClientFromTheKeys(t *testing.T) {
	rr := fakeFrom(replies{})
	c := newCluster(rr)
	c.Cfg.K8s.CLI, c.Cfg.K8s.ContextFile, c.Cfg.K8s.Context = "oc", "/k/c", "dev"
	kc, err := c.Kube()
	if err != nil {
		t.Fatalf("Kube: %v", err)
	}
	if _, err := kc.Run(context.Background(), []string{"get", "nodes"}, kube.RunOptions{}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	got := rr.Last()
	if got.Argv[0] != "oc" || !slices.Equal(got.Args(), []string{"--kubeconfig=/k/c", "--context=dev", "get", "nodes"}) {
		t.Errorf("client command = %+v, want oc with --kubeconfig=/k/c --context=dev", got)
	}

	c.Cfg.K8s.CLI = "two words"
	if _, err := c.Kube(); err == nil {
		t.Error("a kubernetes.cli of two words must be refused when the client is built")
	}
	if err := c.apply(context.Background(), []byte("kind: Namespace\n")); err == nil {
		t.Error("apply must return the client's refusal of the keys")
	}
}

// TestServerCertChangedReadsMetadataOnly: the TLS annotation is read with a jsonpath on the
// Secret's metadata, never its data, through the client's general read.
func TestServerCertChangedReadsMetadataOnly(t *testing.T) {
	rr := fakeFrom(replies{})
	c := newCluster(rr)
	_, _ = c.ServerCertChanged(context.Background())
	for _, call := range rr.Calls() {
		if strings.Contains(strings.Join(call.Args(), " "), ".data") {
			t.Errorf("a Secret read must not name .data: %+v", call)
		}
	}
}

// TestOperatorNamespaceIsTheKeyOrTheDefault: the namespace the removal prompt names comes from
// the env file alone, before any Cluster exists.
func TestOperatorNamespaceIsTheKeyOrTheDefault(t *testing.T) {
	cfg := haCfg()
	if got := OperatorNamespace(cfg); got != defaultOperatorNS {
		t.Errorf("OperatorNamespace = %q, want the default %q", got, defaultOperatorNS)
	}
	cfg.K8s.Operator.Namespace = "op-ns"
	if got := OperatorNamespace(cfg); got != "op-ns" {
		t.Errorf("OperatorNamespace = %q, want the configured op-ns", got)
	}
}
