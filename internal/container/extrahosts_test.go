package container

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/hafio/go-deploy-utility/envblock"
	"github.com/hafio/go-deploy-utility/runner/runnertest"

	"github.com/hafio/go-deploy-utility/output"
	"solace/internal/config"
)

// hostsCfg is a podman Config that states extraHosts, which is what makes the quadlet
// write AddHost= and so need podman 5.3 (podman.Floor).
func hostsCfg() *config.Config {
	cfg := ctrCfg(config.Podman, "false")
	cfg.ExtraHosts = []envblock.ExtraHost{{IP: "10.0.0.5", Hostnames: []string{"mq1.internal"}}}
	return cfg
}

// podmanVersion answers the `podman version` probe with v and every other probe with nothing.
func podmanVersion(rr *runnertest.Fake, v string) {
	capOutFor(rr, func(_ string, args []string) []byte {
		if len(args) > 0 && args[0] == "version" {
			return []byte(v + "\n")
		}
		return nil
	})
}

// TestExtraHostsBelowThePodmanFloor: a podman older than 5.3 cannot load the AddHost= key a
// unit writes for extraHosts. Validating, that is an error that ends with what to do; on a
// deploy it is a warning and the deploy goes on, since the host's podman may carry the key
// back-ported and only a start tells.
func TestExtraHostsBelowThePodmanFloor(t *testing.T) {
	m, rr, buf := newCapMgr(hostsCfg(), config.Podman)
	podmanVersion(rr, "5.2.1")

	err := m.checkExtraHostsFloor(context.Background(), true)
	if err == nil {
		t.Fatal("validating with podman 5.2 and extraHosts must be an error")
	}
	for _, want := range []string{"extraHosts", "5.2", "5.3"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error should mention %q: %v", want, err)
		}
	}
	if !strings.HasSuffix(err.Error(), "or remove extraHosts") {
		t.Errorf("the error should end with what to do: %v", err)
	}

	buf.Reset()
	if err := m.checkExtraHostsFloor(context.Background(), false); err != nil {
		t.Fatalf("a deploy must go on below the floor, got %v", err)
	}
	if out := buf.String(); !strings.Contains(out, "extraHosts") || !strings.Contains(out, "The deploy goes on") ||
		!strings.Contains(out, "or remove extraHosts") {
		t.Errorf("a deploy should warn and say it goes on:\n%s", out)
	}
}

// TestExtraHostsAtOrAboveThePodmanFloor: 5.3 and later pass without a word.
func TestExtraHostsAtOrAboveThePodmanFloor(t *testing.T) {
	for _, v := range []string{"5.3.0", "5.8.2", "6.0.0", "v5.3.1-rc1"} {
		m, rr, buf := newCapMgr(hostsCfg(), config.Podman)
		podmanVersion(rr, v)
		buf.Reset()
		if err := m.checkExtraHostsFloor(context.Background(), true); err != nil {
			t.Errorf("podman %s meets the floor, got %v", v, err)
		}
		if strings.Contains(buf.String(), "extraHosts") {
			t.Errorf("podman %s meets the floor, so no warning:\n%s", v, buf.String())
		}
	}
}

// TestExtraHostsWithAnUnreadablePodmanVersion: a version that cannot be read, or a probe that
// fails, is a warning in both modes and never an error -- validate may run on a machine that
// is not the deploy host.
func TestExtraHostsWithAnUnreadablePodmanVersion(t *testing.T) {
	for name, arrange := range map[string]func(*runnertest.Fake){
		"garbage":     func(rr *runnertest.Fake) { podmanVersion(rr, "podman is not here") },
		"empty":       func(rr *runnertest.Fake) { podmanVersion(rr, "") },
		"probe fails": func(rr *runnertest.Fake) { capOutErr(rr, errors.New("no such file")) },
	} {
		for _, validating := range []bool{true, false} {
			m, rr, buf := newCapMgr(hostsCfg(), config.Podman)
			arrange(rr)
			buf.Reset()
			if err := m.checkExtraHostsFloor(context.Background(), validating); err != nil {
				t.Errorf("%s (validating=%v): an unreadable version must not be an error, got %v", name, validating, err)
			}
			if out := buf.String(); !strings.Contains(out, "extraHosts was not checked") {
				t.Errorf("%s (validating=%v): want a warning that the check was skipped:\n%s", name, validating, out)
			}
		}
	}
}

// TestExtraHostsFloorAsksOnlyWhenItMatters: no probe runs without extraHosts, on docker
// (whose compose file takes extra_hosts on any release), or under the Echo runner.
func TestExtraHostsFloorAsksOnlyWhenItMatters(t *testing.T) {
	m, rr, _ := newCapMgr(ctrCfg(config.Podman, "false"), config.Podman)
	if err := m.checkExtraHostsFloor(context.Background(), true); err != nil || len(capCalls(rr)) != 0 {
		t.Errorf("no extraHosts: want no probe and no error, got %v after %d calls", err, len(capCalls(rr)))
	}

	dcfg := ctrCfg(config.Docker, "false")
	dcfg.ExtraHosts = hostsCfg().ExtraHosts
	m, rr, _ = newCapMgr(dcfg, config.Docker)
	if err := m.checkExtraHostsFloor(context.Background(), true); err != nil || len(capCalls(rr)) != 0 {
		t.Errorf("docker: want no probe and no error, got %v after %d calls", err, len(capCalls(rr)))
	}

	m, buf := newEchoMgr(hostsCfg(), config.Podman)
	if err := m.checkExtraHostsFloor(context.Background(), true); err != nil || strings.Contains(buf.String(), "version") {
		t.Errorf("echo: want nothing probed, got %v:\n%s", err, buf.String())
	}
}

// TestCheckHoldsExtraHostsToThePodmanFloor: the floor is part of Check, so `validate` fails
// on a podman below 5.3 when extraHosts is stated.
func TestCheckHoldsExtraHostsToThePodmanFloor(t *testing.T) {
	m, rr, buf := newCapMgr(hostsCfg(), config.Podman)
	m.Tally = &output.Tally{}
	podmanVersion(rr, "5.2.0")
	if err := m.Check(context.Background()); err != nil {
		t.Fatalf("Check err = %v, want nil: the failed row is the verdict", err)
	}
	if !m.Tally.Failed() || !strings.Contains(buf.String(), "or remove extraHosts") {
		t.Fatalf("Check should fail on the floor, with the remedy on its row:\n%s", buf.String())
	}
}

// TestDeployStopsOnARefusedArtifact: a description the shared module refuses at render (here a
// router name that is not a host name, which load would also refuse) stops the deploy with the
// module's problems before anything is started, on both engines.
func TestDeployStopsOnARefusedArtifact(t *testing.T) {
	for _, p := range []config.Platform{config.Docker, config.Podman} {
		cfg := ctrCfg(p, "false")
		cfg.Redundancy.Primary.Name = "Bad_Host"
		cfg.Podman.QuadletDir = t.TempDir()
		m, rr, _ := newCapMgr(cfg, p)
		m.Geteuid = func() int { return -1 }
		versionAnswer(rr, "5.2.0\n")
		err := m.Deploy(context.Background(), config.Primary)
		if err == nil || !strings.Contains(err.Error(), "cannot be written") {
			t.Errorf("%s: the deploy should stop on the module's problems, got %v", p, err)
		}
		for _, c := range capCalls(rr) {
			if slices.Contains(c.args, "up") || slices.Contains(c.args, "daemon-reload") || slices.Contains(c.args, "restart") {
				t.Errorf("%s: nothing may be started after a refused artifact: %s %v", p, c.name, c.args)
			}
		}
	}
}
