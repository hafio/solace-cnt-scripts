package container

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/hafio/go-deploy-utility/containercli/inspect"

	"github.com/hafio/go-deploy-utility/output"
	"github.com/hafio/go-deploy-utility/runner"
	"solace/internal/config"
)

// Container status is read as JSON and decoded by the shared inspect package
// (github.com/hafio/go-deploy-utility/containercli/inspect), rather than handed to the
// engine as a `--format` Go template, and the reason is that the two engines do not
// agree on the shape a template has to name. Decode smooths over each disagreement, so a
// template would get them silently wrong rather than loudly:
//
//   - `.Name` carries a LEADING SLASH on docker (`/solbroker`) and none on podman.
//   - The health block is `State.Health` on docker and `State.Healthcheck` on podman. A
//     template naming either one renders EMPTY on the other engine, which reads exactly
//     like "no healthcheck configured" -- the single most misleading thing this report
//     could say about a broker.
//   - `RestartCount` counts restarts the ENGINE performed. On podman the unit is a
//     quadlet, and systemd restarts it by replacing the container, so the engine's own
//     counter stays 0 through any number of restarts. The truthful number is systemd's
//     NRestarts (restartCount below). ASSUMED, NOT VERIFIED: podman was not testable
//     here.
//
// Decoding also lets a missing or unparseable field degrade to "(unknown)" beside the
// fields that did decode, where a template failure loses the whole line.
//
// What is NOT read is as deliberate: the environment, which Decode never decodes. On
// docker the compose secrets are environment-sourced, so a report that dumped it would
// put the admin password on a terminal, into scrollback, and into whatever ticket the
// output is pasted into. Secrets appear here only as MOUNT PATHS -- named, never read.

// health returns the health status of c, and whether a healthcheck is configured at all.
// An engine reports an unconfigured healthcheck as an empty status, which is why the two
// are separate answers: "no healthcheck" and "health unknown" must not print the same.
func health(c inspect.Container) (string, bool) {
	h := c.State.Health
	switch {
	case h.Status == "":
		return "", false
	case h.FailingStreak > 0:
		return fmt.Sprintf("%s (failing streak %d)", h.Status, h.FailingStreak), true
	}
	return h.Status, true
}

// inspectContainer captures and decodes one container's inspect output. An empty array
// is not an error from the engine -- it is what a name it does not know produces -- so
// the client reports it as runner.ErrNotFound, since every caller asked about a container
// it believed existed. Under the Echo runner the client has no answer to decode
// (runner.ErrUnanswered), and the caller reports the argv it would have run.
func (m *Manager) inspectContainer(ctx context.Context, name string) (inspect.Container, error) {
	cl, err := m.engineClient(ctx)
	if err != nil {
		return inspect.Container{}, err
	}
	cs, _, err := cl.Inspect(ctx, name)
	if err != nil {
		return inspect.Container{}, err
	}
	// The client answers one name asked for with the container or an error, so cs holds it.
	return cs[0], nil
}

// restartCount answers "how many times has this broker restarted" per platform.
//
// On docker the engine's own counter is the answer. On podman it is not: a quadlet
// unit is restarted by systemd, which stops and REPLACES the container, so the
// engine's counter is 0 on a unit that has restarted twenty times. systemd's
// NRestarts is the number that means what the operator is asking. A systemctl that
// cannot answer (the unit is not installed, or this is a rootful/rootless mismatch)
// yields ok=false rather than a wrong zero.
//
// systemd is consulted ONLY for the container this env file names. `status broker
// --all` discovers containers by image, so it can reach a broker this config knows
// nothing about -- and this env file's unit restart count is not that container's
// number. There the engine's own counter is reported, understating a systemd
// restart rather than attributing the wrong unit's.
func (m *Manager) restartCount(ctx context.Context, s inspect.Container) (int, bool) {
	if m.P != config.Podman || s.Name != m.name() {
		return s.RestartCount, true
	}
	sc, err := m.systemdClient(ctx)
	if err != nil {
		return 0, false
	}
	// The client refuses a negative or non-numeric answer, and systemd answers a unit it
	// does not know with an empty value: either way the count is unknown, and its text is
	// not printed.
	n, _, err := sc.NRestarts(ctx, m.name()+".service")
	if err != nil {
		return 0, false
	}
	return n, true
}

// stateRow is one row of the state block with the level it is tagged at. A value that is only
// read, not judged, is LevelNone: it draws no tag and is not counted.
type stateRow struct {
	level      output.Level
	key, value string
}

// stateLevel is the verdict on a container's state word (the engine's own spelling, lower
// case): running is ok; exited, dead and restarting need intervention; created and paused are
// not there yet; anything else is not judged.
func stateLevel(state string) output.Level {
	switch state {
	case "running":
		return output.LevelOK
	case "exited", "dead", "restarting":
		return output.LevelFail
	case "created", "paused":
		return output.LevelWarn
	}
	return output.LevelNone
}

// healthLevel is the verdict on a health status: healthy is ok, unhealthy needs
// intervention, starting is not there yet; none configured, or a word this does not know, is
// not judged.
func healthLevel(status string) output.Level {
	switch status {
	case "healthy":
		return output.LevelOK
	case "unhealthy":
		return output.LevelFail
	case "starting":
		return output.LevelWarn
	}
	return output.LevelNone
}

// listLevel is the verdict on the STATUS cell of the engine's listing, which is free text
// ("Up 2 hours (healthy)", "Exited (1) 3 hours ago", "Up 5 seconds (health: starting)").
func listLevel(text string) output.Level {
	t := strings.ToLower(text)
	switch {
	case strings.Contains(t, "unhealthy"), strings.HasPrefix(t, "exited"), strings.HasPrefix(t, "dead"),
		strings.HasPrefix(t, "restarting"):
		return output.LevelFail
	case strings.Contains(t, "starting"), strings.HasPrefix(t, "created"), strings.HasPrefix(t, "paused"):
		return output.LevelWarn
	case strings.HasPrefix(t, "up"):
		return output.LevelOK
	}
	return output.LevelNone
}

// stateRows renders the decoded state as the report block both `status broker` and
// `status broker --all --detail` print. Fields that do not apply are omitted rather
// than shown empty: a stopped container has no health to report, and a running one
// has no exit code worth printing. State and health carry a verdict (choice 1a of step 4);
// everything else is only read.
func (m *Manager) stateRows(ctx context.Context, s inspect.Container) []stateRow {
	rows := []stateRow{
		{output.LevelNone, "name", runner.Printable(s.Name)},
		{output.LevelNone, "image", runner.Printable(s.Image)},
		{stateLevel(s.State.Status), "state", orUnknown(runner.Printable(s.State.Status))},
	}
	if status, configured := health(s); configured {
		rows = append(rows, stateRow{healthLevel(s.State.Health.Status), "health", status})
	} else {
		rows = append(rows, stateRow{output.LevelNone, "health", "(no healthcheck configured)"})
	}
	if n, ok := m.restartCount(ctx, s); ok {
		// A container that is serving and has restarted is worth a warning (parity body,
		// "restarts while serving"); one that is not serving is judged by its state alone.
		lvl := output.LevelNone
		if n > 0 && stateLevel(s.State.Status) == output.LevelOK {
			lvl = output.LevelWarn
		}
		rows = append(rows, stateRow{lvl, "restarts", strconv.Itoa(n)})
	} else {
		// Podman only, and worth saying why rather than printing a zero this tool
		// has no basis for: systemd owns the count and systemd did not answer.
		rows = append(rows, stateRow{output.LevelNone, "restarts", "(unknown: systemd did not report NRestarts)"})
	}
	if s.State.Running {
		rows = append(rows, stateRow{output.LevelNone, "started", orUnknown(runner.Printable(s.State.StartedAt))})
	} else {
		rows = append(rows,
			stateRow{output.LevelNone, "finished", orUnknown(runner.Printable(s.State.FinishedAt))},
			stateRow{output.LevelNone, "exit code", strconv.Itoa(s.State.ExitCode)})
		if s.State.Error != "" {
			rows = append(rows, stateRow{output.LevelNone, "error", runner.Printable(s.State.Error)})
		}
	}
	return rows
}

// reportState prints the state block plus the mount list, with the verdicts of stateRows.
// Mounts are how a broker's secrets show up and deliberately the only way they do -- they
// live in files under /mnt/secrets/<setting>, so listing the mount names every one of them
// without reading any. The mount COUNT is a row of the block and each mount a row of its own.
func (m *Manager) reportState(ctx context.Context, s inspect.Container) {
	m.reportStateAs(ctx, s, true)
}

// reportStateAs is reportState with the verdicts switched off for `status --all --detail`,
// whose listing already carries one per container and would otherwise count each twice.
func (m *Manager) reportStateAs(ctx context.Context, s inspect.Container, judged bool) {
	r := m.report()
	rows := m.stateRows(ctx, s)
	count := "(none)"
	if len(s.Mounts) > 0 {
		count = strconv.Itoa(len(s.Mounts))
	}
	rows = append(rows, stateRow{output.LevelNone, "mounts", count})
	for _, mt := range s.Mounts {
		mode := "ro"
		if mt.RW {
			mode = "rw"
		}
		rows = append(rows, stateRow{output.LevelNone, "mount",
			fmt.Sprintf("%s -> %s (%s)", runner.Printable(mt.Source), runner.Printable(mt.Destination), mode)})
	}
	width := 0
	for _, row := range rows {
		width = max(width, len(row.key))
	}
	for _, row := range rows {
		l := row.level
		if !judged {
			l = output.LevelNone
		}
		r.KVRowAt(l, width, row.key, row.value)
	}
}

// inspectAndReport is the whole sequence for one container: capture, decode,
// print. A failure is reported against the name it was asked about and returned, so
// a caller looping over several containers can carry on with the rest.
func (m *Manager) inspectAndReport(ctx context.Context, name string) error {
	return m.inspectAndReportAs(ctx, name, true)
}

// inspectAndReportAs is inspectAndReport with the verdicts of the state block switched on or
// off (reportStateAs).
func (m *Manager) inspectAndReportAs(ctx context.Context, name string, judged bool) error {
	s, err := m.inspectContainer(ctx, name)
	if err != nil {
		return err
	}
	m.reportStateAs(ctx, s, judged)
	return nil
}

func orUnknown(s string) string { return orValue(s, "(unknown)") }
