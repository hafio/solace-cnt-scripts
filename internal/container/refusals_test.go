package container

import (
	"context"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hafio/go-deploy-utility/containercli"
	"github.com/hafio/go-deploy-utility/containercli/inspect"
	"github.com/hafio/go-deploy-utility/envblock"
	"github.com/hafio/go-deploy-utility/runner/runnertest"

	"solace/internal/config"
)

// A client key the module refuses (a program that is not one word) reaches every step that
// builds a client of its own, and each stops there with nothing handed to the runner. These
// rows pin the steps that have a branch for it.

// refusedPodman is a rootless podman Manager whose podman.cli the module refuses.
func refusedPodman() (*Manager, *runnertest.Fake) {
	m, rr, _ := rootlessMgr()
	m.Cfg.Podman.CLI = "two words"
	return m, rr
}

// TestPodmanClientRefusalStopsEveryPodmanStep: the id-map read, the namespace probe, the
// purge and the extraHosts floor each build the podman client first; a refused key fails (or,
// for the read-only probe and the floor, says it could not look) before anything runs.
func TestPodmanClientRefusalStopsEveryPodmanStep(t *testing.T) {
	ctx := context.Background()
	m, rr := refusedPodman()
	fakeEnv(m, nil)
	if err := m.checkIDMapping(ctx, "solace"); err == nil {
		t.Error("checkIDMapping must fail on a refused podman.cli")
	}
	if m.namespaceWritable(ctx, "/opt/solace/data") {
		t.Error("namespaceWritable must be false on a refused podman.cli")
	}
	m.Cfg.Podman.DataDir = "/opt/solace/data"
	if err := m.purgeData(ctx); err == nil {
		t.Error("purgeData must fail on a refused podman.cli")
	}
	if err := m.UpdateServerCertSecret(ctx); err != nil {
		t.Errorf("no certificate configured, nothing to do: %v", err)
	}
	m.Cfg.TLS.Cert, m.Cfg.TLS.CertKey = "/x/c.crt", "/x/c.key"
	_ = certFixture(t, m.Cfg)
	if err := m.UpdateServerCertSecret(ctx); err == nil {
		t.Error("UpdateServerCertSecret must fail on a refused podman.cli")
	}
	if err := m.removePodmanSecrets(ctx, nil); err == nil {
		t.Error("removePodmanSecrets must fail on a refused podman.cli")
	}
	m.Cfg.ExtraHosts = []envblock.ExtraHost{{IP: "10.0.0.5", Hostnames: []string{"db"}}}
	var buf strings.Builder
	m.Log = func(f string, a ...any) { buf.WriteString(f) }
	if err := m.checkExtraHostsFloor(ctx, true); err != nil {
		t.Errorf("an unreadable podman is a warning, not an error: %v", err)
	}
	for _, c := range capCalls(rr) {
		if c.name == "podman" {
			t.Errorf("a refused client reached the runner: %+v", c)
		}
	}
}

// TestSessionRefusalReachesEverySystemdStep: a user session that cannot be found (no runtime
// directory) is the systemd client's error, so the unit calls, the service probe, the restart
// count, the linger row and the limits row each say so rather than reaching systemctl.
func TestSessionRefusalReachesEverySystemdStep(t *testing.T) {
	ctx := context.Background()
	m, rr, _ := rootlessMgr()
	h := fakeEnv(m, nil)
	h.noDir = true
	if _, err := m.systemdClient(ctx); err == nil {
		t.Fatal("systemdClient must fail without a user session")
	}
	if err := m.Start(ctx); err == nil {
		t.Error("a unit call must fail without a user session")
	}
	if _, answered := m.serviceState(ctx); answered {
		t.Error("the service probe must be unanswered without a user session")
	}
	if _, ok := m.restartCount(ctx, inspect.Container{Name: m.name()}); ok {
		t.Error("the restart count must be unknown without a user session")
	}
	if err := m.ensureLinger(ctx, 1000, "solace", false); err == nil {
		t.Error("ensureLinger must fail without a user session")
	}
	if err := m.checkUserManagerLimits(ctx, "solace"); err == nil {
		t.Error("checkUserManagerLimits must fail without a user session")
	}
	for _, c := range capCalls(rr) {
		if c.name == "systemctl" || c.name == "loginctl" {
			t.Errorf("a refused session reached %s: %+v", c.name, c)
		}
	}
}

// TestEnsureUserSessionReadsTheHost covers the Host's three answers: a usable session gives the
// clients their variables and a description, a stat that failed for another reason than absence
// is the probe's error, and no POSIX euid probes nothing.
func TestEnsureUserSessionReadsTheHost(t *testing.T) {
	ctx := context.Background()
	m, _, _ := rootlessMgr()
	fakeEnv(m, nil)
	if err := m.ensureUserSession(ctx); err != nil {
		t.Fatalf("a present runtime directory is a session: %v", err)
	}
	if got := sessionVars(m); got["XDG_RUNTIME_DIR"] != "/run/user/1000" {
		t.Errorf("session variables = %v, want the derived runtime directory", got)
	}

	m, _, _ = rootlessMgr()
	fakeEnv(m, nil).statErr = fs.ErrPermission
	if err := m.ensureUserSession(ctx); err == nil {
		t.Error("a probe that could not run must be the session's error")
	}
	if err := m.ensureUserSession(ctx); err == nil {
		t.Error("the answer is memoised, error included")
	}

	m, _, _ = rootlessMgr()
	fakeEnv(m, nil)
	m.Geteuid = func() int { return -1 }
	if err := m.ensureUserSession(ctx); err != nil || len(m.sessionEnv) != 0 {
		t.Errorf("no POSIX euid: err = %v env = %v, want none", err, m.sessionEnv)
	}
}

// TestDockerClientRefusalStopsEveryEngineStep: a docker.cli the module refuses stops the
// preflight of check, prep, delete and the registry login, the survey, and the compose teardown.
func TestDockerClientRefusalStopsEveryEngineStep(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		call func(m *Manager) error
	}{
		{"check", func(m *Manager) error { return m.Check(ctx) }},
		{"prep", func(m *Manager) error { return m.PrepHost(ctx) }},
		{"delete", func(m *Manager) error { return m.Delete(ctx, false) }},
		{"registry login", func(m *Manager) error { return m.registryLogin(ctx) }},
		{"status --all", func(m *Manager) error { return m.StatusAll(ctx, false) }},
		{"compose teardown", func(m *Manager) error { return m.deleteDocker(ctx) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := badCLICtrCfg()
			cfg.Image.User, cfg.Image.Pass = "u", "p"
			m, rr, _ := newCapMgr(cfg, config.Docker)
			if err := tc.call(m); err == nil {
				t.Error("a refused docker.cli must fail the step")
			}
			if len(capCalls(rr)) != 0 {
				t.Errorf("a refused client reached the runner: %+v", capCalls(rr))
			}
		})
	}
}

// TestPreviewedIsOnlyThePreviewsUnansweredRead: under the Echo runner a read has no answer and
// that is no failure; any other error, and any error from a real runner, stays one.
func TestPreviewedIsOnlyThePreviewsUnansweredRead(t *testing.T) {
	echo, _ := newEchoMgr(ctrCfg(config.Docker, "false"), config.Docker)
	real, _, _ := newCapMgr(ctrCfg(config.Docker, "false"), config.Docker)
	cl, err := echo.engineClient(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	_, _, unanswered := cl.Output(context.Background(), []string{"version"}, containercli.RunOptions{})
	if unanswered == nil || !echo.previewed(unanswered) {
		t.Errorf("an echoed read is the preview's: %v", unanswered)
	}
	if real.previewed(unanswered) {
		t.Error("a real runner has no preview to excuse an error")
	}
	if echo.previewed(nil) {
		t.Error("no error is not a preview")
	}
}

// unitProgramDeploy is a podman Manager over the capturing runner whose quadlet directory is
// a temp dir, for the podman.cli check at deploy.
func unitProgramDeploy(t *testing.T) (*Manager, *runnertest.Fake) {
	t.Helper()
	cfg := ctrCfg(config.Podman, "false")
	cfg.Podman.QuadletDir = t.TempDir()
	m, rr, _ := newCapMgr(cfg, config.Podman)
	m.Geteuid = func() int { return -1 }
	return m, rr
}

// refusedBeforeAnySecret asserts what a refused check leaves: the unit written, systemd
// reloaded, and no secret created and nothing started.
func refusedBeforeAnySecret(t *testing.T, m *Manager, rr *runnertest.Fake, err error, want ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("Deploy must be refused")
	}
	for _, w := range append(want, "the quadlet unit was written", "no secret was created and nothing was started") {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("error = %v, want it to contain %q", err, w)
		}
	}
	for _, c := range capCalls(rr) {
		if c.name == "podman" && len(c.args) > 1 && c.args[0] == "secret" && c.args[1] != "inspect" {
			t.Errorf("a secret command ran before the refusal: %+v", c)
		}
		if c.name == "systemctl" && (slices.Contains(c.args, "start") || slices.Contains(c.args, "restart")) {
			t.Errorf("the unit was started or restarted after the refusal: %+v", c)
		}
	}
	if !fileExists(filepath.Join(m.Cfg.Podman.QuadletDir, "sol-pod.container")) {
		t.Error("the unit must have been written before the check")
	}
}

// TestDeployPodmanRefusesAProgramSystemdDoesNotRun: podman.cli and the program systemd runs
// for the unit must be the same file, read after the unit is written and systemd reloaded and
// before any secret is created; a mismatch names both and refuses the deploy.
func TestDeployPodmanRefusesAProgramSystemdDoesNotRun(t *testing.T) {
	m, rr := unitProgramDeploy(t)
	m.Cfg.Podman.CLI = "/opt/other/podman"
	m.ProgramResolver = func(p string) (string, error) { return p, nil }
	err := m.Deploy(context.Background(), config.Primary)
	refusedBeforeAnySecret(t, m, rr, err, "/opt/other/podman", "/usr/bin/podman")
}

// TestDeployPodmanRefusesWhenTheUnitsProgramCannotBeRead: systemd printing no ExecStart
// program is an unanswered read, which refuses the deploy as a mismatch does.
func TestDeployPodmanRefusesWhenTheUnitsProgramCannotBeRead(t *testing.T) {
	m, rr := unitProgramDeploy(t)
	capOutFor(rr, func(name string, args []string) []byte {
		if name == "systemctl" && slices.Contains(args, "show") {
			return []byte("ExecStart=\n")
		}
		return nil
	})
	err := m.Deploy(context.Background(), config.Primary)
	refusedBeforeAnySecret(t, m, rr, err, "reading the program systemd runs for sol-pod.service")
}

// TestDeployPodmanAcceptsTheSameProgramThroughALink: a podman.cli that resolves to the unit's
// program (here through the resolver's link) deploys, and the check ran after the reload.
func TestDeployPodmanAcceptsTheSameProgramThroughALink(t *testing.T) {
	m, rr := unitProgramDeploy(t)
	m.Cfg.Podman.CLI = "podman-link"
	m.ProgramResolver = func(p string) (string, error) {
		if p == "podman-link" {
			return "/usr/bin/podman", nil
		}
		return fakeProgramResolver(p)
	}
	if err := m.Deploy(context.Background(), config.Primary); err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	reload, show := -1, -1
	for i, c := range capCalls(rr) {
		if c.name == "systemctl" && slices.Contains(c.args, "daemon-reload") {
			reload = i
		}
		if c.name == "systemctl" && slices.Contains(c.args, "ExecStart") {
			show = i
		}
	}
	if reload < 0 || show < reload {
		t.Errorf("the program is read after the reload (reload %d, show %d):\n%+v", reload, show, capCalls(rr))
	}
}

// TestDeployPodmanPreviewSkipsTheProgramCheck: under the Echo runner nothing runs, so the
// check asks nothing and refuses nothing, whatever podman.cli names.
func TestDeployPodmanPreviewSkipsTheProgramCheck(t *testing.T) {
	cfg := ctrCfg(config.Podman, "false")
	cfg.Podman.QuadletDir = t.TempDir()
	cfg.Podman.CLI = "/opt/other/podman"
	m, buf := newEchoMgr(cfg, config.Podman)
	if err := m.Deploy(context.Background(), config.Primary); err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	if strings.Contains(buf.String(), "ExecStart") {
		t.Errorf("the preview must not ask systemd for the program:\n%s", buf)
	}
}

// certUpdateHost is a podman Manager with a certificate on disk and an empty store, over a
// host that answers as podmanHost does, for UpdateServerCertSecret.
func certUpdateHost(t *testing.T) (*Manager, *runnertest.Fake) {
	t.Helper()
	cfg := ctrCfg(config.Podman, "false")
	certFixture(t, cfg)
	m, rr, _ := newCapMgr(cfg, config.Podman)
	m.Geteuid = func() int { return -1 }
	podmanHost(rr, "active", map[string]string{})
	return m, rr
}

func secretCreated(rr *runnertest.Fake) bool {
	for _, c := range capCalls(rr) {
		if c.name == "podman" && len(c.args) > 1 && c.args[0] == "secret" && c.args[1] == "create" {
			return true
		}
	}
	return false
}

// TestUpdateServerCertSecretHoldsPodmanCLIToTheUnitsProgram: the certificate secret is
// mounted by the unit at its next start, so it is written only when podman.cli is the podman
// systemd runs for the unit; a mismatch writes no secret and says so, a match writes it.
func TestUpdateServerCertSecretHoldsPodmanCLIToTheUnitsProgram(t *testing.T) {
	t.Run("a mismatch writes no secret", func(t *testing.T) {
		m, rr := certUpdateHost(t)
		m.Cfg.Podman.CLI = "/opt/other/podman"
		m.ProgramResolver = func(p string) (string, error) { return p, nil }
		err := m.UpdateServerCertSecret(context.Background())
		if err == nil || !strings.Contains(err.Error(), "no secret was written") ||
			!strings.Contains(err.Error(), "/opt/other/podman") {
			t.Fatalf("err = %v, want a refusal saying no secret was written and naming the program", err)
		}
		if secretCreated(rr) {
			t.Errorf("a secret was created despite the refusal:\n%+v", capCalls(rr))
		}
	})
	t.Run("a match writes the secret", func(t *testing.T) {
		m, rr := certUpdateHost(t)
		if err := m.UpdateServerCertSecret(context.Background()); err != nil {
			t.Fatalf("UpdateServerCertSecret: %v", err)
		}
		if !secretCreated(rr) {
			t.Errorf("the certificate secret should be written:\n%+v", capCalls(rr))
		}
	})
}

// TestUpdateServerCertSecretPreviewSkipsTheProgramCheck: under the Echo runner nothing runs,
// so the check asks systemd nothing and refuses nothing.
func TestUpdateServerCertSecretPreviewSkipsTheProgramCheck(t *testing.T) {
	cfg := ctrCfg(config.Podman, "false")
	certFixture(t, cfg)
	cfg.Podman.CLI = "/opt/other/podman"
	m, buf := newEchoMgr(cfg, config.Podman)
	if err := m.UpdateServerCertSecret(context.Background()); err != nil {
		t.Fatalf("UpdateServerCertSecret: %v", err)
	}
	if strings.Contains(buf.String(), "ExecStart") {
		t.Errorf("the preview must not ask systemd for the program:\n%s", buf)
	}
}
