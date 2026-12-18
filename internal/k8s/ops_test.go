package k8s

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/hafio/go-deploy-utility/runner"
	"github.com/hafio/go-deploy-utility/runner/runnertest"

	"solace/internal/config"
)

func TestDescribeBroker(t *testing.T) {
	rr := fakeFrom(replies{})
	c := newCluster(rr)
	if err := c.DescribeBroker(context.Background(), config.Backup); err != nil {
		t.Fatalf("DescribeBroker: %v", err)
	}
	got := rr.Last()
	want := []string{"describe", "pod", "-n", "solace", "dev-broker-pubsubplus-b-0"}
	if !viaRun(got) || !slices.Equal(got.Args(), want) {
		t.Errorf("DescribeBroker argv = %+v, want Run kubectl %v", got, want)
	}
}

func TestDescribeLB(t *testing.T) {
	rr := fakeFrom(replies{})
	c := newCluster(rr)
	if err := c.DescribeLB(context.Background()); err != nil {
		t.Fatalf("DescribeLB: %v", err)
	}
	got := rr.Last()
	want := []string{"describe", "service/dev-broker-pubsubplus", "-n", "solace"}
	if !viaRun(got) || !slices.Equal(got.Args(), want) {
		t.Errorf("DescribeLB argv = %+v, want Run kubectl %v", got, want)
	}
}

func TestLogs(t *testing.T) {
	rr := fakeFrom(replies{})
	c := newCluster(rr)
	if err := c.Logs(context.Background(), config.Primary, runner.LogOptions{Follow: true, Tail: 100}); err != nil {
		t.Fatalf("Logs: %v", err)
	}
	got := rr.Last()
	want := []string{"logs", "dev-broker-pubsubplus-p-0", "-n", "solace", "-f", "--tail", "100"}
	if !viaRun(got) || !slices.Equal(got.Args(), want) {
		t.Errorf("Logs argv = %+v, want Run kubectl %v", got, want)
	}
}

func TestCLIAndShellAreInteractive(t *testing.T) {
	t.Run("cli", func(t *testing.T) {
		rr := fakeFrom(replies{})
		c := newCluster(rr)
		if err := c.CLI(context.Background(), config.Monitor); err != nil {
			t.Fatalf("CLI: %v", err)
		}
		got := rr.Last()
		want := []string{"exec", "-i", "-t", "dev-broker-pubsubplus-m-0", "-n", "solace", "--", "cli", "-A"}
		if !viaAttach(got) || !slices.Equal(got.Args(), want) {
			t.Errorf("CLI argv = %+v, want RunInteractive kubectl %v", got, want)
		}
	})
	t.Run("shell", func(t *testing.T) {
		rr := fakeFrom(replies{})
		c := newCluster(rr)
		if err := c.Shell(context.Background(), config.Primary); err != nil {
			t.Fatalf("Shell: %v", err)
		}
		got := rr.Last()
		want := []string{"exec", "-i", "-t", "dev-broker-pubsubplus-p-0", "-n", "solace", "--", "bash"}
		if !viaAttach(got) || !slices.Equal(got.Args(), want) {
			t.Errorf("Shell argv = %+v, want RunInteractive kubectl %v", got, want)
		}
	})
}

func TestCopyFrom(t *testing.T) {
	t.Run("downloads each file under its basename", func(t *testing.T) {
		rr := fakeFrom(replies{})
		buf := &bytes.Buffer{}
		c := NewCluster(rr, haCfg(), nil, buf)
		files := []string{"/usr/sw/jail/logs/a.log", "/tmp/b.tgz"}
		if err := c.CopyFrom(context.Background(), config.Primary, files); err != nil {
			t.Fatalf("CopyFrom: %v", err)
		}
		if len(rr.Calls()) != 2 {
			t.Fatalf("CopyFrom made %d calls, want 2", len(rr.Calls()))
		}
		want := []string{"cp", "-n", "solace", "dev-broker-pubsubplus-p-0:/usr/sw/jail/logs/a.log", "a.log"}
		if got := rr.Calls()[0]; !viaRun(got) || !slices.Equal(got.Args(), want) {
			t.Errorf("CopyFrom call[0] = %+v, want Run kubectl %v", got, want)
		}
	})
	t.Run("empty file list is an error", func(t *testing.T) {
		c := newCluster(fakeFrom(replies{}))
		if err := c.CopyFrom(context.Background(), config.Primary, nil); err == nil {
			t.Error("CopyFrom with no files should error")
		}
	})
	t.Run("aggregates copy failures", func(t *testing.T) {
		rr := fakeFrom(replies{runErr: errFake})
		buf := &bytes.Buffer{}
		c := NewCluster(rr, haCfg(), nil, buf)
		err := c.CopyFrom(context.Background(), config.Primary, []string{"x", "y"})
		if err == nil {
			t.Fatal("CopyFrom should fail loud when a copy fails")
		}
		if len(rr.Calls()) != 2 {
			t.Errorf("all files should be attempted; got %d calls", len(rr.Calls()))
		}
	})
}

func TestCopyInto(t *testing.T) {
	t.Run("uploads into the target dir", func(t *testing.T) {
		rr := fakeFrom(replies{})
		buf := &bytes.Buffer{}
		c := NewCluster(rr, haCfg(), nil, buf)
		if err := c.CopyInto(context.Background(), config.Backup, []string{"local.cli"}, "/usr/sw/jail"); err != nil {
			t.Fatalf("CopyInto: %v", err)
		}
		got := rr.Last()
		want := []string{"cp", "-n", "solace", "local.cli", "dev-broker-pubsubplus-b-0:/usr/sw/jail"}
		if !viaRun(got) || !slices.Equal(got.Args(), want) {
			t.Errorf("CopyInto argv = %+v, want Run kubectl %v", got, want)
		}
	})
	t.Run("defaults the target dir to .", func(t *testing.T) {
		rr := fakeFrom(replies{})
		buf := &bytes.Buffer{}
		c := NewCluster(rr, haCfg(), nil, buf)
		if err := c.CopyInto(context.Background(), config.Primary, []string{"local.cli"}, ""); err != nil {
			t.Fatalf("CopyInto: %v", err)
		}
		got := rr.Last()
		want := []string{"cp", "-n", "solace", "local.cli", "dev-broker-pubsubplus-p-0:."}
		if !slices.Equal(got.Args(), want) {
			t.Errorf("CopyInto default-dir argv = %v, want %v", got.Args(), want)
		}
	})
	t.Run("empty file list is an error", func(t *testing.T) {
		c := newCluster(fakeFrom(replies{}))
		if err := c.CopyInto(context.Background(), config.Primary, nil, ""); err == nil {
			t.Error("CopyInto with no files should error")
		}
	})
	t.Run("aggregates copy failures", func(t *testing.T) {
		rr := fakeFrom(replies{runErr: errFake})
		buf := &bytes.Buffer{}
		c := NewCluster(rr, haCfg(), nil, buf)
		err := c.CopyInto(context.Background(), config.Backup, []string{"x", "y"}, "/tmp")
		if err == nil {
			t.Fatal("CopyInto should fail loud when a copy fails")
		}
		if len(rr.Calls()) != 2 {
			t.Errorf("all files should be attempted; got %d calls", len(rr.Calls()))
		}
	})
}

// TestRestartPod covers the manualPodRestart step: delete the pod, then wait for
// the statefulset to bring it back, bounded like every other rollout wait.
func TestRestartPod(t *testing.T) {
	rr := fakeFrom(replies{})
	c := newCluster(rr)
	if err := c.RestartPod(context.Background(), config.Backup); err != nil {
		t.Fatalf("RestartPod: %v", err)
	}
	if len(rr.Calls()) != 3 {
		t.Fatalf("RestartPod made %d calls, want 3 (probe + delete + rollout status)", len(rr.Calls()))
	}
	wantProbe := []string{"auth", "can-i", "delete", "pods", "-n", "solace"}
	if !slices.Equal((rr.Calls()[0]).Args(), wantProbe) {
		t.Errorf("probe argv = %v, want %v", (rr.Calls()[0]).Args(), wantProbe)
	}
	wantDelete := []string{"delete", "pod", "dev-broker-pubsubplus-b-0", "-n", "solace", "--ignore-not-found", "--timeout=300s"}
	if !slices.Equal((rr.Calls()[1]).Args(), wantDelete) {
		t.Errorf("delete argv = %v, want %v", (rr.Calls()[1]).Args(), wantDelete)
	}
	wantWait := []string{"rollout", "status", "statefulset/dev-broker-pubsubplus-b", "-n", "solace", "--timeout=300s"}
	if !slices.Equal((rr.Calls()[2]).Args(), wantWait) {
		t.Errorf("rollout argv = %v, want %v", (rr.Calls()[2]).Args(), wantWait)
	}
}

// forbiddenRollout is what kubectl prints to stderr when RBAC refuses a rollout wait, which
// kube.Forbidden recognises.
const forbiddenRollout = `Error from server (Forbidden): statefulsets.apps "dev-broker-pubsubplus-b" is forbidden: ` +
	`User "u" cannot get resource "statefulsets" in API group "apps" in the namespace "solace"` + "\n"

// TestRestartPodWarnsWhenTheRolloutWaitIsRefused: the wait is a convenience over a pod
// that is already deleted, so a refusal of it (kube.Forbidden on kubectl's stderr) is a
// warning naming the StatefulSet, and the step succeeds. A timeout is a real result and
// still fails with the step's own message.
func TestRestartPodWarnsWhenTheRolloutWaitIsRefused(t *testing.T) {
	rr := fakeFrom(replies{runErrQueue: []error{nil, errFake}, stderrQueue: []string{forbiddenRollout}})
	log, buf := logBuf()
	c := NewCluster(rr, haCfg(), log, nil)
	if err := c.RestartPod(context.Background(), config.Backup); err != nil {
		t.Fatalf("a refused wait must warn, not fail the restart: %v", err)
	}
	for _, want := range []string{"rollout wait for statefulset/dev-broker-pubsubplus-b was refused", "the change was applied"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("warning should contain %q:\n%s", want, buf.String())
		}
	}
	if len(rr.Calls()) != 3 {
		t.Errorf("calls = %+v, want the probe, the delete and the one refused wait", rr.Calls())
	}

	rr = fakeFrom(replies{runErrQueue: []error{nil, errFake}, stderrQueue: []string{"error: timed out waiting for the condition\n"}})
	err := NewCluster(rr, haCfg(), nil, nil).RestartPod(context.Background(), config.Backup)
	if err == nil || !strings.Contains(err.Error(), "did not become ready within 5m0s") {
		t.Errorf("a timeout must still fail with the step's own message, got %v", err)
	}
}

// TestRestartPodDeleteFails proves the pod-delete failing outright (RBAC denied,
// etc.) surfaces its own distinct, actionable message and never reaches the
// rollout-status wait -- only the rollout-wait failure was tested before, via
// RestartRolling's runErrQueue.
func TestRestartPodDeleteFails(t *testing.T) {
	rr := fakeFrom(replies{runErr: errFake})
	c := newCluster(rr)
	err := c.RestartPod(context.Background(), config.Backup)
	if err == nil || !strings.Contains(err.Error(), "deleting pod") {
		t.Fatalf("RestartPod error = %v, want it to wrap \"deleting pod\"", err)
	}
	if len(rr.Calls()) != 2 {
		t.Errorf("RestartPod should stop before the rollout wait; got %d calls (probe + delete)", len(rr.Calls()))
	}
}

// TestRestartPodRefusedProbeDeletesNothing: `delete` on pods is asked before the delete, and
// a "no" or a server that cannot answer ends the restart there -- no delete, no wait.
func TestRestartPodRefusedProbeDeletesNothing(t *testing.T) {
	for _, tc := range []struct {
		name string
		rr   *runnertest.Fake
	}{
		{"refused", fakeFrom(replies{canI: "no"})},
		{"unanswered", fakeFrom(replies{canIErr: errFake})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := newCluster(tc.rr).RestartPod(context.Background(), config.Backup)
			if err == nil {
				t.Fatal("RestartPod must fail when the probe is not answered yes")
			}
			if len(tc.rr.Calls()) != 1 || !isCanI((tc.rr.Calls()[0]).Args()) {
				t.Errorf("calls = %+v, want the probe alone: nothing may be deleted or waited for", tc.rr.Calls())
			}
		})
	}
}

func TestRestartRolling(t *testing.T) {
	t.Run("HA bounces all three in order", func(t *testing.T) {
		rr := fakeFrom(replies{})
		c := newCluster(rr)
		if err := c.RestartRolling(context.Background()); err != nil {
			t.Fatalf("RestartRolling: %v", err)
		}
		if len(rr.Calls()) != 7 {
			t.Fatalf("RestartRolling(HA) made %d calls, want 7 (one probe, then delete+wait x3)", len(rr.Calls()))
		}
		if !isCanI((rr.Calls()[0]).Args()) {
			t.Errorf("the first call = %v, want the one `delete pods` probe", (rr.Calls()[0]).Args())
		}
		// Monitor first, primary last: the delete calls carry the pod names.
		for i, want := range []string{"dev-broker-pubsubplus-m-0", "dev-broker-pubsubplus-b-0", "dev-broker-pubsubplus-p-0"} {
			if got := (rr.Calls()[1+i*2]).Args()[2]; got != want {
				t.Errorf("delete %d targeted %q, want %q", i, got, want)
			}
		}
		probes := 0
		for _, c := range rr.Calls() {
			if isCanI(c.Args()) {
				probes++
			}
		}
		if probes != 1 {
			t.Errorf("%d probes, want one for the whole roll, not one per pod", probes)
		}
	})
	t.Run("standalone bounces only the primary", func(t *testing.T) {
		rr := fakeFrom(replies{})
		c := NewCluster(rr, saCfg(), nil, nil)
		if err := c.RestartRolling(context.Background()); err != nil {
			t.Fatalf("RestartRolling: %v", err)
		}
		if len(rr.Calls()) != 3 {
			t.Fatalf("RestartRolling(standalone) made %d calls, want 3 (probe, delete, wait)", len(rr.Calls()))
		}
	})
	t.Run("a refused wait warns and the roll continues to the next role", func(t *testing.T) {
		// Every wait is refused; each pod was still deleted, so each role is restarted.
		rr := fakeFrom(replies{
			runErrQueue: []error{nil, errFake, nil, errFake, nil, errFake},
			stderrQueue: []string{forbiddenRollout, forbiddenRollout, forbiddenRollout},
		})
		log, buf := logBuf()
		c := NewCluster(rr, haCfg(), log, nil)
		if err := c.RestartRolling(context.Background()); err != nil {
			t.Fatalf("RestartRolling with every wait refused: %v", err)
		}
		if len(rr.Calls()) != 7 {
			t.Errorf("RestartRolling made %d calls, want 7 -- a refused wait must not stop the roll", len(rr.Calls()))
		}
		if n := strings.Count(buf.String(), "was refused"); n != 3 {
			t.Errorf("%d warnings, want one per role:\n%s", n, buf.String())
		}
	})
	t.Run("a failed restart stops before the next role", func(t *testing.T) {
		// Let the monitor's delete succeed, then fail the readiness wait: a pod that
		// never comes back must not be followed by bouncing the next one.
		rr := fakeFrom(replies{runErrQueue: []error{nil, errFake}})
		c := newCluster(rr)
		err := c.RestartRolling(context.Background())
		if err == nil || !strings.Contains(err.Error(), "did not become ready") {
			t.Fatalf("RestartRolling should fail loud on a pod that stays down, got %v", err)
		}
		if len(rr.Calls()) != 3 {
			t.Errorf("RestartRolling made %d calls, want 3 -- it must not continue to the next role", len(rr.Calls()))
		}
	})
	t.Run("a refused probe deletes no pod", func(t *testing.T) {
		rr := fakeFrom(replies{canI: "no"})
		if err := newCluster(rr).RestartRolling(context.Background()); err == nil {
			t.Fatal("RestartRolling must fail when the probe is refused")
		}
		if len(rr.Calls()) != 1 || !isCanI((rr.Calls()[0]).Args()) {
			t.Errorf("calls = %+v, want the probe alone", rr.Calls())
		}
	})
}

func TestReplicasStart(t *testing.T) {
	t.Run("HA scales and waits for all three roles", func(t *testing.T) {
		rr := fakeFrom(replies{})
		c := newCluster(rr) // haCfg
		if err := c.ReplicasStart(context.Background()); err != nil {
			t.Fatalf("ReplicasStart: %v", err)
		}
		if len(rr.Calls()) != 7 {
			t.Fatalf("ReplicasStart(HA) made %d calls, want 7 (one probe, then scale+rollout x3)", len(rr.Calls()))
		}
		wantProbe := []string{"auth", "can-i", "patch", "statefulsets", "--subresource", "scale", "-n", "solace"}
		wantScale := []string{"scale", "statefulset/dev-broker-pubsubplus-p", "-n", "solace", "--replicas=1"}
		wantRollout := []string{"rollout", "status", "statefulset/dev-broker-pubsubplus-p", "-n", "solace", "--timeout=300s"}
		if !slices.Equal((rr.Calls()[0]).Args(), wantProbe) {
			t.Errorf("probe argv = %v, want %v", (rr.Calls()[0]).Args(), wantProbe)
		}
		if !slices.Equal((rr.Calls()[1]).Args(), wantScale) {
			t.Errorf("scale argv = %v, want %v", (rr.Calls()[1]).Args(), wantScale)
		}
		if !slices.Equal((rr.Calls()[2]).Args(), wantRollout) {
			t.Errorf("rollout argv = %v, want %v", (rr.Calls()[2]).Args(), wantRollout)
		}
	})
	t.Run("standalone scales only the primary", func(t *testing.T) {
		rr := fakeFrom(replies{})
		c := NewCluster(rr, saCfg(), nil, nil)
		if err := c.ReplicasStart(context.Background()); err != nil {
			t.Fatalf("ReplicasStart: %v", err)
		}
		if len(rr.Calls()) != 3 {
			t.Fatalf("ReplicasStart(standalone) made %d calls, want 3 (probe, scale, wait)", len(rr.Calls()))
		}
	})
	t.Run("a refused wait warns and the step succeeds", func(t *testing.T) {
		// The primary scales, its wait is refused (Forbidden), and the rest go on.
		rr := fakeFrom(replies{runErrQueue: []error{nil, errFake}, stderrQueue: []string{forbiddenRollout}})
		log, buf := logBuf()
		c := NewCluster(rr, haCfg(), log, nil)
		if err := c.ReplicasStart(context.Background()); err != nil {
			t.Fatalf("a refused wait must warn, not fail the start: %v", err)
		}
		if len(rr.Calls()) != 7 {
			t.Errorf("ReplicasStart made %d calls, want 7 -- every role is scaled", len(rr.Calls()))
		}
		if !strings.Contains(buf.String(), "rollout wait for statefulset/dev-broker-pubsubplus-p was refused") {
			t.Errorf("want a warning naming the StatefulSet:\n%s", buf.String())
		}
	})
	t.Run("fails loud when a rollout does not become ready", func(t *testing.T) {
		// Let the primary scale succeed, then fail the rollout-status wait that
		// follows it -- the bounded wait's whole purpose is to fail loud here.
		rr := fakeFrom(replies{runErrQueue: []error{nil, errFake}})
		c := newCluster(rr) // haCfg
		err := c.ReplicasStart(context.Background())
		if err == nil || !strings.Contains(err.Error(), "did not become ready") {
			t.Fatalf("ReplicasStart should fail loud on a stuck rollout, got %v", err)
		}
		if len(rr.Calls()) != 3 {
			t.Errorf("ReplicasStart should stop at the first stuck role; got %d calls", len(rr.Calls()))
		}
	})
	t.Run("fails loud when the scale itself fails", func(t *testing.T) {
		// The existing failure test only exercises the rollout-wait failing after a
		// successful scale; the scale command's own failure is a distinct, equally
		// real condition with its own message.
		rr := fakeFrom(replies{runErr: errFake})
		c := newCluster(rr) // haCfg
		err := c.ReplicasStart(context.Background())
		if err == nil || !strings.Contains(err.Error(), "scaling") || !strings.Contains(err.Error(), "up") {
			t.Fatalf("ReplicasStart error = %v, want it to wrap \"scaling ... up\"", err)
		}
		if len(rr.Calls()) != 2 {
			t.Errorf("ReplicasStart should stop before the rollout wait; got %d calls", len(rr.Calls()))
		}
	})
	t.Run("a refused probe scales nothing", func(t *testing.T) {
		rr := fakeFrom(replies{canI: "no"})
		if err := newCluster(rr).ReplicasStart(context.Background()); err == nil {
			t.Fatal("ReplicasStart must fail when the probe is refused")
		}
		if len(rr.Calls()) != 1 || !isCanI((rr.Calls()[0]).Args()) {
			t.Errorf("calls = %+v, want the probe alone: nothing may be scaled or waited for", rr.Calls())
		}
	})
}

func TestReplicasStop(t *testing.T) {
	t.Run("HA scales all three to zero", func(t *testing.T) {
		rr := fakeFrom(replies{})
		c := newCluster(rr)
		if err := c.ReplicasStop(context.Background()); err != nil {
			t.Fatalf("ReplicasStop: %v", err)
		}
		if len(rr.Calls()) != 4 {
			t.Fatalf("ReplicasStop(HA) made %d calls, want 4 (one probe, then 3 scales)", len(rr.Calls()))
		}
		wantProbe := []string{"auth", "can-i", "patch", "statefulsets", "--subresource", "scale", "-n", "solace"}
		if !slices.Equal((rr.Calls()[0]).Args(), wantProbe) {
			t.Errorf("probe argv = %v, want %v", (rr.Calls()[0]).Args(), wantProbe)
		}
		want := []string{"scale", "statefulset/dev-broker-pubsubplus-p", "-n", "solace", "--replicas=0"}
		if !slices.Equal((rr.Calls()[1]).Args(), want) {
			t.Errorf("scale-down argv = %v, want %v", (rr.Calls()[1]).Args(), want)
		}
	})
	t.Run("standalone scales only the primary", func(t *testing.T) {
		rr := fakeFrom(replies{})
		c := NewCluster(rr, saCfg(), nil, nil)
		if err := c.ReplicasStop(context.Background()); err != nil {
			t.Fatalf("ReplicasStop: %v", err)
		}
		if len(rr.Calls()) != 2 {
			t.Fatalf("ReplicasStop(standalone) made %d calls, want 2 (probe, scale)", len(rr.Calls()))
		}
	})
	t.Run("fails loud when the scale-down itself fails", func(t *testing.T) {
		// ReplicasStop had no failure test at all before this: the scale command
		// failing outright is its own real condition with its own message.
		rr := fakeFrom(replies{runErr: errFake})
		c := newCluster(rr)
		err := c.ReplicasStop(context.Background())
		if err == nil || !strings.Contains(err.Error(), "scaling") || !strings.Contains(err.Error(), "down") {
			t.Fatalf("ReplicasStop error = %v, want it to wrap \"scaling ... down\"", err)
		}
		if len(rr.Calls()) != 2 {
			t.Errorf("ReplicasStop should stop at the first failing role; got %d calls", len(rr.Calls()))
		}
	})
	t.Run("a refused probe scales nothing", func(t *testing.T) {
		rr := fakeFrom(replies{canI: "no"})
		if err := newCluster(rr).ReplicasStop(context.Background()); err == nil {
			t.Fatal("ReplicasStop must fail when the probe is refused")
		}
		if len(rr.Calls()) != 1 || !isCanI((rr.Calls()[0]).Args()) {
			t.Errorf("calls = %+v, want the probe alone: nothing may be scaled", rr.Calls())
		}
	})
}
