package k8s

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/hafio/go-deploy-utility/kube/rbac"
	"github.com/hafio/go-deploy-utility/runner/runnertest"
)

// logBuf builds a step-logger func that appends every formatted line to a
// buffer, the container package's pattern for capturing progress text -- this
// package's tests otherwise pass Log: nil and never inspect it.
func logBuf() (func(string, ...any), *bytes.Buffer) {
	buf := &bytes.Buffer{}
	return func(f string, a ...any) { fmt.Fprintf(buf, f+"\n", a...) }, buf
}

func TestDeployBrokerApply(t *testing.T) {
	cfg := loadK8s(t)
	rr := fakeFrom(replies{})
	c := NewCluster(rr, cfg, nil, nil)
	if err := c.DeployBroker(context.Background()); err != nil {
		t.Fatalf("DeployBroker: %v", err)
	}
	calls := afterPreflights(t, rr, rbac.Probe{Verb: "create", Resource: brokerResource})
	if len(calls) != 1 {
		t.Fatalf("DeployBroker made %d calls after the probe, want 1 apply", len(calls))
	}
	got := calls[0]
	if !viaRunInput(got) || got.Argv[0] != "kubectl" || !slices.Equal(got.Args(), []string{"apply", "-f", "-"}) {
		t.Fatalf("DeployBroker argv = %+v, want RunInput kubectl [apply -f -]", got)
	}
	if !strings.Contains(string(got.Stdin), "dev-broker") {
		t.Errorf("rendered CR missing the broker name:\n%s", string(got.Stdin))
	}
}

// TestDeployBrokerStopsOnPreflightFailure is the layer-7 ordering guarantee: when
// the probe says no, nothing is applied. Without this the preflight would be decoration --
// a check whose failure still let the work proceed.
func TestDeployBrokerStopsOnPreflightFailure(t *testing.T) {
	cfg := loadK8s(t)
	rr := fakeFrom(replies{canI: "no"})
	c := NewCluster(rr, cfg, nil, nil)

	err := c.DeployBroker(context.Background())
	if err == nil {
		t.Fatal("DeployBroker must fail when the permission probe answers no")
	}
	if !strings.Contains(err.Error(), "not allowed to create") {
		t.Errorf("error = %v, want it to say the permission was refused", err)
	}
	// Nonzero, and nothing done: no call beyond the probe itself.
	if len(rr.Calls()) != 1 {
		t.Errorf("%d calls made after a failed preflight, want only the probe: %+v", len(rr.Calls()), rr.Calls())
	}
}

// TestPreflightUnreachableClusterHints: an expired token or missing context is a
// different failure from an RBAC refusal, and gets the hint that actually helps.
// The tool never offers to log in on the operator's behalf.
func TestPreflightUnreachableClusterHints(t *testing.T) {
	cfg := loadK8s(t)
	rr := fakeFrom(replies{canIErr: errFake})
	c := NewCluster(rr, cfg, nil, nil)

	err := c.DeployBroker(context.Background())
	if err == nil {
		t.Fatal("DeployBroker must fail when the cluster cannot be reached")
	}
	msg := err.Error()
	for _, want := range []string{"cannot check permission", "log in or select a working context first", "oc login"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error = %v, want it to contain %q", msg, want)
		}
	}
	// The CLI's own error is passed through rather than replaced.
	if !strings.Contains(msg, errFake.Error()) {
		t.Errorf("error = %v, want it to carry the CLI's own failure", msg)
	}
	if len(rr.Calls()) != 1 {
		t.Errorf("%d calls made after an unreachable cluster, want only the probe", len(rr.Calls()))
	}
}

func TestDeleteBrokerNoPurge(t *testing.T) {
	cfg := loadK8s(t)
	rr := fakeFrom(replies{})
	c := NewCluster(rr, cfg, nil, nil)
	if err := c.DeleteBroker(context.Background(), false); err != nil {
		t.Fatalf("DeleteBroker: %v", err)
	}
	if calls := afterPreflight(t, rr, "delete", brokerResource); len(calls) != 1 {
		t.Fatalf("DeleteBroker(purge=false) made %d calls after the probe, want 1 (CR delete, no PVCs)", len(calls))
	}
	got := rr.Last()
	if !viaRunInput(got) || !slices.Equal(got.Args(), []string{"delete", "-f", "-", "--ignore-not-found", "--timeout=300s"}) {
		t.Errorf("DeleteBroker argv = %+v, want RunInput kubectl [delete -f - --ignore-not-found --timeout=300s]", got)
	}
}

func TestDeleteBrokerPurgeHA(t *testing.T) {
	cfg := loadK8s(t) // redundancy.enabled: true
	rr := fakeFrom(replies{})
	c := NewCluster(rr, cfg, nil, nil)
	if err := c.DeleteBroker(context.Background(), true); err != nil {
		t.Fatalf("DeleteBroker: %v", err)
	}
	calls := afterPreflights(t, rr,
		rbac.Probe{Verb: "delete", Resource: brokerResource},
		rbac.Probe{Verb: "delete", Resource: "persistentvolumeclaims"})
	if len(calls) != 4 {
		t.Fatalf("DeleteBroker(purge, HA) made %d calls after the probe, want 4 (CR + 3 PVCs)", len(calls))
	}
	wantPVCs := []string{
		"data-dev-broker-pubsubplus-p-0",
		"data-dev-broker-pubsubplus-b-0",
		"data-dev-broker-pubsubplus-m-0",
	}
	for i, pvc := range wantPVCs {
		got := calls[i+1]
		want := []string{"delete", "pvc", pvc, "-n", "solace", "--ignore-not-found", "--timeout=300s"}
		if !viaRun(got) || !slices.Equal(got.Args(), want) {
			t.Errorf("PVC delete[%d] = %+v, want Run kubectl %v", i, got, want)
		}
	}
}

func TestDeleteBrokerPurgeStandalone(t *testing.T) {
	cfg := loadK8s(t)
	cfg.Redundancy.Enabled = "false"
	rr := fakeFrom(replies{})
	c := NewCluster(rr, cfg, nil, nil)
	if err := c.DeleteBroker(context.Background(), true); err != nil {
		t.Fatalf("DeleteBroker: %v", err)
	}
	calls := afterPreflights(t, rr,
		rbac.Probe{Verb: "delete", Resource: brokerResource},
		rbac.Probe{Verb: "delete", Resource: "persistentvolumeclaims"})
	if len(calls) != 2 {
		t.Fatalf("DeleteBroker(purge, standalone) made %d calls after the probe, want 2 (CR + 1 PVC)", len(calls))
	}
	got := calls[1]
	want := []string{"delete", "pvc", "data-dev-broker-pubsubplus-p-0", "-n", "solace", "--ignore-not-found", "--timeout=300s"}
	if !slices.Equal(got.Args(), want) {
		t.Errorf("PVC delete = %v, want %v", got.Args(), want)
	}
}

// TestDeleteBrokerPurgeSwallowsPVCError: a failing PVC delete is real (an RBAC
// denial or a stuck finalizer survives --ignore-not-found) and must not be reported
// as a clean teardown (deploy.go). runErr hits the Run-backed PVC deletes; the CR
// delete rides RunInput and still succeeds. Every role is still attempted -- one
// role's failure must not stop the others from being deleted -- and the error
// names every PVC that survived.
func TestDeleteBrokerPurgeSwallowsPVCError(t *testing.T) {
	cfg := loadK8s(t) // redundancy.enabled: true
	rr := fakeFrom(replies{runErr: errFake})
	log, buf := logBuf()
	c := NewCluster(rr, cfg, log, nil)
	err := c.DeleteBroker(context.Background(), true)
	if err == nil {
		t.Fatal("DeleteBroker must fail when a PVC delete fails, not report success")
	}
	for _, want := range []string{
		"data-dev-broker-pubsubplus-p-0",
		"data-dev-broker-pubsubplus-b-0",
		"data-dev-broker-pubsubplus-m-0",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("DeleteBroker error = %v, want it to name %s", err, want)
		}
	}
	if !errors.Is(err, errFake) {
		t.Errorf("DeleteBroker error = %v, want it to wrap the underlying cause", err)
	}
	if calls := afterPreflights(t, rr,
		rbac.Probe{Verb: "delete", Resource: brokerResource},
		rbac.Probe{Verb: "delete", Resource: "persistentvolumeclaims"}); len(calls) != 4 {
		t.Fatalf("all PVC deletes should still be attempted; got %d calls after the probe, want 4", len(calls))
	}
	if strings.Contains(buf.String(), "PVCs deleted") {
		t.Errorf("a failed PVC delete must not log the success line:\n%s", buf.String())
	}
}

// TestDeleteBrokerPurgeAllSucceed: when every PVC delete succeeds, DeleteBroker
// issues one delete per HA role and returns nil with the success line logged.
func TestDeleteBrokerPurgeAllSucceed(t *testing.T) {
	cfg := loadK8s(t) // redundancy.enabled: true -> 3 HA roles
	rr := fakeFrom(replies{})
	log, buf := logBuf()
	c := NewCluster(rr, cfg, log, nil)
	if err := c.DeleteBroker(context.Background(), true); err != nil {
		t.Fatalf("DeleteBroker: %v", err)
	}
	calls := afterPreflights(t, rr,
		rbac.Probe{Verb: "delete", Resource: brokerResource},
		rbac.Probe{Verb: "delete", Resource: "persistentvolumeclaims"})
	if len(calls) != 4 {
		t.Fatalf("DeleteBroker(purge, all succeed) made %d calls after the probe, want 4 (CR + 3 PVCs)", len(calls))
	}
	if !strings.Contains(buf.String(), "PVCs deleted") {
		t.Errorf("all PVC deletes succeeding should log the success line:\n%s", buf.String())
	}
}

// TestDeleteBrokerNoPurgeIssuesNoPVCDeletes: purge=false must not touch PVCs at
// all -- only the CR delete runs, and the kept-PVCs line is logged.
func TestDeleteBrokerNoPurgeIssuesNoPVCDeletes(t *testing.T) {
	cfg := loadK8s(t)
	rr := fakeFrom(replies{})
	log, buf := logBuf()
	c := NewCluster(rr, cfg, log, nil)
	if err := c.DeleteBroker(context.Background(), false); err != nil {
		t.Fatalf("DeleteBroker: %v", err)
	}
	calls := afterPreflight(t, rr, "delete", brokerResource)
	if len(calls) != 1 {
		t.Fatalf("DeleteBroker(purge=false) made %d calls after the probe, want 1 (CR delete only, no PVC deletes)", len(calls))
	}
	if !strings.Contains(buf.String(), "PVCs kept") {
		t.Errorf("DeleteBroker(purge=false) should log that PVCs were kept:\n%s", buf.String())
	}
}

// TestDeleteBrokerLogsPVCOutcome pins the explicit, both-directions logging
// DeleteBroker now does: which of the two layers -- the CR, the data -- survived
// a removal is the fact an operator most needs from this command's output, so it
// is stated rather than left to be inferred from the argv.
func TestDeleteBrokerLogsPVCOutcome(t *testing.T) {
	t.Run("kept", func(t *testing.T) {
		cfg := loadK8s(t)
		rr := fakeFrom(replies{})
		log, buf := logBuf()
		c := NewCluster(rr, cfg, log, nil)
		if err := c.DeleteBroker(context.Background(), false); err != nil {
			t.Fatalf("DeleteBroker: %v", err)
		}
		out := buf.String()
		if !strings.Contains(out, "PVCs kept") || !strings.Contains(out, "--delete-data") {
			t.Errorf("DeleteBroker(purge=false) should log that PVCs were kept and name the flag to remove them:\n%s", out)
		}
		if strings.Contains(out, "deleting PVC") {
			t.Errorf("DeleteBroker(purge=false) must not log a per-PVC delete line:\n%s", out)
		}
	})
	t.Run("deleted", func(t *testing.T) {
		cfg := loadK8s(t) // redundancy.enabled: true -> three PVCs, three per-role log lines
		rr := fakeFrom(replies{})
		log, buf := logBuf()
		c := NewCluster(rr, cfg, log, nil)
		if err := c.DeleteBroker(context.Background(), true); err != nil {
			t.Fatalf("DeleteBroker: %v", err)
		}
		out := buf.String()
		for _, want := range []string{
			"deleting PVC data-dev-broker-pubsubplus-p-0",
			"deleting PVC data-dev-broker-pubsubplus-b-0",
			"deleting PVC data-dev-broker-pubsubplus-m-0",
			"PVCs deleted",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("DeleteBroker(purge=true) missing log line %q:\n%s", want, out)
			}
		}
		if strings.Contains(out, "PVCs kept") {
			t.Errorf("DeleteBroker(purge=true) must not also log the kept-PVCs line:\n%s", out)
		}
	})
}

// TestDeleteBrokerProbesClaimsOnlyWhenPurging pins both halves: a removal that will
// delete persistent volume claims asks permission to, and one that keeps them does
// not demand a permission it never uses.
func TestDeleteBrokerProbesClaimsOnlyWhenPurging(t *testing.T) {
	for _, tc := range []struct {
		name    string
		purge   bool
		mounted bool // every node on a custom volume mount, which a purge never deletes
		want    bool
	}{
		{"purge asks about claims", true, false, true},
		{"keeping data does not", false, false, false},
		{"a purge that deletes no claim does not", true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rr := fakeFrom(replies{})
			cfg := haCfg()
			if tc.mounted {
				cfg.K8s.Storage.CustomVolumeMount = map[string]string{"primary": "pvc-p", "backup": "pvc-b", "monitor": "pvc-m"}
			}
			c := NewCluster(rr, cfg, nil, nil)
			if err := c.DeleteBroker(context.Background(), tc.purge); err != nil {
				t.Fatalf("DeleteBroker: %v", err)
			}
			_, found := probedNamespace(rr, "delete", "persistentvolumeclaims")
			if found != tc.want {
				t.Errorf("probed claims = %v, want %v", found, tc.want)
			}
		})
	}
}

// TestPreflightDeployAsksForEveryWriteUpFront: `broker deploy` asks about every kind it will
// write before it writes any -- the broker resource always (create), Secrets only when this
// env file builds one -- so an identity bound to `edit` but not to the broker resource is
// refused before its Secrets are applied, with nothing but probes issued. Writes only: the
// get its read-back needs is not asked about (ConfirmBrokerApplied warns when it is refused).
func TestPreflightDeployAsksForEveryWriteUpFront(t *testing.T) {
	for _, tc := range []struct {
		name        string
		owned       bool
		refuse      string
		wantSecrets bool
	}{
		{"owned Secrets", true, "", true},
		{"no Secret of its own", false, "", false},
		{"the broker resource refused", true, brokerResource, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := haCfg()
			if tc.owned {
				cfg = adminCfg()
			}
			refused := map[string]string{}
			if tc.refuse != "" {
				refused[tc.refuse] = "no"
			}
			rr := fakeFrom(replies{canIByResource: refused})
			err := NewCluster(rr, cfg, nil, nil).PreflightDeploy(context.Background())
			if (err != nil) != (tc.refuse != "") {
				t.Fatalf("PreflightDeploy err = %v, want a refusal: %v", err, tc.refuse != "")
			}
			if tc.refuse != "" && !strings.Contains(err.Error(), "not allowed to create "+tc.refuse) {
				t.Errorf("err = %v, want the refused create named", err)
			}
			for _, call := range rr.Calls() {
				if !isCanI(call.Args()) {
					t.Errorf("a preflight issues probes only, got %+v", call)
				}
			}
			if _, ok := probedNamespace(rr, "create", brokerResource); !ok {
				t.Error("creating the broker resource must be asked about")
			}
			if _, ok := probedNamespace(rr, "create", "secrets"); ok != tc.wantSecrets {
				t.Errorf("probed secrets = %v, want %v", ok, tc.wantSecrets)
			}
			if _, ok := probedNamespace(rr, "get", brokerResource); ok {
				t.Error("reading the broker back is not a write, so it is not probed as a requirement")
			}
		})
	}
}

// TestPreflightRemovalAsksForEveryDeleteUpFront: `broker remove` asks about every kind it
// will delete before it deletes any, so a refusal cannot land halfway -- a `delete secrets`
// refused after the CR and the data were gone left the TLS key and the admin password
// behind. It asks only for what this removal really deletes: claims only when the purge
// deletes one (never a custom mount's), Secrets only when this env file owns one. A refusal
// stops it with nothing but probes issued.
func TestPreflightRemovalAsksForEveryDeleteUpFront(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		owned, purge, mounted bool
		refuse                string // a resource whose probe answers no
		wantClaims            bool
		wantSecrets           bool
	}{
		{"keep the data, owned Secrets", true, false, false, "", false, true},
		{"purge deletes the claims", true, true, false, "", true, true},
		{"purge over custom mounts deletes no claim", true, true, true, "", false, true},
		{"no Secret of its own", false, true, false, "", true, false},
		{"a refused Secret delete", true, true, false, "secrets", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := haCfg()
			if tc.owned {
				cfg = adminCfg()
			}
			if tc.mounted {
				cfg.K8s.Storage.CustomVolumeMount = map[string]string{"primary": "pvc-p", "backup": "pvc-b", "monitor": "pvc-m"}
			}
			refused := map[string]string{}
			if tc.refuse != "" {
				refused[tc.refuse] = "no"
			}
			rr := fakeFrom(replies{canIByResource: refused})
			err := NewCluster(rr, cfg, nil, nil).PreflightRemoval(context.Background(), tc.purge)
			if (err != nil) != (tc.refuse != "") {
				t.Fatalf("PreflightRemoval err = %v, want a refusal: %v", err, tc.refuse != "")
			}
			if tc.refuse != "" && !strings.Contains(err.Error(), "not allowed to delete "+tc.refuse) {
				t.Errorf("err = %v, want the refused delete named", err)
			}
			for _, call := range rr.Calls() {
				if !isCanI(call.Args()) {
					t.Errorf("a preflight issues probes only, got %+v", call)
				}
			}
			if _, ok := probedNamespace(rr, "delete", brokerResource); !ok {
				t.Error("the broker CR delete must be asked about")
			}
			if _, ok := probedNamespace(rr, "delete", "persistentvolumeclaims"); ok != tc.wantClaims {
				t.Errorf("probed claims = %v, want %v", ok, tc.wantClaims)
			}
			if _, ok := probedNamespace(rr, "delete", "secrets"); ok != tc.wantSecrets {
				t.Errorf("probed secrets = %v, want %v", ok, tc.wantSecrets)
			}
		})
	}
}

// The read-back is what makes "deployed" mean the object exists rather than that
// `apply` exited 0. An admission webhook can reject or rewrite the CR, and a CRD that
// is present but not yet established fails differently again -- both leave apply
// reporting success. These cover each outcome, because a read-back that got any of
// them wrong would be worse than not reading back at all.

// brokerJSON is a `get pubsubpluseventbrokers <name> -o json` reply carrying one item
// with the given name -- the shape ConfirmBrokerApplied decodes.
func brokerJSON(name string) []byte {
	return []byte(`{"apiVersion":"v1","kind":"List","items":[{"metadata":{"name":"` + name + `"}}]}`)
}

// TestConfirmBrokerAppliedAcceptsTheObjectItApplied is the happy path: the cluster
// returns the CR under the configured name and the deploy reports it.
func TestConfirmBrokerAppliedAcceptsTheObjectItApplied(t *testing.T) {
	cfg := loadK8s(t)
	log, buf := logBuf()
	rr := fakeFrom(replies{out: brokerJSON(cfg.K8s.Name)})
	c := NewCluster(rr, cfg, log, nil)
	if err := c.ConfirmBrokerApplied(context.Background()); err != nil {
		t.Fatalf("ConfirmBrokerApplied: %v", err)
	}
	if !strings.Contains(buf.String(), cfg.K8s.Name) {
		t.Errorf("the confirmation should name the broker it read back:\n%s", buf.String())
	}
}

// TestConfirmBrokerAppliedTreatsSilenceAsSkipped draws the distinction the whole
// function rests on. A runner that answers with NOTHING has not said the broker is
// absent -- it has said nothing, which is the preview case and every test seam. Turning
// that into the alarming answer would fail ~200 wiring tests and every dry run.
func TestConfirmBrokerAppliedTreatsSilenceAsSkipped(t *testing.T) {
	out := &bytes.Buffer{}
	c := NewCluster(fakeFrom(replies{}), loadK8s(t), nil, out)
	if err := c.ConfirmBrokerApplied(context.Background()); err != nil {
		t.Fatalf("an empty answer is not evidence of absence: %v", err)
	}
	if !strings.Contains(out.String(), "skipped") {
		t.Errorf("a skipped read-back must say so rather than pass silently:\n%s", out.String())
	}
}

// TestConfirmBrokerAppliedFailsWhenTheObjectIsNotThere is the case the read-back exists
// for: the apply was accepted and the object is not in the cluster. The message has to
// name both likely causes, because neither is visible from the apply's own output.
func TestConfirmBrokerAppliedFailsWhenTheObjectIsNotThere(t *testing.T) {
	rr := fakeFrom(replies{out: []byte(`{"items":[]}`)})
	c := NewCluster(rr, loadK8s(t), nil, nil)
	err := c.ConfirmBrokerApplied(context.Background())
	if err == nil {
		t.Fatal("an applied broker that does not exist must fail, not warn")
	}
	for _, want := range []string{"does not exist", "webhook", "operator validate"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q should mention %q", err, want)
		}
	}
}

// TestConfirmBrokerAppliedFailsOnADifferentObject: a reply carrying something else is
// not the broker being confirmed, so it cannot stand in for it.
func TestConfirmBrokerAppliedFailsOnADifferentObject(t *testing.T) {
	rr := fakeFrom(replies{out: brokerJSON("someone-elses-broker")})
	c := NewCluster(rr, loadK8s(t), nil, nil)
	if err := c.ConfirmBrokerApplied(context.Background()); err == nil {
		t.Fatal("a different object must not confirm this deploy")
	}
}

// forbiddenGet is what kubectl prints to stderr when RBAC refuses a read, which is what
// kube.Forbidden recognises.
const forbiddenGet = `Error from server (Forbidden): pubsubpluseventbrokers.pubsubplus.solace.com "dev-broker" is forbidden: ` +
	`User "u" cannot get resource "pubsubpluseventbrokers" in API group "pubsubplus.solace.com" in the namespace "solace"` + "\n"

// TestConfirmBrokerAppliedWarnsWhenTheReadBackIsRefused: an identity that may create the
// broker but not get it cannot confirm the apply, and that is no reason to fail a deploy
// that wrote what it was asked to. kubectl's refusal (kube.Forbidden on its stderr) is a
// warning naming the broker, the namespace and the grant, and the step succeeds.
func TestConfirmBrokerAppliedWarnsWhenTheReadBackIsRefused(t *testing.T) {
	cfg := loadK8s(t)
	log, buf := logBuf()
	rr := fakeFrom(replies{outErr: runnertest.Exit("exit status 1", 1), stderr: forbiddenGet})
	c := NewCluster(rr, cfg, log, nil)
	if err := c.ConfirmBrokerApplied(context.Background()); err != nil {
		t.Fatalf("a refused read-back must warn, not fail the deploy: %v", err)
	}
	for _, want := range []string{`broker "dev-broker" was applied in namespace "solace"`, "may not read it back", "get on " + brokerResource} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("warning should contain %q:\n%s", want, buf.String())
		}
	}
}

// TestConfirmBrokerAppliedSurfacesReadFailures covers the ways the read itself can fail --
// a failure that is not a refusal, and an answer that will not decode. Both name the
// next step, because the deploy has already happened and the operator needs to know
// what to check rather than what broke in here.
func TestConfirmBrokerAppliedSurfacesReadFailures(t *testing.T) {
	for _, tc := range []struct {
		name string
		rr   *runnertest.Fake
	}{
		{"the read fails", fakeFrom(replies{outErr: errors.New("connection refused")})},
		{"the answer will not decode", fakeFrom(replies{out: []byte("not json at all")})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := NewCluster(tc.rr, loadK8s(t), nil, nil)
			err := c.ConfirmBrokerApplied(context.Background())
			if err == nil {
				t.Fatal("a failed read-back must not report success")
			}
			if !strings.Contains(err.Error(), "broker validate") {
				t.Errorf("error %q should name the command that diagnoses it", err)
			}
		})
	}
}

// A custom volume mount names a claim this tool did not create, which may hold data
// predating the broker entirely. --delete-data therefore skips it -- and says so, since
// someone who passed the flag and got a surviving volume would otherwise assume the flag
// failed. These pin both mixes.

// TestDeleteDataKeepsEveryCustomMountedClaim: with all three nodes custom-mounted there
// is nothing for --delete-data to delete, and the report has to say that outright rather
// than printing the ordinary "data is gone" line over a full set of surviving volumes.
func TestDeleteDataKeepsEveryCustomMountedClaim(t *testing.T) {
	cfg := loadK8s(t)
	cfg.K8s.Storage.Class = ""
	cfg.K8s.Storage.CustomVolumeMount = map[string]string{
		"primary": "pvc-p", "backup": "pvc-b", "monitor": "pvc-m",
	}
	log, buf := logBuf()
	rr := fakeFrom(replies{})
	c := NewCluster(rr, cfg, log, &bytes.Buffer{})
	if err := c.DeleteBroker(context.Background(), true); err != nil {
		t.Fatalf("DeleteBroker(purge): %v", err)
	}
	for _, call := range rr.Calls() {
		for _, a := range call.Args() {
			if a == "pvc" {
				t.Fatalf("no PVC may be deleted when every node is custom-mounted: %+v", call)
			}
		}
	}
	out := buf.String()
	if !strings.Contains(out, "no PVC was deleted") {
		t.Errorf("the report must state that nothing was deleted:\n%s", out)
	}
	for _, claim := range []string{"pvc-p", "pvc-b", "pvc-m"} {
		if !strings.Contains(out, claim) {
			t.Errorf("the surviving claim %q must be named:\n%s", claim, out)
		}
	}
}

// TestDeleteDataDeletesOnlyTheProvisionedClaims is the mixed case: the operator's own
// claims go, the custom-mounted one stays, and the closing line says which.
func TestDeleteDataDeletesOnlyTheProvisionedClaims(t *testing.T) {
	cfg := loadK8s(t)
	// Class and customVolumeMount are mutually exclusive in a VALID env file, so the
	// class goes too -- this fixture should model a state the loader would accept.
	cfg.K8s.Storage.Class = ""
	cfg.K8s.Storage.CustomVolumeMount = map[string]string{"monitor": "pvc-m"}
	log, buf := logBuf()
	rr := fakeFrom(replies{})
	c := NewCluster(rr, cfg, log, &bytes.Buffer{})
	if err := c.DeleteBroker(context.Background(), true); err != nil {
		t.Fatalf("DeleteBroker(purge): %v", err)
	}
	var deleted []string
	for _, call := range rr.Calls() {
		for i, a := range call.Args() {
			if a == "pvc" && i+1 < len(call.Args()) {
				deleted = append(deleted, call.Args()[i+1])
			}
		}
	}
	if len(deleted) != 2 {
		t.Fatalf("deleted PVCs = %v, want the two provisioned ones only", deleted)
	}
	for _, pvc := range deleted {
		if strings.Contains(pvc, "-m-") {
			t.Errorf("the custom-mounted monitor claim must not be deleted, got %q", pvc)
		}
	}
	if out := buf.String(); !strings.Contains(out, "pvc-m") || !strings.Contains(out, "except the custom volume mount") {
		t.Errorf("the report must name what was kept and why:\n%s", out)
	}
}

// TestBrokerVerbsStopOnARefusedResource: a resource name the shared module refuses (load would
// refuse it too) stops deploy, remove and generate with the module's problems, and nothing is
// applied or deleted.
func TestBrokerVerbsStopOnARefusedResource(t *testing.T) {
	cfg := haCfg()
	cfg.K8s.Name = "Bad_Name"
	rr := fakeFrom(replies{})
	c := NewCluster(rr, cfg, nil, nil)
	ctx := context.Background()
	for name, err := range map[string]error{
		"deploy":   c.DeployBroker(ctx),
		"remove":   c.DeleteBroker(ctx, false),
		"generate": func() error { _, err := GenBroker(cfg); return err }(),
	} {
		if err == nil || !strings.Contains(err.Error(), "cannot be written") {
			t.Errorf("%s: want the module's problems, got %v", name, err)
		}
	}
	for _, call := range rr.Calls() {
		if viaRunInput(call) {
			t.Errorf("nothing may be applied or deleted: %s %v", call.Argv[0], call.Args())
		}
	}
}

// TestDeleteBrokerStopsOnARefusedPermissionOrAFailedDelete: a refused probe stops the removal
// before anything is deleted, and a delete that fails is returned, not swallowed.
func TestDeleteBrokerStopsOnARefusedPermissionOrAFailedDelete(t *testing.T) {
	t.Run("refused probe", func(t *testing.T) {
		rr := fakeFrom(replies{canI: "no"})
		if err := NewCluster(rr, loadK8s(t), nil, nil).DeleteBroker(context.Background(), false); err == nil {
			t.Fatal("DeleteBroker must fail when the probe is refused")
		}
		for _, call := range rr.Calls() {
			if viaRunInput(call) {
				t.Errorf("nothing may be deleted after a refusal: %+v", call)
			}
		}
	})
	t.Run("failed delete", func(t *testing.T) {
		rr := fakeFrom(replies{runInputErr: errFake})
		if err := NewCluster(rr, loadK8s(t), nil, nil).DeleteBroker(context.Background(), false); !errors.Is(err, errFake) {
			t.Errorf("DeleteBroker = %v, want the failed delete returned", err)
		}
	})
}
