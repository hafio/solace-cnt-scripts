package container

import (
	"context"

	"github.com/hafio/go-deploy-utility/output"
)

// Preflight is the read-only probe every operation that reaches the engine runs first. `<runtime>
// info` is the daemon-style equivalent of the cluster's `auth can-i`: it answers
// with one round-trip whether this process can actually talk to the engine, which
// on docker means the daemon is up and this user is in the right group, and on
// rootless podman means the user session and its subuid mapping exist.
//
// It runs before the first artifact is written, not after. A deploy that renders a
// compose file or installs a quadlet unit and only then discovers a stopped daemon
// leaves host state the operator now has to reason about; failing first keeps
// "nothing happened" true.
//
// There is deliberately no skip flag. The one caller that has no engine to probe is the
// Echo runner, which is a TEST seam rather than anything an operator can reach -- there is
// no --dry-run, and `generate` is how you look before leaping -- so it takes the branch
// below and nothing user-facing needs a flag.
// It never starts the daemon or logs anyone in: both are the operator's decisions,
// made with privileges this tool should not be exercising on their behalf.
//
// It asks once per Manager (EngineChecked): a command that reaches the engine through two
// entries, or one whose caller has already asked, does not ask again. Under --watch each
// refresh builds its own Manager and so asks once per refresh.
func (m *Manager) Preflight(ctx context.Context) error {
	if m.EngineChecked {
		return nil
	}
	cl, err := m.engineClient(ctx)
	if err != nil {
		return err
	}
	// The client's Info is `<runtime> info`. Under the Echo runner it is echoed so the
	// preview shows it, and the assertion is skipped below: the Echo runner answers
	// nothing, and there is no engine to answer.
	_, err = cl.Info(ctx)
	if m.isEcho() {
		if err != nil {
			return err
		}
		m.EngineChecked = true
		m.report().KVRowAt(output.LevelSkip, reportKeyWidth, "engine", "skipped (preview)")
		return nil
	}
	// The engine's own message already went to stderr; the client's error adds the one line
	// that says what to do about it, which differs by engine and rootless mode and is shared
	// with solmq-conn-util (the shared client's engine hint).
	m.EngineChecked = err == nil
	return err
}
