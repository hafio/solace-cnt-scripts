package container

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/hafio/go-deploy-utility/atomicfile"
	"github.com/hafio/go-deploy-utility/containerart/quadlet"
	"github.com/hafio/go-deploy-utility/containercli"
	"github.com/hafio/go-deploy-utility/podman"
	"github.com/hafio/go-deploy-utility/rootless"
	"github.com/hafio/go-deploy-utility/runner"
	"github.com/hafio/go-deploy-utility/systemd"

	"github.com/hafio/go-deploy-utility/output"
	"solace/internal/broker"
	"solace/internal/config"
	"solace/internal/engine"
	"solace/internal/render"
)

// reportKeyWidth is the key column shared by the whole `check` report, matching
// k8s.reportKeyWidth for the same reason: CheckEnv writes what is known locally,
// then the engine, nofile and DNS probes each add a line of their own, so no one
// call site sees every key.
const reportKeyWidth = 15

// Manager deploys and operates the single broker container on THIS host -- the
// container analog of k8s.Cluster. Where k8s.Cluster drives every pod in a
// namespace from one control point, a container host runs one broker, so the
// Manager's operations are node-local and the HA coordination (the redundancy
// test) is a per-host handshake handled in package broker. Every mutating
// command routes through the runner.Runner, so the Echo runner records without running.
// Manager is the one holder that may pass environment to a child -- the compose deploy and
// the rootless podman session variables, both handed to the clients' own Env -- so R is the
// runner as given; every other holder wraps its runner in engine.NoEnv. The shared module's
// clients (containercli, podman, systemd) are built from it per call, with engine.Setup.
type Manager struct {
	R   runner.Runner
	Cfg *config.Config
	P   config.Platform
	// Log is the RAW line sink for progress: one already-formatted line, emitted
	// verbatim to stderr by the caller. The `    :: ` and `[tag]` prefixes come
	// from the shared output Sink built over it (progress below), never from a
	// call site. nil discards.
	Log func(format string, args ...any)
	Out io.Writer // user-facing output; nil -> os.Stdout
	In  io.Reader // reserved for prompts; nil -> os.Stdin

	// Resolve reports whether a hostname resolves; a seam over net.LookupHost so
	// Check/PrepHost DNS probes are testable. NewManager sets the default.
	Resolve func(host string) bool
	// Geteuid reports this process's effective uid; a seam over os.Geteuid so the
	// podman rootless/rootful guard is testable where the host has no
	// effective uid (-1). NewManager sets the default.
	Geteuid func() int
	// Host is what the host reads go through: the sub-id files, /proc/self/limits, the
	// runtime directory, the account lookup and the environment, none of which starts a
	// child. NewManager sets rootless.OSHost; a test fills the reads it needs.
	Host rootless.Host
	// ProgramResolver resolves a program to its real file for the podman.cli check
	// (checkUnitProgram): nil is podman.OSResolver(), which reads the host; a test fills a
	// fake so the comparison needs no files.
	ProgramResolver podman.Resolver

	// The memoised result of ensureUserSession (rootless.go). Every systemctl call
	// funnels through it, so it must probe once per run rather than once per
	// command; sessionDesc is what the `user session` report row prints and
	// sessionEnv the variables the podman, systemd and engine clients carry (rootless
	// podman only, and only the ones the environment did not already hold).
	sessionOnce bool
	sessionErr  error
	sessionDesc string
	sessionEnv  []string
	// RestartApproved is --restart on `deploy broker`: it pre-approves restarting or
	// recreating a running broker whose artifact or secrets changed, so nothing is
	// asked, and it also recreates one that did not change. It is an approval, not
	// an instruction for any other command: Restart() is the one that bounces a
	// broker on purpose.
	RestartApproved bool
	// Confirm asks the operator a yes/no question before a deploy restarts or
	// recreates a running broker. An error is a question that could not be asked (no
	// terminal and no --no-prompt) and fails the deploy; (false, nil) is a "no", which
	// leaves the host as it was. nil declines, which is what a Manager built without
	// the CLI must do: re-deploying should never bounce a running broker unattended.
	// The CLI wires it to the shared confirmation gate, where --no-prompt approves.
	Confirm func(question string) (bool, error)
	// Tally counts the tagged rows both sinks print, so the command that set it can end a list
	// or a report with output.Summary. nil counts nothing.
	Tally *output.Tally
	// EngineChecked is true once `<runtime> info` has answered for this command (Preflight sets it),
	// so a command that reaches the engine through two entries, or whose caller already ran the
	// check before it asked anything, asks the engine once. A caller that ran the check on another
	// Manager of the same command sets it. A refused check leaves it false.
	EngineChecked bool
	// validating is true while Check runs: a failed check then carries its remedy on its own
	// [fail] row (failRow) in place of in the error it returns, which is then marked reported.
	validating bool
	// SysctlDropIn is where a raised fs.nr_open is persisted (limits.go). A field
	// rather than a constant so a test can point it at a temp directory instead of
	// writing to /etc. NewManager sets the default.
	SysctlDropIn string
}

// NewManager builds a container host Manager over the given runner, config and
// platform. It defaults Resolve to a net.LookupHost seam and Geteuid to os.Geteuid.
// In is left for the caller to set.
//
// There is deliberately no PSK generator here any more. This tool used to invent the
// redundancy pre-shared key on a first HA deploy and rewrite the env file it was handed;
// the key is the operator's to make now (config.validateContainerPSK refuses an empty one
// and prints the openssl command), and nothing in this package writes to an env file.
func NewManager(r runner.Runner, cfg *config.Config, p config.Platform, log func(string, ...any), out io.Writer) *Manager {
	return &Manager{
		R:       r,
		Cfg:     cfg,
		P:       p,
		Log:     log,
		Out:     out,
		Resolve: func(host string) bool { _, err := net.LookupHost(host); return err == nil },
		Geteuid: os.Geteuid,
		Host:    rootless.OSHost(),

		SysctlDropIn: defaultSysctlDropIn,
	}
}

// progress is the stderr Sink for this package's narration: phases through Step,
// leveled status through OK/Warn/Fail/Info. A nil Log discards. It counts into Tally.
func (m *Manager) progress() *output.Sink { return output.NewFunc(m.Log).Counting(m.Tally) }

// report is the stdout Sink for report bodies -- sections, key/value blocks and
// the per-item outcome lines that belong to a report rather than the narration.
func (m *Manager) report() *output.Sink { return output.New(m.out()).Counting(m.Tally) }

// reportedError is an error whose [fail] row, remedy included, is already on the screen, so
// the command's closing summary says it and nothing prints it again.
type reportedError struct{ err error }

func (e reportedError) Error() string { return e.err.Error() }
func (e reportedError) Unwrap() error { return e.err }

// failRow prints the [fail] row of a check that did not pass and returns err. While Check
// runs, the lines of err go on the row as further lines, so the remedy sits with the
// problem, and the returned error is marked reported (keep drops it). Otherwise the row is
// the short text and err carries the remedy, as it did before. A row that already says what
// err says gets no second copy.
func (m *Manager) failRow(r *output.Sink, err error, format string, args ...any) error {
	text := fmt.Sprintf(format, args...)
	if !m.validating || err == nil {
		r.Fail("%s", text)
		return err
	}
	if remedy := strings.TrimSpace(err.Error()); remedy != "" && !strings.Contains(text, remedy) {
		text += "\n" + remedy
	}
	r.Fail("%s", text)
	return reportedError{err}
}

// keep joins the errors of a group of checks. The errors whose [fail] row already carries
// them (failRow) are left out, so a failed check is counted once and its text is printed once.
func (m *Manager) keep(errs ...error) error {
	var left []error
	for _, err := range errs {
		var rep reportedError
		if err != nil && !errors.As(err, &rep) {
			left = append(left, err)
		}
	}
	return errors.Join(left...)
}

// logf announces one phase of work (`    :: ...`) via the injected line sink.
func (m *Manager) logf(format string, args ...any) { m.progress().Step(format, args...) }

// out returns the user-facing sink, defaulting to os.Stdout.
func (m *Manager) out() io.Writer {
	if m.Out != nil {
		return m.Out
	}
	return os.Stdout
}

// isEcho reports whether the runner only echoes (runner.Echo), so file writes
// and DNS/euid probes are previewed rather than performed.
func (m *Manager) isEcho() bool { return engine.IsEcho(m.R) }

func (m *Manager) name() string { return m.Cfg.ContainerBlock(m.P).Name }

// previewed reports whether err is only the preview's: under the Echo runner nothing runs,
// so a read that asks for an answer is runner.ErrUnanswered by construction, and the
// preview carries on as it always has.
func (m *Manager) previewed(err error) bool {
	return m.isEcho() && errors.Is(err, runner.ErrUnanswered)
}

// setup is the runner.Setup every client of this Manager is built from.
func (m *Manager) setup() runner.Setup { return engine.Setup(m.R) }

// engineClient is the docker or podman client of the platform, built from the env file's
// client keys (docker.cli, compose and context, or podman.cli) on every call, so what the
// client checks is what the file says now and an executor handed a Config that never went
// through Load is held to the same rules. For rootless podman it carries the user session's
// variables (ensureUserSession); a session that cannot be repaired carries none, and the
// rows and the systemctl calls that need it say so themselves.
func (m *Manager) engineClient(ctx context.Context) (*containercli.Client, error) {
	_ = m.ensureUserSession(ctx)
	cfg := m.Cfg.ContainerConfig(m.P)
	cfg.Env = m.sessionEnv
	return containercli.New(m.setup(), cfg)
}

// podmanClient is the client of podman's own commands (secrets, version, id maps, unshare).
func (m *Manager) podmanClient(ctx context.Context) (*podman.Client, error) {
	_ = m.ensureUserSession(ctx)
	cfg := m.Cfg.PodmanClientConfig()
	cfg.Env = m.sessionEnv
	return podman.New(m.setup(), cfg)
}

// systemdClient is the systemctl and loginctl client of the manager the unit runs under
// (--user for rootless podman). Every podman systemd path goes through here, not just
// validate and deploy: `broker start`/`stop`/`restart`/`remove`/`status` drive systemctl
// without ever calling PrepHost, and on rootless they need the same user bus.
// ensureUserSession is memoised, so this costs one read per run (rootless.go), and a
// session that cannot be used is the error.
func (m *Manager) systemdClient(ctx context.Context) (*systemd.Client, error) {
	if err := m.ensureUserSession(ctx); err != nil {
		return nil, err
	}
	return systemd.New(m.setup(), systemd.Config{User: m.systemctlUser(), Env: m.sessionEnv})
}

// composeLine is the compose command as a report shows it: docker-compose for the
// standalone binary, otherwise the engine program and `compose`.
func (m *Manager) composeLine() string {
	if m.Cfg.ContainerConfig(m.P).Check() != nil {
		return "(refused)"
	}
	if m.Cfg.Docker.Compose == "standalone" {
		return "docker-compose"
	}
	return m.Cfg.ContainerRuntime(config.Docker) + " compose"
}

// projectDir is the directory compose resolves the file's relative paths against, and
// reads a `.env` from: the directory of the env file this deployment was loaded from.
// A Config built in code has none, and gets the working directory.
func (m *Manager) projectDir() string {
	if d := m.Cfg.BaseDir(); d != "" {
		return d
	}
	return "."
}

// composeSecretEnv is the "VAR=value" list backing the compose file's
// environment-sourced secrets. It is the only place a secret value enters a child
// process, and it never reaches an argv.
//
// preview means "do not read the certificate from disk". It is true under the Echo
// runner, and ALSO true for `down`, which needs each declared secret to be DEFINED
// but never reads it, so a moved certificate must not block a teardown. Only `up`
// consumes the bytes.
func (m *Manager) composeSecretEnv(preview bool) ([]string, error) {
	secrets, err := ResolveSecretValues(m.Cfg, m.P, preview)
	if err != nil {
		return nil, err
	}
	env := make([]string, 0, len(secrets)+1)
	for _, s := range secrets {
		env = append(env, s.EnvVar()+"="+s.Value)
	}
	return env, nil
}

// --- Check ------------------------------------------------------------------

// Check prints the resolved container configuration, probes the runtime, and
// resolves the broker hostname(s). It never mutates host or container state.
func (m *Manager) Check(ctx context.Context) error {
	m.validating = true
	defer func() { m.validating = false }()
	m.CheckEnv()
	// The engine answering is the one hard stop: with no engine every probe after it would
	// fail for that same reason, and three identical failures are less useful than
	// one. Everything after it reports in one pass, because `validate` promises to
	// name every problem it finds rather than stopping at the first.
	//
	// It is the same `<runtime> info` every other command runs first, so validate reports what
	// deploy would refuse on rather than passing and leaving deploy to fail at its own first
	// step. `version` is not asked: it answers from a binary that has not talked to anything,
	// while `info` is what exercises the rootless user session and its subuid mapping
	// (preflight.go).
	if err := m.Preflight(ctx); err != nil {
		return err
	}
	if err := m.checkCompose(ctx); err != nil {
		return err
	}
	// fix=false: `validate` promises a run that disturbs nothing, so the linger row
	// reports rather than enabling (rootless.go).
	return m.keep(m.checkLimits(ctx, false), m.checkDNS(ctx), m.checkPodmanHost(ctx, false),
		m.checkExtraHostsFloor(ctx, true))
}

// checkExtraHostsFloor holds this host's podman to the module's floor for extraHosts
// (podman.Floor, 5.3), the first release whose quadlet takes the AddHost= key a unit writes
// for them. It asks only when the env file states extraHosts on podman: nothing else the unit
// writes needs more than this tool's own 4.7.
//
// Below the floor it is an error when validating, so the file is not passed with a unit that
// may not load, and a warning on a deploy, which goes on: the host's own podman may have the
// key back-ported, and only a start tells. A podman whose version cannot be read, or told, is
// a warning either way: `validate` may be run on a machine that is not the deploy host, and
// a failure here means the answer could not be read, not that the file is wrong. Under the
// Echo runner nothing is probed, as everywhere else.
func (m *Manager) checkExtraHostsFloor(ctx context.Context, validating bool) error {
	if m.P != config.Podman || len(m.Cfg.ExtraHosts) == 0 || m.isEcho() {
		return nil
	}
	unreadable := func(why any) error {
		m.progress().Warn("extraHosts was not checked against this host's podman (the unit's AddHost= needs "+
			"podman %s): %v", podman.Floor, why)
		return nil
	}
	pc, err := m.podmanClient(ctx)
	if err != nil {
		return unreadable(err)
	}
	version, err := pc.Version(ctx)
	if err != nil {
		return unreadable(err)
	}
	err = podman.CheckFloor(version, podman.Floor)
	var below *podman.FloorError
	switch {
	case err == nil:
		return nil
	case !errors.As(err, &below):
		return unreadable(err)
	case validating:
		err = fmt.Errorf("extraHosts: %w; or remove extraHosts", err)
		return m.failRow(m.report(), err, "%v", err)
	}
	m.progress().Warn("extraHosts: %v; or remove extraHosts. The deploy goes on", err)
	return nil
}

// CheckEnv writes the effective container configuration, mirroring k8s.CheckEnv.
func (m *Manager) CheckEnv() {
	r := m.report()
	cfg := m.Cfg
	cb := cfg.ContainerBlock(m.P)
	nw := cfg.NetworkBlock(m.P)

	mode := "standalone (single broker)"
	if cfg.RedundancyEnabled() {
		mode = "HA redundancy group (primary + backup + monitor)"
	}

	// The network word as the artifact states it; empty is the sink's own default (the
	// project's network on docker, private on podman). host and none publish no port.
	network := orValue(nw.Mode, "default")
	if nw.Mode != "host" && nw.Mode != "none" {
		network = fmt.Sprintf("%s ports=%d", network, len(nw.Ports))
	}

	tls := "(not configured)"
	if cfg.TLS.Cert != "" || cfg.TLS.CertKey != "" {
		tls = fmt.Sprintf("cert=%s key=%s cas=%d",
			// Both are host file PATHS, not secret values, so both are shown. CertKey used
			// to be masked as set/MISSING beside its sibling on the same line, which read as
			// though one of the two carried something the other did not.
			orNone(cfg.TLS.Cert), orNone(cfg.TLS.CertKey), len(cfg.TLS.CAs))
	}

	r.Section("Broker deployment (" + string(m.P) + ")")
	rows := []output.KV{
		{Key: "container", Value: fmt.Sprintf("name=%s runtime=%s", cb.Name, cfg.ContainerRuntime(m.P))},
		{Key: "redundancy", Value: mode},
		{Key: "image", Value: orNone(cfg.Image.Ref())},
	}
	if cfg.Image.User != "" || cfg.Image.Pass != "" {
		rows = append(rows, output.KV{Key: "registry login", Value: fmt.Sprintf(
			"user=%s password=%s (prep logs in with `%s login`)",
			orNone(cfg.Image.User), setOrMissing(cfg.Image.Pass), cfg.ContainerProgram(m.P))})
	}
	rows = append(rows,
		output.KV{Key: "data dir", Value: cb.DataDir},
		output.KV{Key: "run user", Value: cb.RunAs},
		output.KV{Key: "network", Value: network},
		output.KV{Key: "admin", Value: fmt.Sprintf("user=%s password=%s", config.AdminUser, setOrMissing(cfg.SEMP.AdminPass))},
		output.KV{Key: "tls", Value: tls},
	)
	if m.P == config.Podman {
		rows = append(rows, output.KV{Key: "podman", Value: fmt.Sprintf("rootful=%t quadletDir=%s",
			cfg.Podman.Rootful, cfg.Podman.QuadletDir)})
	} else {
		// The compose command docker.cli and docker.compose make, like the runtime line
		// above. The module's client checked the keys at load; checkCompose (in Check) is
		// what fails loud if the engine refuses them.
		rows = append(rows, output.KV{Key: "docker", Value: "compose=" + m.composeLine()})
	}
	rows = append(rows, output.KV{Key: "secrets", Value: secretSummary(m.P, render.ContainerSecrets(cfg, m.P))})
	if cfg.RedundancyEnabled() {
		n := cfg.Redundancy
		rows = append(rows,
			output.KV{Key: "primary", Value: fmt.Sprintf("%s (%s)", n.Primary.Name, orNone(n.Primary.Addr))},
			output.KV{Key: "backup", Value: fmt.Sprintf("%s (%s)", n.Backup.Name, orNone(n.Backup.Addr))},
			output.KV{Key: "monitor", Value: fmt.Sprintf("%s (%s)", n.Monitor.Name, orNone(n.Monitor.Addr))},
			output.KV{Key: "psk", Value: setOrMissing(n.PSK)},
		)
	} else {
		rows = append(rows, output.KV{Key: "node", Value: orNone(cfg.Redundancy.Primary.Name)})
	}
	// KVRow at the report's shared width rather than KVBlock, for the same reason
	// k8s.CheckEnv does it: the engine/nofile/dns lines are printed by their own
	// methods after this block and have to land in the same column.
	for _, row := range rows {
		r.KVRowAt(output.LevelInfo, reportKeyWidth, row.Key, row.Value)
	}
}

// checkCompose probes the configured compose command on docker, since every deploy goes
// through it and the plugin is a separate install from the engine. It runs after the engine
// check (Preflight), which has already built and exercised the client. Podman has nothing
// to ask, and under the Echo runner it only echoes.
func (m *Manager) checkCompose(ctx context.Context) error {
	if m.P != config.Docker {
		return nil
	}
	cl, err := m.engineClient(ctx)
	if err != nil {
		return err
	}
	if _, err := cl.ComposeVersion(ctx); err != nil {
		return fmt.Errorf("cannot run the compose command %q (install the docker compose plugin, "+
			"or set docker.compose to standalone for this host's 'docker-compose' binary): %w", m.composeLine(), err)
	}
	return nil
}

// checkNoFile has moved to limits.go, and it is no longer rootless-only: the ask
// is a constant both artifacts carry (config.ContainerNoFile), so what has to be
// checked is what the HOST will allow -- fs.nr_open on every platform, plus
// user@<uid>.service's hard limits when rootless. /etc/security/limits.d is not
// involved in either: it is read by pam_limits, for login sessions.
//
// splitLimit went with it. It parsed the old ulimits.nofile key's "soft:hard";
// the pair is two int constants now, so there is nothing left to split.

// checkDNS resolves the broker hostname(s): in HA every node name must resolve
// (fail loud on any miss, matching 002-host-prep.sh); standalone warns only on
// the single name (it is used just as the routername). Skipped under the Echo runner,
// where no real lookups make sense.
func (m *Manager) checkDNS(ctx context.Context) error {
	_ = ctx
	if m.isEcho() {
		m.report().KVRowAt(output.LevelSkip, reportKeyWidth, "dns", "skipped (preview)")
		return nil
	}
	r := m.report()
	if !m.Cfg.RedundancyEnabled() {
		name := m.Cfg.Redundancy.Primary.Name
		if name == "" || m.Resolve(name) {
			r.OK("broker hostname resolves: %s", orNone(name))
		} else {
			m.progress().Info("broker hostname does not resolve: %s (standalone -- used only as the routername, usually fine)", name)
		}
		return nil
	}
	failed := 0
	for _, n := range []struct{ role, name string }{
		{"primary", m.Cfg.Redundancy.Primary.Name},
		{"backup", m.Cfg.Redundancy.Backup.Name},
		{"monitor", m.Cfg.Redundancy.Monitor.Name},
	} {
		if m.Resolve(n.name) {
			r.OK("%s hostname resolves: %s", n.role, n.name)
			continue
		}
		_ = m.failRow(r, errors.New("add it to DNS or /etc/hosts on this host"),
			"%s hostname does NOT resolve: %s", n.role, n.name)
		failed++
	}
	if failed > 0 {
		err := fmt.Errorf("%d redundancy-group hostname(s) do not resolve; add them to DNS or /etc/hosts on this host", failed)
		if m.validating {
			return reportedError{err}
		}
		return err
	}
	return nil
}

// --- PrepHost ---------------------------------------------------------------

// PrepHost prepares this host for the broker container: the host ceilings and the podman
// readiness block (which may repair linger and fs.nr_open), the data directory's creation
// and ownership, the broker hostname check and the registry login. It ports
// bash/docker-podman/002-host-prep.sh.
//
// Deploy runs it, and only after the redeploy question has been answered: a "no", or a
// question that could not be asked, leaves the host exactly as it was. It is the first
// thing that changes the host, so it takes the same engine check as everything else (a
// no-op once Deploy has made it).
func (m *Manager) PrepHost(ctx context.Context) error {
	if err := m.Preflight(ctx); err != nil {
		return err
	}
	// The host ceilings and the podman host-readiness block, in one pass, BEFORE the
	// first mkdir: a rootful mkdir/chown here would leave a data directory the later
	// rootless deploy cannot use, a host missing linger or a user bus would get a
	// quadlet unit nothing can load, and a host below the nofile ceiling would get a
	// container the kernel refuses. Joined so an operator short on two things learns
	// both now.
	// fix=true: prep may repair what it finds -- the linger row, and fs.nr_open when
	// it is running as root. Both need no privilege it does not already hold.
	if err := errors.Join(m.checkLimits(ctx, true), m.checkPodmanHost(ctx, true)); err != nil {
		return err
	}

	cb := m.Cfg.ContainerBlock(m.P)
	m.logf("preparing data directory %s", cb.DataDir)
	if err := engine.Run(ctx, m.R, runner.Cmd{Argv: []string{"mkdir", "-p", cb.DataDir}}); err != nil {
		return fmt.Errorf("create data dir %q: %w%s", cb.DataDir, err, m.dataDirHint(cb.DataDir))
	}
	if m.rootlessPodman() {
		// 775 so the directory stays writable from outside the container once the
		// chown below moves it to a subuid nobody can become: container gid 0 maps
		// to this user's own group, so the group bit is what prep and the data-dir
		// row rely on afterwards (checkDataDir, rootless.go).
		//
		// IN THE NAMESPACE, like the chown. On a re-deploy the directory is already
		// owned by that subuid, so a host-side chmod is refused outright -- and
		// inside the namespace this user is root either way, which covers the fresh
		// directory and the already-prepared one with one call.
		pc, err := m.podmanClient(ctx)
		if err != nil {
			return err
		}
		if _, err := pc.Unshare(ctx, "chmod", "775", cb.DataDir); err != nil {
			return fmt.Errorf("make data dir %q group-writable (rootless): %w%s",
				cb.DataDir, err, m.dataDirHint(cb.DataDir))
		}
		// Rootless podman: the container's uid:gid maps through subuid/subgid, so
		// enter the user namespace to apply the ownership the container will see.
		if _, err := pc.Unshare(ctx, "chown", cb.RunAs, cb.DataDir); err != nil {
			return fmt.Errorf("chown data dir %q (rootless): %w%s", cb.DataDir, err, m.dataDirHint(cb.DataDir))
		}
	} else if m.P != config.Docker {
		if err := engine.Run(ctx, m.R, runner.Cmd{Argv: []string{"chown", cb.RunAs, cb.DataDir}}); err != nil {
			return fmt.Errorf("chown data dir %q to %q: %w", cb.DataDir, cb.RunAs, err)
		}
	}

	if err := m.checkDNS(ctx); err != nil {
		return err
	}
	if err := m.registryLogin(ctx); err != nil {
		return err
	}
	if m.P == config.Docker {
		// After the login: the container that does it may be the first pull of the image.
		return m.ownDockerDataDir(ctx)
	}
	return nil
}

// registryLogin authenticates this host to the image registry when credentials are
// configured. Containers have no analog of the k8s image-pull Secret, so without
// this the credentials in the env file did nothing here and a private-registry pull
// simply failed unauthenticated. The password is fed on stdin, so it never reaches
// an argv or an echoed command.
func (m *Manager) registryLogin(ctx context.Context) error {
	user, pass := m.Cfg.Image.User, m.Cfg.Image.Pass
	if user == "" && pass == "" {
		return nil
	}
	if user == "" || pass == "" {
		return fmt.Errorf("image.user and image.pass must both be set to log in to the registry (one of them is empty)")
	}
	registry := m.Cfg.Image.Registry
	args := []string{"login", "--username", user, "--password-stdin"}
	if registry != "" {
		args = append(args, registry)
	}
	m.logf("logging in to registry %s as %s", orNone(registry), user)
	cl, err := m.engineClient(ctx)
	if err != nil {
		return err
	}
	if _, err := cl.Run(ctx, args, containercli.RunOptions{Stdin: []byte(pass)}); err != nil {
		return fmt.Errorf("%s login to registry %s failed: %w", platformTitle(m.P), orNone(registry), err)
	}
	return nil
}

// --- Deploy -----------------------------------------------------------------

// Deploy renders and starts the broker container for role's identity. Podman
// uses a systemd quadlet unit; docker uses a compose file, fed to compose on stdin.
// The broker's secret settings are externalized first, since the rendered artifact
// only references them by name.
//
// The order is the engine check, what only reads (the euid, the extraHosts floor, the
// secrets), the compare, the question, and only then the host preparation (PrepHost) and the
// writes. Nothing is changed on the host -- not a directory made, not a limit raised, not a
// login made -- and nothing is restarted, until the operator has answered for a running
// service whose artifact or secrets changed; a "no" leaves the host exactly as it was.
func (m *Manager) Deploy(ctx context.Context, role config.Role) error {
	// Ahead of every write and every mutating call: deployPodman loads values into
	// podman's store and drops a unit on disk, so an engine that cannot be reached
	// must stop the deploy before either.
	if err := m.Preflight(ctx); err != nil {
		return err
	}
	id := m.Cfg.ResolveNode(role)
	if m.P == config.Podman {
		if err := m.checkPodmanEUID(); err != nil {
			return err
		}
		// A warning only: the deploy goes on (checkExtraHostsFloor).
		_ = m.checkExtraHostsFloor(ctx, false)
	}
	secrets, err := m.prepareSecrets()
	if err != nil {
		return err
	}
	if m.P == config.Podman {
		return m.deployPodman(ctx, id, secrets)
	}
	return m.deployDocker(ctx, id)
}

// prepareSecrets resolves the broker's secret settings so the deploy artifact can
// reference them instead of carrying them: podman loads each into its own secret
// store, while docker needs nothing prepared -- its compose secrets read this
// deployment's values from the environment `compose` is given (see deployDocker), so no
// secret is written beside anything. That is not the same as never reaching this
// host's disk: compose tars an environment-sourced secret into the container's own
// filesystem (CopyToContainer, mode 0444), where it rests in the writable layer for the
// container's lifetime -- docs/operations.md says so under Re-deploying. An empty value
// fails loud here rather than deploying a broker with no password -- except under the
// Echo runner, which must stay previewable before `broker deploy` has generated the HA
// pre-shared key.
//
// It only reads: the podman store is written later, after the operator has answered.
func (m *Manager) prepareSecrets() ([]render.ContainerSecret, error) {
	// Skipped under the Echo runner: a preview must not need secret values on disk, and
	// `broker generate` renders name-level references only, so there is nothing to check.
	if !m.isEcho() {
		// Preflight FIRST, then resolve. The order matters for the message: an env
		// file that is both pre-`broker deploy` (empty PSK) and missing its cert files
		// should report the PSK and its `broker deploy` hint, not the certificate.
		if err := render.SecretPreflight(m.Cfg, m.P); err != nil {
			return nil, err
		}
	}
	// Resolve on BOTH platforms. Docker re-reads the values for its child environment,
	// but reading the certificate HERE is what makes an unreadable one fail before
	// anything is asked or written, so "nothing happened" stays true.
	return ResolveSecretValues(m.Cfg, m.P, m.isEcho())
}

// changedSecrets is the secrets whose stored value differs from the one configured
// now, found by reading each back (podman.Client.SecretMatches, which needs podman 4.7).
// A secret that matches is reported as left in place. A first deploy, a secret an
// earlier build stored, an unreadable one, a podman below 4.7 and the Echo runner (which
// probes nothing) all count as changed, which costs at most a consent-gated restart. The
// value arrives on stdout alone and is never printed, logged or put in an error.
// Nothing is written here.
func (m *Manager) changedSecrets(ctx context.Context, pc *podman.Client, secrets []render.ContainerSecret) []render.ContainerSecret {
	var changed []render.ContainerSecret
	for _, s := range secrets {
		if !m.isEcho() {
			if same, _, err := pc.SecretMatches(ctx, s.Name, []byte(s.Value)); err == nil && same {
				m.progress().Info("podman secret %s already holds this value, left in place.", s.Name)
				continue
			}
		}
		changed = append(changed, s)
	}
	return changed
}

// writePodmanSecrets loads each given secret into podman's secret store, feeding the
// value on stdin so it never reaches an argv or the echoed command. The client writes the
// five ownership labels beside it (render.Owner), which carry no secret. `create
// --replace` on podman 4.7 and later, remove-then-create below it (the client asks the
// host's version once); a failed remove stops before the create, so a secret is never
// created beside one that could not be removed.
func (m *Manager) writePodmanSecrets(ctx context.Context, pc *podman.Client, secrets []render.ContainerSecret) error {
	for _, s := range secrets {
		if _, err := pc.CreateSecret(ctx, s.Name, []byte(s.Value), render.Owner(m.name(), "")); err != nil {
			return fmt.Errorf("create podman secret %q from %s: %w", s.Name, s.ConfigKey, err)
		}
	}
	return nil
}

// podmanOutOfDate reports whether the running container is out of date against the unit
// about to be deployed, and why, by the module's rule (podman.Changed): the digest label the
// container carries against the new unit's digest, and each secret the container recorded
// against the store's ID now, for the secrets this env file derives. A container that is
// not there, cannot be inspected, or a store that cannot be read counts as changed, as does
// the Echo runner (nothing is probed), so the preview shows the work a real run would do.
func (m *Manager) podmanOutOfDate(ctx context.Context, pc *podman.Client, digest string, secrets []render.ContainerSecret) (bool, string) {
	if m.isEcho() {
		return true, "preview"
	}
	cl, err := m.engineClient(ctx)
	if err != nil {
		return true, "the engine client was refused"
	}
	cs, _, err := cl.Inspect(ctx, m.name())
	if err != nil || len(cs) == 0 {
		return true, "container not found"
	}
	running := podman.RunningUnit{Labels: cs[0].Labels, SecretIDs: map[string]string{}}
	for _, ref := range cs[0].SecretRefs {
		running.SecretIDs[ref.Name] = ref.ID
	}
	names := make([]string, 0, len(secrets))
	for _, s := range secrets {
		names = append(names, s.Name)
	}
	store, _, err := pc.SecretIDs(ctx, names...)
	if err != nil {
		store = nil
	}
	return podman.Changed(running, render.DeployDigestLabel, digest, store)
}

// UpdateServerCertSecret is the persistence half of `broker configure server-certs` on
// a container host; the CLI load that follows it is what the running broker serves. It
// never restarts anything.
//
// Podman: the store secret is overwritten under the deploy rule -- a stored value
// that matches leaves it, a different or unreadable one replaces it -- so the next start of the
// unit mounts the new certificate. Docker keeps no secret object: the container holds
// the certificate it was created with, so there is nothing to update, and the next
// `broker deploy` offers to recreate it because the deploy digest no longer matches. With
// no certificate configured it does nothing, and the CLI load reports why.
func (m *Manager) UpdateServerCertSecret(ctx context.Context) error {
	if m.Cfg.TLS.Cert == "" || m.Cfg.TLS.CertKey == "" {
		return nil
	}
	if m.P != config.Podman {
		m.progress().Info("docker keeps no secret store: container %s keeps the certificate it was created with "+
			"until `broker deploy` recreates it, which that deploy offers once the certificate differs.", m.name())
		return nil
	}
	if err := m.Preflight(ctx); err != nil {
		return err
	}
	secrets, err := ResolveSecretValues(m.Cfg, m.P, m.isEcho())
	if err != nil {
		return err
	}
	var cert []render.ContainerSecret
	for _, s := range secrets {
		if len(s.SourceFiles) > 0 {
			cert = append(cert, s)
		}
	}
	pc, err := m.podmanClient(ctx)
	if err != nil {
		return err
	}
	// The unit mounts this secret at its next start, so the store it lands in must be the one
	// the podman systemd runs reads (checkUnitProgram).
	if err := m.checkUnitProgram(ctx, "no secret was written"); err != nil {
		return err
	}
	return m.writePodmanSecrets(ctx, pc, m.changedSecrets(ctx, pc, cert))
}

// unitChanged reports whether the quadlet unit at path is missing or differs from body,
// without writing anything: the deploy compares first so it can ask before it writes.
// Under the Echo runner nothing is read and the unit counts as changed, so the preview
// shows the work a real run would do.
func (m *Manager) unitChanged(path string, body []byte) bool {
	if m.isEcho() {
		return true
	}
	existing, err := os.ReadFile(path)
	return err != nil || !bytes.Equal(existing, body)
}

// previousUnit returns the quadlet unit at path as the last deploy left it, read before the
// new one replaces it; nil when it is absent or unreadable, and under the Echo runner, which
// reads nothing from disk (so a preview never names a stale secret).
func (m *Manager) previousUnit(path string) []byte {
	if m.isEcho() {
		return nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return b
}

// removeStaleSecrets removes every secret the previous unit mounts that the new one does
// not (podman.Client.RemoveStaleSecrets), after the new secrets are written and before the
// start or restart: podman keeps a secret removed under a running container in that
// container, so the order never takes one from a container still using it. A first deploy
// (no previous unit) and an unchanged set run nothing. The names removed are reported.
func (m *Manager) removeStaleSecrets(ctx context.Context, pc *podman.Client, previous, next []byte) error {
	names, _, err := pc.RemoveStaleSecrets(ctx, previous, next)
	if err != nil {
		return fmt.Errorf("remove stale podman secrets %v the previous quadlet unit mounted: %w "+
			"(the unit and the new secrets are written; nothing was started or restarted -- "+
			"re-run `broker deploy`)", names, err)
	}
	if len(names) > 0 {
		m.progress().Info("removed stale podman secrets the previous unit mounted: %s", strings.Join(names, ", "))
	}
	return nil
}

// writeArtifact writes a rendered artifact (the quadlet unit, the sysctl drop-in),
// reporting whether it differs from what was already on disk. An unchanged artifact is
// not rewritten. Under the Echo runner nothing is written and the artifact counts as
// changed, so the preview shows the work a real run would do. deployPodman has already
// compared the unit (unitChanged) so that it can ask before this writes it.
//
// The write is atomicfile.Install: the mode is 0600 whatever the umask is, set before the
// first byte exists; missing directories are created 0755; the file is written beside the
// target and renamed over it, so a failure leaves the previous file whole and a symbolic
// link at the target is refused. An old file of another mode keeps it only while its text
// is unchanged: a changed text is a new file.
func (m *Manager) writeArtifact(path string, body []byte, what string) (bool, error) {
	if m.isEcho() {
		m.progress().Info("would write %s %s (skipped in preview).", what, path)
		return true, nil
	}
	if existing, err := os.ReadFile(path); err == nil && bytes.Equal(existing, body) {
		m.progress().Info("%s %s is already up to date.", what, path)
		return false, nil
	}
	if err := atomicfile.Install(path, body, 0o600); err != nil {
		return false, fmt.Errorf("write %s %q: %w", what, path, err)
	}
	m.progress().OK("wrote %s %s", what, path)
	return true, nil
}

// approve decides whether a running broker may be restarted or recreated to pick up a
// change. --restart pre-approves it; otherwise the Confirm seam asks, and an error from
// it (no terminal and no --no-prompt) is the deploy's. A nil seam declines, so a Manager
// built without the CLI never bounces a running broker. Deliberately a decision of its
// own: bouncing a live broker is not something --restart's absence leaves to chance, and
// --no-prompt is what answers it for a script.
func (m *Manager) approve(question string) (bool, error) {
	if m.RestartApproved {
		return true, nil
	}
	if m.Confirm == nil {
		return false, nil
	}
	return m.Confirm(question)
}

// cancelled is the answer of a deploy whose redeploy question was declined: the declined
// error, which the command prints as "cancelled; nothing was changed" and exits 0 on.
func (m *Manager) cancelled() error { return engine.ErrDeclined }

// deployPodman compares, asks, then writes: the running container against the unit rendered
// now (podman.Changed: its digest label and the IDs of the secrets it holds), the unit
// against the file on disk, and each secret's value against the one read back from the
// store (podman 4.7+; older counts as changed). Only a change
// restarts the service, and only after the operator has agreed to restart a running one;
// an unchanged deploy writes nothing and restarts nothing. secrets are the values
// prepareSecrets resolved, so a certificate that could not be read has already aborted
// the deploy before anything was touched. The host preparation (PrepHost) runs after the
// answer and before the first write; none of the compare reads what it makes.
//
// `daemon-reload` runs only when something was written. `systemctl start` on an active
// unit is a no-op and a reload never restarts, so a running service picks a change up only
// through the restart below.
//
// ASSUMED, NOT VERIFIED: quadlet replaces the container on each service start, so
// starting a stopped unit re-reads the store and picks up a rotated secret. Docker's
// equivalent branch does NOT behave that way -- compose keeps a stopped container and
// starts it with the credentials it was created with, which is what the deploy digest
// label is for. To check on podman: stop the unit, rotate a value, `systemctl start`,
// then read /mnt/secrets/username_admin_password inside the container.
//
// serviceActive is read in its LOSSY form on purpose, unlike deployDocker, which aborts
// when its probe cannot answer (containerRunningKnown). An unanswered probe here reads as
// "not active" and takes the plain start path, which systemd makes a no-op on a running
// unit; the only cost is that the change is written but the running service keeps its old
// unit until it is restarted (`broker restart`).
func (m *Manager) deployPodman(ctx context.Context, id config.NodeIdentity, secrets []render.ContainerSecret) error {
	unit := filepath.ToSlash(filepath.Join(m.Cfg.Podman.QuadletDir, m.name()+".container"))
	svc := m.name() + ".service"
	qf, err := render.QuadletFile(m.Cfg, id)
	if err != nil {
		return err
	}
	body := qf.Content

	pc, err := m.podmanClient(ctx)
	if err != nil {
		return err
	}
	outOfDate, _ := m.podmanOutOfDate(ctx, pc, qf.Digest, secrets)
	previousUnit := m.previousUnit(unit)
	unitChanged := outOfDate || m.unitChanged(unit, body)
	changedSecrets := m.changedSecrets(ctx, pc, secrets)
	changed := unitChanged || len(changedSecrets) > 0
	active := m.serviceActive(ctx)

	if changed && active {
		what := "its quadlet unit changed"
		switch {
		case unitChanged && len(changedSecrets) > 0:
			what = "its quadlet unit and secrets changed"
		case !unitChanged:
			what = "its secrets changed"
		}
		ok, err := m.approve(fmt.Sprintf("Service %s is running and %s. Restart it now to apply the change?", svc, what))
		if err != nil {
			return err
		}
		if !ok {
			return m.cancelled()
		}
	}

	// The question is answered (or there was none to ask): the host may now be changed.
	if err := m.PrepHost(ctx); err != nil {
		return err
	}

	// The unit first, then systemd's own reading of it: a secret created with a podman other
	// than the one systemd runs for the unit would sit in a store the unit never reads, so
	// podman.cli is held to that program before any secret is created or anything started.
	if unitChanged {
		if _, err := m.writeArtifact(unit, body, "quadlet unit"); err != nil {
			return err
		}
	}
	if changed {
		if err := m.daemonReload(ctx); err != nil {
			return err
		}
	}
	outcome := "the quadlet unit on this host is unchanged, but no secret was created and nothing was started"
	if unitChanged {
		outcome = "the quadlet unit was written and systemd reloaded, but no secret was created and nothing was started"
	}
	if err := m.checkUnitProgram(ctx, outcome); err != nil {
		return err
	}
	if err := m.writePodmanSecrets(ctx, pc, changedSecrets); err != nil {
		return err
	}
	if err := m.removeStaleSecrets(ctx, pc, previousUnit, body); err != nil {
		return err
	}
	if !active {
		return m.unitStart(ctx)
	}
	if changed {
		return m.unitRestart(ctx)
	}
	if m.RestartApproved {
		m.progress().Info("unit and secrets unchanged; restarting %s because --restart was given.", svc)
		return m.unitRestart(ctx)
	}
	m.progress().Info("%s is already active on this unit and these secrets -- unchanged, left running.", svc)
	m.progress().Info("`broker restart` (or deploy with --restart) restarts it anyway.")
	return nil
}

// checkUnitProgram holds podman.cli to the program systemd runs for this deployment's unit
// (podman.CheckSameProgram over systemd.Client.UnitProgram), so a secret this tool creates
// lands in the store the unit reads. Either failure -- systemd's answer unread, or two
// different files -- refuses the deploy: the error says what was already written and that no
// secret was created and nothing was started (outcome says what the caller already did and
// did not do, and leads the error). Under the Echo runner nothing runs, so there
// is nothing to check.
func (m *Manager) checkUnitProgram(ctx context.Context, outcome string) error {
	if m.isEcho() {
		return nil
	}
	refuse := func(err error) error { return fmt.Errorf("%s: %w", outcome, err) }
	c, err := m.systemdClient(ctx)
	if err != nil {
		return refuse(err)
	}
	prog, _, err := c.UnitProgram(ctx, m.name()+".service", systemd.ShowOptions{System: !m.systemctlUser()})
	if err != nil {
		return refuse(fmt.Errorf("reading the program systemd runs for %s.service: %w", m.name(), err))
	}
	resolve := m.ProgramResolver
	if resolve == nil {
		resolve = podman.OSResolver()
	}
	if err := podman.CheckSameProgram(m.Cfg.Podman.CLI, prog, resolve); err != nil {
		return refuse(err)
	}
	return nil
}

// deployDocker feeds the compose file to compose on stdin (nothing is written to disk)
// with the secret values in the child's environment, and lets compose decide what to
// recreate. Compose compares a service's configuration, but a secret's CONTENT is not
// part of it, so the file carries one label (render.DeployDigestLabel) whose value is
// interpolated from render.DeployDigestEnvVar, set here to the digest of the file and of
// every value the child receives (containercli.ComposeDigestEntry, taken before the variable
// is added). A changed file, a rotated password or a renewed certificate therefore all
// change the configuration, and compose recreates the container; an unchanged deploy
// changes nothing, whether the container is running (left alone) or stopped (started).
//
// The digest is also what predicts the recreate, so the operator is asked first: a
// running container whose label differs from the digest -- or has none, or cannot be
// inspected -- is about to be recreated by `up -d`. --restart pre-approves it, and also
// forces the recreate of an unchanged running container. A "no" runs nothing.
//
// "Running" has to be ANSWERED, not assumed (M4): a `ps` that cannot run says nothing
// about whether the container exists, and reading that silence as "not running" would let
// a transient engine failure skip the question for a LIVE broker. containerRunningKnown is
// read directly so an unanswered probe stops here instead of guessing either way.
//
// The host preparation (PrepHost) runs after the answer and before `up`; none of the compare
// reads what it makes.
func (m *Manager) deployDocker(ctx context.Context, id config.NodeIdentity) error {
	cl, err := m.engineClient(ctx)
	if err != nil {
		return err
	}
	file, err := render.Compose(m.Cfg, id)
	if err != nil {
		return err
	}
	env, err := m.composeSecretEnv(m.isEcho())
	if err != nil {
		return err
	}
	digest, entry := containercli.ComposeDigestEntry(file, env, render.DeployDigestEnvVar)
	env = append(env, entry)

	running, answered, probeErr := m.containerRunningKnown(ctx, cl)
	if !answered {
		return fmt.Errorf("cannot tell whether container %s is running -- the `ps` probe itself "+
			"failed, so it is unsafe to guess whether the deploy would recreate it; check `%s ps` by "+
			"hand and re-run: %w", m.name(), m.Cfg.ContainerProgram(m.P), probeErr)
	}
	changed := running && m.deployedDigest(ctx, cl) != digest
	if changed {
		m.progress().Info("container %s was created from a different compose file or different secrets.", m.name())
		ok, err := m.approve(fmt.Sprintf("Container %s is running and its compose file or a secret changed. "+
			"Recreate it now to apply the change?", m.name()))
		if err != nil {
			return err
		}
		if !ok {
			return m.cancelled()
		}
	}
	// The question is answered (or there was none to ask): the host may now be changed.
	if err := m.PrepHost(ctx); err != nil {
		return err
	}
	recreate := running && !changed && m.RestartApproved
	if recreate {
		m.progress().Info("deploy unchanged; recreating container %s because --restart was given.", m.name())
	}
	if _, err := cl.ComposeUp(ctx, containercli.ComposeOptions{File: file, Project: m.Cfg.Docker.ProjectName,
		Dir: m.projectDir(), Env: env, Recreate: recreate}); err != nil {
		return err
	}
	if running && !changed && !recreate {
		m.progress().Info("container %s is already running this deploy -- unchanged, left running.", m.name())
		m.progress().Info("`broker restart` (or deploy with --restart) restarts it anyway.")
	}
	return nil
}

// deployedDigest is the render.DeployDigestLabel value of the running container, or
// empty when it carries none, cannot be inspected or the answer cannot be read -- all of
// which the caller reads as "changed", which costs at most a consent-gated recreate.
func (m *Manager) deployedDigest(ctx context.Context, cl *containercli.Client) string {
	cs, _, err := cl.Inspect(ctx, m.name())
	if err != nil || len(cs) == 0 {
		return ""
	}
	return cs[0].Labels[render.DeployDigestLabel]
}

// serviceActive reports whether this host's broker unit is already active, so
// Deploy can restart it instead of issuing a no-op start. "reloading" counts
// (systemd.UnitState.Active): the unit is running, so a changed one needs the restart. Under the
// Echo runner no host state is probed (matching checkPodmanEUID/checkDNS) and the
// answer is "not active", so the preview shows the plain start path.
func (m *Manager) serviceActive(ctx context.Context) bool {
	if m.isEcho() {
		return false
	}
	state, _ := m.serviceState(ctx)
	return state.Active()
}

// serviceState returns systemd's own word for this unit ("active", "inactive",
// "failed", "unknown", ...) and whether the probe answered at all.
//
// The exit code cannot answer either question: `systemctl is-active` exits
// non-zero for every state but "active", so a failed command is the NORMAL reply
// for a stopped unit and is indistinguishable -- by exit code alone -- from a
// systemd that could not be reached. Under rootless podman those are genuinely
// different situations: the user session is a separate IPC path from the engine
// socket, so `podman info` can succeed while `systemctl --user` cannot be
// reached at all. The state TEXT is what separates them; an empty reply is what
// says the probe itself failed.
func (m *Manager) serviceState(ctx context.Context) (state systemd.UnitState, answered bool) {
	c, err := m.systemdClient(ctx)
	if err != nil {
		return "", false
	}
	st, _, err := c.State(ctx, m.name()+".service")
	if err != nil {
		return "", false
	}
	return st, true
}

// containerRunningKnown reports whether this host's broker container is up, plus the
// two things a bare bool cannot express: whether the probe answered at all, and its own
// error when it didn't. cl is the platform's container client.
//
// The name is matched in Go (containercli.HasName) rather than by `--filter name=`,
// which both engines treat as an unanchored REGEX: a bare name is a substring match, so
// a `solace` deployment would see a running `solace-edge` as its own, and a name
// carrying '.' (which the schema allows) would match any character there. Comparing the
// listed names exactly depends on nothing.
// A `ps` that could not run says nothing about the container, and a caller that reads
// that silence as "not running" would act on a guess -- deployDocker refuses to guess
// whether to ask before recreating a live broker.
func (m *Manager) containerRunningKnown(ctx context.Context, cl *containercli.Client) (running, answered bool, err error) {
	if m.isEcho() {
		return false, true, nil
	}
	rows, _, err := cl.List(ctx, containercli.ListOptions{RunningOnly: true})
	if err != nil {
		return false, false, err
	}
	return containercli.HasName(rows, m.name()), true, nil
}

// --- Delete -----------------------------------------------------------------

// Delete stops and removes the broker container (and its unit/compose artifact),
// then optionally removes the data directory when purge is set.
func (m *Manager) Delete(ctx context.Context, purge bool) error {
	if err := m.Preflight(ctx); err != nil {
		return err
	}
	if purge && m.P == config.Docker {
		if err := m.checkDockerPurge(); err != nil {
			return err
		}
	}
	var err error
	if m.P == config.Podman {
		err = m.deletePodman(ctx)
	} else {
		err = m.deleteDocker(ctx)
	}
	if err != nil {
		return err
	}
	if purge {
		if err := m.purgeData(ctx); err != nil {
			return err
		}
		m.progress().OK("data directory %s emptied; the directory itself is kept.",
			m.Cfg.ContainerBlock(m.P).DataDir)
		return nil
	}
	m.progress().Info("data directory %s and its contents kept (pass --delete-data to empty it).",
		m.Cfg.ContainerBlock(m.P).DataDir)
	return nil
}

// deletePodman is a remove that can be repeated. The unit's load state is read first: a unit
// systemd does not know (LoadState not-found) is never stopped: with no unit file on disk it is
// not installed, with one it is not loaded, and the remove goes on to what is left (the file
// is removed and systemd reloaded). Any other unit is stopped,
// and a stop that fails fails the remove: "podman info" (Preflight) proves the engine is
// reachable, not that this unit stopped, and the data directory must not be emptied under a
// broker that may still be serving. A load state that cannot be read fails it the same way.
//
// Once the unit is gone the engine is asked whether the container is, and the remove fails
// if it is not. The secrets go only after that, so a unit that still runs never has its
// credentials removed under it.
func (m *Manager) deletePodman(ctx context.Context) error {
	svc := m.name() + ".service"
	unit := filepath.ToSlash(filepath.Join(m.Cfg.Podman.QuadletDir, m.name()+".container"))
	// The deployed unit names the secrets the container mounted, so it is read before it is
	// removed. With no unit to read, the names are the ones the env file derives.
	deployed, readErr := os.ReadFile(unit)
	onDisk := readErr == nil || !os.IsNotExist(readErr)
	absent := false
	if !m.isEcho() {
		c, err := m.systemdClient(ctx)
		if err != nil {
			return fmt.Errorf("read the load state of %s: %w", svc, err)
		}
		state, _, err := c.LoadState(ctx, svc)
		if err != nil {
			return fmt.Errorf("read the load state of %s: %w; nothing was removed. "+
				"Check it by hand (`%s`) and run remove again", svc, err, m.statusCommand(svc))
		}
		absent = state == "not-found"
	}
	switch {
	case absent && onDisk:
		m.progress().Info("%s is not loaded; nothing to stop", svc)
	case absent:
		m.progress().Info("%s is not installed; nothing to stop", svc)
	default:
		if err := m.unitStop(ctx); err != nil {
			return fmt.Errorf("stop %s failed; the quadlet unit and the data directory are left in place. "+
				"Stop it by hand (`%s`) and run remove again: %w", svc, m.statusCommand(svc), err)
		}
	}
	if m.isEcho() {
		m.progress().Info("would remove quadlet unit %s (skipped in preview).", unit)
	} else if err := os.Remove(unit); err == nil {
		m.progress().OK("removed quadlet unit %s", unit)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("remove quadlet unit %q: %w", unit, err)
	}
	if !absent || onDisk {
		if err := m.daemonReload(ctx); err != nil {
			return err
		}
	}
	if err := m.containerGone(ctx); err != nil {
		return err
	}
	if !onDisk {
		m.progress().Info("no unit file; removing the secrets the env file names")
	}
	// With the other things the container consumed, now that the unit is gone.
	return m.removePodmanSecrets(ctx, deployed)
}

// containerGone asks the engine whether this host's container is gone, stopped ones
// included, and fails when it is not or when the engine cannot say. The name is matched in
// Go (containercli.FindRow), never by the engines' unanchored name filter. A preview runs
// nothing and so asks nothing.
func (m *Manager) containerGone(ctx context.Context) error {
	if m.isEcho() {
		return nil
	}
	cl, err := m.engineClient(ctx)
	if err != nil {
		return err
	}
	rows, _, err := cl.List(ctx, containercli.ListOptions{})
	if err != nil {
		return fmt.Errorf("could not confirm that container %s is gone: %w", m.name(), err)
	}
	if _, found := containercli.FindRow(rows, m.name()); found {
		return fmt.Errorf("container %s is still on this host after the remove; stop and remove it by "+
			"hand (`%s rm -f %s`) and run remove again", m.name(), m.Cfg.ContainerProgram(m.P), m.name())
	}
	return nil
}

// removePodmanSecrets removes the secrets this deployment loaded into podman's secret store.
// The names are the ones the deployed unit mounts (quadlet.SecretNames of deployed, read
// before the unit was removed), kept only when they start with this deployment's own prefix,
// so a secret the env file no longer derives -- a certificate dropped since the deploy -- is
// still removed and one of another deployment never is. With no unit to read (nil), they are
// the ones render.ContainerSecrets derives from the env file now, the list createPodmanSecrets
// creates from. It runs only after the container/unit is gone (deletePodman's last step): a
// leftover credential must not fail a teardown that otherwise succeeded, so its rm failure is
// a warning, not an error, and every secret is still attempted. Every removal is by name and
// --ignore, so a secret already gone is a success.
//
// The server certificate is the exception: it holds the broker's PRIVATE KEY, so
// failing to remove it fails the teardown -- after every other secret has been
// attempted -- rather than leaving the key in the store behind a warning.
func (m *Manager) removePodmanSecrets(ctx context.Context, deployed []byte) error {
	secrets := render.ContainerSecrets(m.Cfg, m.P)
	if len(deployed) > 0 {
		derived := map[string]render.ContainerSecret{}
		for _, s := range secrets {
			derived[s.Name] = s
		}
		secrets = nil
		for _, n := range quadlet.SecretNames(deployed) {
			if !strings.HasPrefix(n, m.name()+"-") {
				continue
			}
			s, ok := derived[n]
			if !ok {
				s = render.ContainerSecret{Name: n}
				if strings.HasSuffix(n, "-tls-servercertificate") {
					s.SourceFiles = []string{"deployed unit"}
				}
			}
			secrets = append(secrets, s)
		}
	}
	if len(secrets) == 0 {
		return nil
	}
	pc, err := m.podmanClient(ctx)
	if err != nil {
		return err
	}
	var keyErr error
	for _, s := range secrets {
		if m.isEcho() {
			m.progress().Info("would remove podman secret %s (skipped in preview).", s.Name)
			continue
		}
		// RemoveSecrets is --ignore, so a secret already gone is a success and what is
		// left really is a failure worth naming. One secret per call, so one failure is
		// attributable to its name.
		if _, err := pc.RemoveSecrets(ctx, s.Name); err != nil {
			if len(s.SourceFiles) > 0 {
				keyErr = fmt.Errorf("remove podman secret %q: it holds the broker's PRIVATE KEY and must not be "+
					"left in this host's secret store -- remove it by hand (`%s secret rm %s`) and re-run: %w",
					s.Name, m.Cfg.ContainerProgram(m.P), s.Name, err)
				continue
			}
			m.progress().Warn("removing podman secret %s failed: %v", s.Name, err)
			continue
		}
		m.progress().OK("removed podman secret %s", s.Name)
	}
	return keyErr
}

// deleteDocker takes the compose project down, with the teardown file rendered now fed on
// stdin like the deploy's, so no compose file has to be on this host. The file names the
// project and its one service and nothing else (render.ComposeTeardown), so a remove needs
// only docker.projectName and docker.name of the env file, and a moved certificate or an
// unset secret cannot block a teardown: nothing is declared, so nothing is interpolated and
// no value is read. compose finds the project by the file's own name: key, so a deployment
// created from a file on disk comes down the same way, and a project that is not there is
// not an error. The project is docker.projectName. Once it is down the engine is asked
// whether the container is gone (containerGone), and the remove fails if it is not. The
// teardown file is the module's (compose.Teardown).
func (m *Manager) deleteDocker(ctx context.Context) error {
	cl, err := m.engineClient(ctx)
	if err != nil {
		return err
	}
	file, err := render.ComposeTeardown(m.Cfg)
	if err != nil {
		return err
	}
	if _, err = cl.ComposeDown(ctx, containercli.ComposeOptions{File: file, Project: m.Cfg.Docker.ProjectName,
		Dir: m.projectDir()}); err != nil {
		return err
	}
	return m.containerGone(ctx)
}

// purgeData empties <platform>.dataDir and LEAVES THE DIRECTORY. Removing it would
// throw away the ownership and mode prep established -- on a rootless host that is
// a subuid mapping only `podman unshare` can restore -- so the next deploy would
// have to re-create it, and could not where the parent is not writable by this
// user. What --delete-data promises is that the broker's data is gone, not that
// the mount point is.
//
// On podman, find rather than a shell glob: `rm -rf dir/*` misses dotfiles, and the
// alternatives that do not need two more patterns need a shell. -delete implies
// -depth, so a non-empty subdirectory goes with its contents. On docker the work is done in
// a container (emptyDockerDataDir).
func (m *Manager) purgeData(ctx context.Context) error {
	dir := m.Cfg.ContainerBlock(m.P).DataDir
	// Checked again here, not trusted from config load: a value of `-delete` would be
	// read by find as an expression and empty the current directory, a relative one
	// points somewhere the operator did not mean, and `/` would empty the whole file
	// system. Nothing has run yet.
	if !config.SafeDataDir(dir) {
		return fmt.Errorf("%s.dataDir %q cannot be cleared: it must be an absolute path below the file system root "+
			"that does not start with '-'.\n"+
			"  Set %s.dataDir to the full path of the data directory, e.g. /opt/solace/data",
			m.P, dir, m.P)
	}
	m.logf("clearing data directory %s", dir)
	if m.P == config.Docker {
		return m.emptyDockerDataDir(ctx)
	}
	// dir is absolute and not '-'-led, so it starts with a separator or a drive
	// letter and find reads it as the start path, never as an option or expression.
	args := []string{dir, "-mindepth", "1", "-delete"}
	if m.rootlessPodman() {
		pc, err := m.podmanClient(ctx)
		if err != nil {
			return err
		}
		_, err = pc.Unshare(ctx, append([]string{"find"}, args...)...)
		return err
	}
	return engine.Run(ctx, m.R, runner.Cmd{Argv: append([]string{"find"}, args...)})
}

// --- Lifecycle: Start / Stop / Restart ---------------------------------------
//
// These act on a broker that is already DEPLOYED: the compose file or quadlet unit
// stays on disk and the data directory is untouched, so a stopped broker is one
// `start broker` away from running again. That is the same distinction Kubernetes
// draws by scaling a StatefulSet to 0 rather than deleting it, which is why the CLI
// presents one pair of verbs over both platforms.
//
// Podman drives systemd rather than the engine directly: the quadlet unit owns the
// container's lifecycle, so stopping the container behind systemd's back would just
// invite it to be restarted.

// Start brings the deployed broker back up.
func (m *Manager) Start(ctx context.Context) error {
	if err := m.Preflight(ctx); err != nil {
		return err
	}
	if m.P == config.Podman {
		return m.unitStart(ctx)
	}
	return m.engineDo(ctx, func(c *containercli.Client) (runner.Result, error) { return c.Start(ctx, m.name()) })
}

// Stop shuts the broker down without removing it. The container and its data
// survive -- `remove broker` is what deletes them.
func (m *Manager) Stop(ctx context.Context) error {
	if err := m.Preflight(ctx); err != nil {
		return err
	}
	if m.P == config.Podman {
		return m.unitStop(ctx)
	}
	return m.engineDo(ctx, func(c *containercli.Client) (runner.Result, error) { return c.Stop(ctx, m.name()) })
}

// Restart bounces the broker in place. It applies nothing new: a changed deploy
// artifact needs `deploy broker`, which asks before it restarts.
func (m *Manager) Restart(ctx context.Context) error {
	if err := m.Preflight(ctx); err != nil {
		return err
	}
	if m.P == config.Podman {
		return m.unitRestart(ctx)
	}
	return m.engineDo(ctx, func(c *containercli.Client) (runner.Result, error) { return c.Restart(ctx, m.name()) })
}

// --- Status / Logs / CLI / Shell --------------------------------------------

// brokerNamePart is the part of a container name StatusAll matches beside the label and
// the image: the default container name of this tool (docker.name and podman.name are
// "solace", and the HA hosts are named from it), so a broker made by hand under a
// name this config knows nothing about still shows up when its name says what it is.
const brokerNamePart = "solace"

// brokerImageNames are the image names (the repository, without registry, tag or digest)
// the Solace broker is published as: the solace-pubsub spellings and the pubsubplus ones.
// They are matched in Go by containercli.ImageName, equal and never a substring.
var brokerImageNames = []string{"solace-pubsub-standard", "solace-pubsub-enterprise",
	"pubsubplus-standard", "pubsubplus-enterprise"}

// managedByLabel is the label this tool stamps on every container it creates (the shared
// module's managed-by label, valued with render.ToolName), as the engine's label filter
// takes it.
const managedByLabel = "app.kubernetes.io/managed-by=" + render.ToolName

// listContainers lists every container on this host through the client's List and
// reads the answer. Matching is done in Go on the rows (HasName), because both engines
// treat `--filter name=` as an unanchored regular expression. Under the Echo runner the
// listing is asked for and nothing answers, so the result is empty.
func (m *Manager) listContainers(ctx context.Context) ([]containercli.Row, error) {
	cl, err := m.engineClient(ctx)
	if err != nil {
		return nil, err
	}
	rows, _, err := cl.List(ctx, containercli.ListOptions{})
	if err != nil {
		if m.previewed(err) {
			return nil, nil
		}
		return nil, err
	}
	return rows, nil
}

// printableRow is a listing row as it reaches a table: every field is engine-supplied
// text about a container this tool did not necessarily create, so each passes through
// runner.Printable first.
func printableRow(r containercli.Row) []string {
	return []string{runner.Printable(r.Name), runner.Printable(r.Image), runner.Printable(r.Status)}
}

// StatusAll lists every Solace broker container on this host, not just the one this
// env file names -- the container answer to `--all`, which on Kubernetes surveys the
// cluster. Discovery is by what the module's find matches (containercli.Find): the label
// this tool stamps on what it creates (managedByLabel), a part of the container name
// (brokerNamePart) and the broker's image names (brokerImageNames), any one of them, so a
// broker someone deployed by hand, or under a name this config knows nothing about, still
// shows up. That is the point: the flag
// exists to answer "what is actually running here", which a config-scoped listing
// cannot.
//
// detail adds each container's mounts and any secrets it carries -- the static
// makeup behind the running row.
func (m *Manager) StatusAll(ctx context.Context, detail bool) error {
	if err := m.Preflight(ctx); err != nil {
		return err
	}
	r := m.report()
	cl, err := m.engineClient(ctx)
	if err != nil {
		return err
	}
	rows, _, err := cl.Find(ctx, containercli.Find{Label: managedByLabel, NameContains: brokerNamePart,
		ImageNames: brokerImageNames})
	if err != nil && !m.previewed(err) {
		return fmt.Errorf("listing containers: %w", err)
	}
	names := solaceRows(r, rows)
	if !detail {
		return nil
	}
	for _, name := range names {
		r.Line("")
		r.Section(name)
		// inspect.go decodes the JSON rather than handing the engine a --format
		// template, because the field names differ between docker and podman in
		// ways a template gets silently wrong (see the header comment there). The listing
		// above already judged each container, so the block under it only reads.
		if err := m.inspectAndReportAs(ctx, name, false); err != nil {
			r.Warn("could not inspect %s: %v", name, err)
		}
	}
	return nil
}

// solaceRows prints the header plus every row it is given (the ones whose image names
// a Solace broker), and returns the container names it kept so a caller can go deeper
// on each.
//
// The names did not come from the env file: they came out of `<runtime> ps` on this
// host, which makes them untrusted input on the way back in. A row whose name fails
// containercli.ValidName is still SHOWN -- it is a real container on this host and
// hiding it would be worse -- but its name is not returned, so nothing further is run
// against it. Skipped out loud rather than silently dropped: a missing row reads as
// "no such container". Validating at the boundary is cheaper than trusting every
// consumer downstream.
func solaceRows(s *output.Sink, listed []containercli.Row) []string {
	var names []string
	var rows []output.Row
	var unsafe []string
	for _, row := range listed {
		rows = append(rows, output.Row{Level: listLevel(row.Status), Cells: printableRow(row)})
		if !containercli.ValidName(row.Name) {
			unsafe = append(unsafe, row.Name)
			continue
		}
		names = append(names, row.Name)
	}
	// TaggedTable computes each column from what is actually in it, so a long image ref
	// widens the column instead of running into the next one, and tags each container by
	// its state (listLevel).
	s.TaggedTable([]string{"NAME", "IMAGE", "STATUS"}, rows)
	// A name from the engine's output is a value from outside, so it goes through a marked
	// row as an argument, after the table it is about.
	for _, name := range unsafe {
		s.Warn("not inspected: %q is not a name this tool will pass back to the engine", name)
	}
	// len(rows), not len(names): names holds only the containers whose names passed the
	// check above, so a host running one Solace container under a name this tool will
	// not hand back to the engine printed "none found" directly beneath a table listing it.
	if len(rows) == 0 {
		s.KVRowAt(output.LevelNone, 0, "brokers", "none found on this host")
	}
	return names
}

// Status reports the container's state. Podman also shows its systemd unit.
//
// The listing is what the engine says about the container; the block after it
// is what this tool reads out of `inspect` (inspect.go) -- health under whichever
// spelling this engine uses, and a restart count that on podman comes from systemd
// rather than from the engine's own counter, which a quadlet restart leaves at zero.
// Those are the two facts an operator asking "is my broker healthy" needs and
// neither engine's `ps` line carries.
//
// The listing is `ps --all --no-trunc` with an explicit template, so the columns are
// the same on docker and podman and the PORTS column is never in it: a broker publishes
// a dozen or more ports, and the engine's default table spends most of a terminal line
// on them. Nothing is lost: the ports are in the env file that chose them, in the
// artifact `broker generate` prints, and in the inspect block this command appends. The
// rows are filtered to this container's exact name in Go and printed as this tool's own
// table.
//
// A failed inspect is a WARNING, not a failure: the listing above it already
// answered whether the container exists, so the command has reported something
// useful and must not exit non-zero because the extra detail was unavailable.
func (m *Manager) Status(ctx context.Context) error {
	if err := m.Preflight(ctx); err != nil {
		return err
	}
	if m.P == config.Podman {
		// The unit is podman's half of "is it up": a quadlet container that systemd
		// never started has no engine-side row to find.
		svc := m.name() + ".service"
		sc, err := m.systemdClient(ctx)
		if err == nil {
			_, err = sc.Run(ctx, []string{"status", svc, "--no-pager"}, systemd.RunOptions{})
		}
		if err != nil {
			m.progress().Warn("systemctl status %s reported non-zero (unit not active?): %v", svc, err)
		}
	}
	listed, err := m.listContainers(ctx)
	if err != nil {
		return err
	}
	var rows [][]string
	for _, row := range listed {
		if row.Name == m.name() {
			rows = append(rows, printableRow(row))
		}
	}
	r := m.report()
	// Only read: the state block under it carries the verdict, so a container is counted once.
	cells := make([]output.Row, len(rows))
	for i, row := range rows {
		cells[i] = output.Row{Level: output.LevelNone, Cells: row}
	}
	r.TaggedTable([]string{"NAME", "IMAGE", "STATUS"}, cells)
	// Not under the Echo runner, which answers nothing: the note would say a deployed
	// broker is missing when no listing was ever made.
	if len(rows) == 0 && !m.isEcho() {
		r.Fail("no container named %s on this host", m.name())
	}
	return m.statusDetail(ctx)
}

// statusDetail appends the decoded inspect block to Status, warning rather than
// failing when it cannot be read.
//
// The call is made under the Echo runner too, so a preview still shows the `inspect`
// it would issue -- but the warning is suppressed there. Echo returns no output by
// construction, so the decode cannot succeed, and a preview complaining about a
// parse that was never going to happen reads as a real problem with the deployment.
func (m *Manager) statusDetail(ctx context.Context) error {
	if err := m.inspectAndReport(ctx, m.name()); err != nil && !m.isEcho() {
		m.progress().Warn("could not read %s state in detail: %v", m.name(), err)
	}
	return nil
}

// Describe prints detailed inspection output for this host's broker, the container
// analog of `kubectl describe pod`: `<runtime> container inspect` carries the health
// state, restart count, exit reason, mounts and resource limits that Status's one-line
// listing does not. Podman additionally shows the installed unit definition, which
// answers "what did we actually deploy" -- the summary is already in Status.
func (m *Manager) Describe(ctx context.Context) error {
	if err := m.Preflight(ctx); err != nil {
		return err
	}
	if m.P == config.Podman {
		svc := m.name() + ".service"
		sc, err := m.systemdClient(ctx)
		if err == nil {
			_, err = sc.Run(ctx, []string{"cat", svc}, systemd.RunOptions{})
		}
		if err != nil {
			m.progress().Warn("systemctl cat %s failed (unit not installed?): %v", svc, err)
		}
	}
	return m.engineDo(ctx, func(c *containercli.Client) (runner.Result, error) {
		return c.Run(ctx, []string{"container", "inspect", m.name()}, containercli.RunOptions{})
	})
}

// Logs reads the broker container's logs, with the caller's log selection (follow,
// tail, since, timestamps -- runner.LogOptions, whose values the caller has already
// validated). It prints what is buffered and exits unless the caller asked to follow.
//
// Following is the CALLER's choice, never hard-coded here: a hard-coded `-f` blocks
// until interrupted, and no way to ask for one cannot follow at all.
//
// o.Previous is refused here as well as at pre-run, and that is not belt-and-braces.
// checkFlagPlatforms walks only the flags the operator actually SET, so a defaulted value
// never reaches it -- and this method can be called by something that is not this CLI.
// Neither engine keeps a previous container's log, so passing it through would ask for
// something that cannot exist.
func (m *Manager) Logs(ctx context.Context, o runner.LogOptions) error {
	if err := m.Preflight(ctx); err != nil {
		return err
	}
	return m.engineDo(ctx, func(c *containercli.Client) (runner.Result, error) { return c.Logs(ctx, m.name(), o) })
}

// CopyFrom copies files out of the broker container into the working directory,
// mirroring the k8s verb: each file is attempted, failures are reported per file,
// and the command exits non-zero if any failed.
func (m *Manager) CopyFrom(ctx context.Context, files []string) error {
	if len(files) == 0 {
		return fmt.Errorf("no files specified to copy from the broker")
	}
	if err := m.Preflight(ctx); err != nil {
		return err
	}
	t := m.transport()
	return m.copyEach(files, func(f string) error {
		// config.BaseName, not path.Base -- see the same call in k8s.Cluster.CopyFrom.
		local := config.BaseName(f)
		m.logf("copying %s from container %s", f, m.name())
		if err := t.Download(ctx, config.Primary, f, local); err != nil {
			return err
		}
		m.report().OK("%s -> %s", f, local)
		return nil
	})
}

// transport is the node-local broker transport over this Manager's runner and config, reading
// the rootless session through the Manager's own Host and euid seams.
func (m *Manager) transport() broker.Transport {
	t := NewTransport(m.R, m.Cfg, m.P).(*containerTransport)
	t.host, t.euid = m.Host, m.Geteuid
	return t
}

// copyEach is the per-file loop both copy verbs share: every file is attempted, each
// outcome gets its own report line, and the command fails if ANY file did. Stopping at
// the first failure would hide the files that did copy, which is the opposite of what
// an operator retrieving diagnostics needs to know.
func (m *Manager) copyEach(files []string, one func(f string) error) error {
	var failed int
	for _, f := range files {
		if err := one(f); err != nil {
			m.report().Fail("%s: %v", f, err)
			failed++
		}
	}
	// The failed rows are the count and the command's summary says so; a list that ran to its
	// end returns nil.
	return nil
}

// CopyInto copies local files into destDir inside the broker container.
func (m *Manager) CopyInto(ctx context.Context, files []string, destDir string) error {
	if len(files) == 0 {
		return fmt.Errorf("no files specified to copy into the broker")
	}
	if destDir == "" {
		destDir = "."
	}
	if err := m.Preflight(ctx); err != nil {
		return err
	}
	t := m.transport()
	return m.copyEach(files, func(f string) error {
		m.logf("copying %s into container %s:%s", f, m.name(), destDir)
		if err := t.UploadFile(ctx, config.Primary, f, destDir); err != nil {
			return err
		}
		m.report().OK("%s -> %s:%s", f, m.name(), destDir)
		return nil
	})
}

// CLI opens an interactive Solace CLI session inside the container.
func (m *Manager) CLI(ctx context.Context) error { return m.session(ctx, "cli", "-A") }

// Shell opens an interactive shell inside the container.
func (m *Manager) Shell(ctx context.Context) error { return m.session(ctx, "bash") }

// session attaches this terminal to argv inside the container: `exec -i -t <name> argv`.
func (m *Manager) session(ctx context.Context, argv ...string) error {
	if err := m.Preflight(ctx); err != nil {
		return err
	}
	cl, err := m.engineClient(ctx)
	if err != nil {
		return err
	}
	res, err := cl.Attach(m.name(), engine.Terminal(), argv...)
	return engine.Attached(m.Cfg.ContainerProgram(m.P), res, err)
}

// --- helpers ----------------------------------------------------------------

// systemctlUser says whether systemctl talks to the user manager (`--user`): rootless
// podman, which config derives into SystemctlUser from podman.rootful. It is the one
// source for the flag every systemd.* builder takes.
func (m *Manager) systemctlUser() bool { return m.Cfg.Podman.SystemctlUser != "" }

// unitDo runs one call of the systemd client against this deployment's unit
// (<name>.service) and returns its error: start, stop, restart and daemon-reload (unit
// ""). systemdClient repairs the user session first, so these paths work from commands that
// never reach PrepHost.
func (m *Manager) unitDo(ctx context.Context, f func(c *systemd.Client, unit string) (runner.Result, error)) error {
	c, err := m.systemdClient(ctx)
	if err != nil {
		return err
	}
	_, err = f(c, m.name()+".service")
	return err
}

// engineDo runs one call of the container client and returns its error.
func (m *Manager) engineDo(ctx context.Context, f func(c *containercli.Client) (runner.Result, error)) error {
	c, err := m.engineClient(ctx)
	if err != nil {
		return err
	}
	_, err = f(c)
	return err
}

// statusCommand is the systemctl line a refusal hands the operator to check svc by hand.
func (m *Manager) statusCommand(svc string) string {
	if m.systemctlUser() {
		return "systemctl --user status " + svc
	}
	return "systemctl status " + svc
}

func (m *Manager) daemonReload(ctx context.Context) error {
	return m.unitDo(ctx, func(c *systemd.Client, _ string) (runner.Result, error) { return c.DaemonReload(ctx) })
}

func (m *Manager) unitStart(ctx context.Context) error {
	return m.unitDo(ctx, func(c *systemd.Client, u string) (runner.Result, error) { return c.Start(ctx, u) })
}

func (m *Manager) unitStop(ctx context.Context) error {
	return m.unitDo(ctx, func(c *systemd.Client, u string) (runner.Result, error) { return c.Stop(ctx, u) })
}

func (m *Manager) unitRestart(ctx context.Context) error {
	return m.unitDo(ctx, func(c *systemd.Client, u string) (runner.Result, error) { return c.Restart(ctx, u) })
}

// checkPodmanEUID is the executor-side call of the one guard definition
// (GuardPodmanEUID, euid.go). cli.prepare has already refused a mismatch before
// any command ran, so in production this never fires -- it is kept at the two
// sites where a wrong-account run does LASTING damage, Deploy's writes into the
// secret store and PrepHost's mkdir/chown, because an executor must not assume
// its caller checked. That is the same stance the clients take on their own checks.
func (m *Manager) checkPodmanEUID() error {
	return GuardPodmanEUID(m.Cfg, m.P, m.R, m.Geteuid())
}

// fileExists reports whether p exists.
func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// platformTitle is the display name for the platform in Check output/errors.
func platformTitle(p config.Platform) string {
	if p == config.Podman {
		return "Podman"
	}
	return "Docker"
}

// orValue renders an empty string as fallback -- a package-local copy of the k8s
// report formatter (one small copy per package, not over-DRY'd across packages).
func orValue(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

func orNone(s string) string { return orValue(s, "(none)") }

// setOrMissing renders a secret's presence without echoing it.
func setOrMissing(s string) string {
	if s == "" {
		return "MISSING"
	}
	return "set"
}

// secretSummary reports the externalized secrets by name, whether each value is
// present, and the mechanism this platform supplies them through. Values never
// appear.
func secretSummary(p config.Platform, secrets []render.ContainerSecret) string {
	store := "podman secret store"
	if p == config.Docker {
		store = "compose environment secrets"
	}
	parts := make([]string, 0, len(secrets))
	for _, s := range secrets {
		// The certificate's value is read from its files at deploy, never at report
		// time, so set/MISSING would always say MISSING. The source keys are the
		// honest answer; whether the files are readable is SecretPreflight's to say.
		if len(s.SourceFiles) > 0 {
			from := "tls.certKey + tls.cert"
			if len(s.SourceFiles) > 2 {
				from += " + tls.cas"
			}
			parts = append(parts, s.Name+"=(from "+from+")")
			continue
		}
		parts = append(parts, s.Name+"="+setOrMissing(s.Value))
	}
	return fmt.Sprintf("%s (%s)", strings.Join(parts, " "), store)
}
