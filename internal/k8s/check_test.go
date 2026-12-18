package k8s

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/hafio/go-deploy-utility/output"
)

// errFake is a stand-in cluster error shared by the check/prep tests.
var errFake error = exitFailure{"connection refused"}

// exitFailure is a command that ran and exited 1, which is what the runner reports for a
// kubectl that fails; an error without an exit status reads as a command that never started.
type exitFailure struct{ msg string }

func (e exitFailure) Error() string { return e.msg }
func (exitFailure) ExitCode() int   { return 1 }

func TestReachable(t *testing.T) {
	t.Run("reachable", func(t *testing.T) {
		rr := fakeFrom(replies{})
		c := newCluster(rr)
		if err := c.Reachable(context.Background()); err != nil {
			t.Fatalf("Reachable: %v", err)
		}
		got := lastCall(rr)
		if !viaOutput(got) || !eqArgs(argsOf(got), []string{"version", "-o", "json"}) {
			t.Errorf("Reachable argv = %+v, want Output kubectl [version -o json]", got)
		}
	})
	t.Run("unreachable", func(t *testing.T) {
		c := newCluster(fakeFrom(replies{outErr: errFake}))
		if err := c.Reachable(context.Background()); err == nil {
			t.Error("Reachable should fail when the API server errors")
		}
	})
}

// TestCheckStopsProbingWhenUnreachable pins what an unreachable API server costs.
// The report counts a failure, and the reason appears as a [fail] ROW rather than in
// a returned error, and -- the part worth pinning -- no further probe runs: with
// no API server every one of them would fail for the same reason, and three
// identical failures are less useful than one plus three honest skips.
func TestCheckStopsProbingWhenUnreachable(t *testing.T) {
	rr := fakeFrom(replies{outErr: errFake})
	buf := &bytes.Buffer{}
	c := NewCluster(rr, loadK8s(t), nil, buf)
	c.Tally = &output.Tally{}
	// The list ran to its end, so it returns nil; the [fail] row is counted for the summary.
	if err := c.Check(context.Background()); err != nil {
		t.Fatalf("Check returned %v; a list that ran to its end returns no error", err)
	}
	if !c.Tally.Failed() {
		t.Fatal("Check must count a [fail] row when the cluster cannot be reached")
	}
	out := buf.String()
	if !strings.Contains(out, "[fail] api server") || !strings.Contains(out, "cannot reach") {
		t.Errorf("the reachability failure belongs in the report:\n%s", out)
	}
	// The checks that need the cluster say they were skipped, rather than being
	// omitted (which would read as a pass) or repeating the same failure.
	for _, want := range []string{"[skip] permission", "[skip] operator install", "[skip] storage class"} {
		if !strings.Contains(out, want) {
			t.Errorf("report missing %q:\n%s", want, out)
		}
	}
	if len(rr.Calls()) != 1 {
		t.Errorf("Check should stop after the Reachable probe; got %d calls", len(rr.Calls()))
	}
}

func TestResolveStorageClass(t *testing.T) {
	t.Run("configured", func(t *testing.T) {
		cfg := haCfg()
		cfg.K8s.Storage.Class = "chosen"
		rr := fakeFrom(replies{})
		c := NewCluster(rr, cfg, nil, nil)
		got, err := c.resolveStorageClass(context.Background())
		if err != nil || got != "chosen" {
			t.Fatalf("resolveStorageClass = (%q,%v), want (chosen,nil)", got, err)
		}
		if len(rr.Calls()) != 0 {
			t.Errorf("a configured class must not query the cluster; got %d calls", len(rr.Calls()))
		}
	})
	t.Run("single default", func(t *testing.T) {
		rr := fakeFrom(replies{out: []byte("standard\n")})
		c := NewCluster(rr, haCfg(), nil, nil)
		got, err := c.resolveStorageClass(context.Background())
		if err != nil || got != "standard" {
			t.Fatalf("resolveStorageClass = (%q,%v), want (standard,nil)", got, err)
		}
		if a := argsOf(lastCall(rr)); a[0] != "get" || a[1] != "sc" || a[2] != "-o" || !strings.HasPrefix(a[3], "jsonpath=") {
			t.Errorf("default-resolution argv = %v", a)
		}
	})
	t.Run("multiple defaults is an error", func(t *testing.T) {
		c := NewCluster(fakeFrom(replies{out: []byte("a b\n")}), haCfg(), nil, nil)
		if _, err := c.resolveStorageClass(context.Background()); err == nil {
			t.Error("resolveStorageClass should reject multiple default classes")
		}
	})
	t.Run("no default returns empty", func(t *testing.T) {
		c := NewCluster(fakeFrom(replies{out: []byte("")}), haCfg(), nil, nil)
		got, err := c.resolveStorageClass(context.Background())
		if err != nil || got != "" {
			t.Fatalf("resolveStorageClass = (%q,%v), want (\"\",nil)", got, err)
		}
	})
}
