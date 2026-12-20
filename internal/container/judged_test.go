package container

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/hafio/go-deploy-utility/containercli"
	"github.com/hafio/go-deploy-utility/output"

	"solace/internal/config"
)

// TestListLevelJudgesTheEnginesStatusText: choice 1a of step 4 for the listing cell, in
// the engines' own words. Unhealthy outranks the Up in front of it, starting is not there
// yet, and a word nobody knows is not judged.
func TestListLevelJudgesTheEnginesStatusText(t *testing.T) {
	for text, want := range map[string]output.Level{
		"Up 2 hours (healthy)":            output.LevelOK,
		"Up 5 seconds":                    output.LevelOK,
		"Up 2 hours (unhealthy)":          output.LevelFail,
		"Exited (1) 3 hours ago":          output.LevelFail,
		"Dead":                            output.LevelFail,
		"Restarting (1) 5 seconds ago":    output.LevelFail,
		"Up 5 seconds (health: starting)": output.LevelWarn,
		"Created":                         output.LevelWarn,
		"Paused":                          output.LevelWarn,
		"something else":                  output.LevelNone,
	} {
		if got := listLevel(text); got != want {
			t.Errorf("listLevel(%q) = %v, want %v", text, got, want)
		}
	}
}

// TestStateAndHealthLevels: the same choice for the decoded state and health words.
func TestStateAndHealthLevels(t *testing.T) {
	for state, want := range map[string]output.Level{
		"running": output.LevelOK, "exited": output.LevelFail, "dead": output.LevelFail,
		"restarting": output.LevelFail, "created": output.LevelWarn, "paused": output.LevelWarn, "": output.LevelNone,
	} {
		if got := stateLevel(state); got != want {
			t.Errorf("stateLevel(%q) = %v, want %v", state, got, want)
		}
	}
	for status, want := range map[string]output.Level{
		"healthy": output.LevelOK, "unhealthy": output.LevelFail, "starting": output.LevelWarn, "": output.LevelNone,
	} {
		if got := healthLevel(status); got != want {
			t.Errorf("healthLevel(%q) = %v, want %v", status, got, want)
		}
	}
}

const unhealthyInspect = `[{
  "Name": "/solbroker", "RestartCount": 0,
  "State": {"Status": "running", "Running": true, "StartedAt": "2026-09-08T10:11:12Z", "ExitCode": 0,
            "Health": {"Status": "unhealthy", "FailingStreak": 4}},
  "Config": {"Image": "solace/solace-pubsub-standard:10.10.1.128"}, "Mounts": []
}]`

// TestAnUnhealthyContainerIsAFailAndOnlyTheVerdictRowsAreCounted: the state block tags state
// and health, counts them, and leaves what is only read (name, image, restarts, mounts)
// without a tag and uncounted.
func TestAnUnhealthyContainerIsAFailAndOnlyTheVerdictRowsAreCounted(t *testing.T) {
	m, rr, buf := newCapMgr(ctrCfg(config.Docker, "false"), config.Docker)
	m.Tally = &output.Tally{}
	capOutFor(rr, func(string, []string) []byte { return []byte(unhealthyInspect) })
	if err := m.inspectAndReport(context.Background(), "solbroker"); err != nil {
		t.Fatalf("inspectAndReport: %v", err)
	}
	got := buf.String()
	for _, want := range []string{"[ ok ] state", "[fail] health", "       name", "       restarts", "       mounts   : (none)"} {
		if !strings.Contains(got, want) {
			t.Errorf("report lacks %q:\n%s", want, got)
		}
	}
	if !m.Tally.Failed() {
		t.Errorf("an unhealthy container did not fail the tally:\n%s", got)
	}
	var sum bytes.Buffer
	err := output.New(&sum).Summary("status", m.Tally)
	if !strings.Contains(sum.String(), "status: 1 ok, 0 warn, 0 skip, 1 fail") || !output.Printed(err) {
		t.Errorf("summary = %q (err %v), want one ok and one fail", sum.String(), err)
	}
}

// TestAnExitedContainerIsAFailAndTheDetailOfAllCanBeLeftUnjudged: a stopped container is a
// [fail]; `status --all --detail` prints the same block without verdicts, because the
// listing above it already judged the container.
func TestAnExitedContainerIsAFailAndTheDetailOfAllCanBeLeftUnjudged(t *testing.T) {
	const exited = `[{"Name": "/solbroker", "State": {"Status": "exited", "Running": false, "ExitCode": 137,
	  "FinishedAt": "2026-09-08T10:11:12Z"}, "Config": {"Image": "img"}, "Mounts": []}]`
	m, rr, buf := newCapMgr(ctrCfg(config.Docker, "false"), config.Docker)
	m.Tally = &output.Tally{}
	capOutFor(rr, func(string, []string) []byte { return []byte(exited) })
	if err := m.inspectAndReport(context.Background(), "solbroker"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "[fail] state") || !m.Tally.Failed() {
		t.Errorf("an exited container: report %q, failed %v, want a [fail] state row", buf.String(), m.Tally.Failed())
	}

	m2, rr2, buf2 := newCapMgr(ctrCfg(config.Docker, "false"), config.Docker)
	m2.Tally = &output.Tally{}
	capOutFor(rr2, func(string, []string) []byte { return []byte(exited) })
	if err := m2.inspectAndReportAs(context.Background(), "solbroker", false); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf2.String(), "[fail]") || m2.Tally.Failed() {
		t.Errorf("an unjudged block: report %q, failed %v, want no tags and no count", buf2.String(), m2.Tally.Failed())
	}
}

// TestSolaceRowsTagsEachContainerByItsStatus: the --all listing is a tagged table, counted
// once per container, and a name the tool will not hand back is a [warn] row that carries
// the name as data.
func TestSolaceRowsTagsEachContainerByItsStatus(t *testing.T) {
	const img = "solace/solace-pubsub-standard:latest"
	listed := []containercli.Row{
		{Name: "up", Image: img, Status: "Up 2 hours (healthy)"},
		{Name: "down", Image: img, Status: "Exited (1) 3 hours ago"},
		{Name: "bad;name", Image: img, Status: "Up 3 hours"},
	}
	var buf bytes.Buffer
	var tally output.Tally
	names := solaceRows(output.New(&buf).Counting(&tally), listed)
	if len(names) != 2 {
		t.Fatalf("names = %v, want the two valid ones", names)
	}
	out := buf.String()
	for _, want := range []string{"[ ok ] up", "[fail] down", `[warn] not inspected: "bad;name"`} {
		if !strings.Contains(out, want) {
			t.Errorf("listing lacks %q:\n%s", want, out)
		}
	}
	var sum bytes.Buffer
	_ = output.New(&sum).Summary("status", &tally)
	if !strings.Contains(sum.String(), "2 ok, 1 warn, 0 skip, 1 fail") && !strings.Contains(sum.String(), "status: 2 ok, 1 warn") {
		t.Errorf("tally = %q, want the two listed rows and the warning counted", sum.String())
	}

	buf.Reset()
	solaceRows(output.New(&buf), nil)
	if !strings.Contains(buf.String(), "brokers : none found on this host") || strings.Contains(buf.String(), "[info]") {
		t.Errorf("an empty host printed %q, want an untagged none-found row", buf.String())
	}
}

// TestAMissingContainerIsAFailRow: no container of this name in the listing is a counted
// [fail], where it used to be a parenthesised note.
func TestAMissingContainerIsAFailRow(t *testing.T) {
	m, rr, buf := newCapMgr(ctrCfg(config.Docker, "false"), config.Docker)
	m.Tally = &output.Tally{}
	capOutFor(rr, func(string, []string) []byte { return nil })
	_ = m.Status(context.Background())
	if !strings.Contains(buf.String(), "[fail] no container named solace on this host") || !m.Tally.Failed() {
		t.Errorf("status of a missing container printed %q (failed %v), want the [fail] row", buf.String(), m.Tally.Failed())
	}
}

// TestFailRowCarriesTheRemedyWhileValidating: a failed check puts its remedy on its own
// [fail] row as further lines and returns an error that keep drops, so the count and the
// text are each there once; outside validate the row is short and the error carries the
// remedy, as deploy needs it.
func TestFailRowCarriesTheRemedyWhileValidating(t *testing.T) {
	m, _, buf := limitsMgr(t, config.Docker, false, "65536\n")
	m.Tally = &output.Tally{}
	m.validating = true
	err := m.checkNrOpen(context.Background(), false)
	var rep reportedError
	if !errors.As(err, &rep) {
		t.Fatalf("err = %v, want a reported error", err)
	}
	got := buf.String()
	if !strings.Contains(got, "[fail] nr_open: 65536 (need 1048576)\n     > fs.nr_open is 65536, needs 1048576.") ||
		!strings.Contains(got, "sysctl -w fs.nr_open") {
		t.Errorf("the row lacks its remedy:\n%s", got)
	}
	if !m.Tally.Failed() {
		t.Error("the failed row was not counted")
	}
	if left := m.keep(err); left != nil {
		t.Errorf("keep(reported) = %v, want nil: the row already says it", left)
	}

	m2, _, buf2 := limitsMgr(t, config.Docker, false, "65536\n")
	m2.Tally = &output.Tally{}
	err = m2.checkNrOpen(context.Background(), false)
	if err == nil || errors.As(err, &rep) || strings.Contains(buf2.String(), "     > ") {
		t.Errorf("outside validate: err %v, row %q, want a plain error and a one-line row", err, buf2.String())
	}
	if left := m2.keep(err); left == nil {
		t.Error("keep dropped an error whose row did not carry it")
	}
}

// TestValidateDropsReportedErrorsAndKeepsTheRest: Check returns nothing for failures that
// are rows, so the command's summary alone ends it, with or without a Tally.
func TestValidateDropsReportedErrorsAndKeepsTheRest(t *testing.T) {
	m, _, buf := limitsMgr(t, config.Docker, false, "65536\n")
	m.Tally = &output.Tally{}
	if err := m.Check(context.Background()); err != nil {
		t.Errorf("Check with a failed row err = %v, want nil: the summary carries it", err)
	}
	if !m.Tally.Failed() || !strings.Contains(buf.String(), "[fail] nr_open") {
		t.Errorf("Check did not count and print the failed nr_open row:\n%s", buf.String())
	}
	if m.validating {
		t.Error("Check left the Manager validating")
	}

	m2, _, _ := limitsMgr(t, config.Docker, false, "65536\n")
	if err := m2.Check(context.Background()); err != nil {
		t.Errorf("Check with no Tally err = %v, want nil too: a printed row is never returned", err)
	}
}

// TestCopyCountsItsRowsAndLeavesTheVerdictToTheSummary: with a Tally the per-file [fail]
// rows are the count and CopyFrom returns nil.
func TestCopyCountsItsRowsAndLeavesTheVerdictToTheSummary(t *testing.T) {
	m, rr, _ := newCapMgr(ctrCfg(config.Docker, "false"), config.Docker)
	m.Tally = &output.Tally{}
	capFail(rr, failOn("cp"))
	if err := m.CopyFrom(context.Background(), []string{"a.log", "b.log"}); err != nil {
		t.Errorf("CopyFrom with a Tally err = %v, want nil", err)
	}
	if !m.Tally.Failed() {
		t.Error("the failed files were not counted")
	}
}

// TestACanceledRedeployIsTheDeclinedError: Manager.cancelled returns the one declined error
// and prints nothing; the command prints the info line.
func TestACanceledRedeployIsTheDeclinedError(t *testing.T) {
	m, _, buf := newCapMgr(ctrCfg(config.Docker, "false"), config.Docker)
	if err := m.cancelled(); err == nil || err.Error() != "cancelled; nothing was changed" || buf.Len() != 0 {
		t.Errorf("cancelled() = %v, printed %q, want the declined error and no output", err, buf.String())
	}
}

// TestADnsFailureCarriesItsRemedyWhileValidating: an HA node name that does not resolve is
// a [fail] row with the remedy on it, reported so the summary says it once.
func TestADnsFailureCarriesItsRemedyWhileValidating(t *testing.T) {
	m, _, buf := newCapMgr(ctrCfg(config.Docker, "true"), config.Docker)
	m.Tally = &output.Tally{}
	m.Resolve = func(string) bool { return false }
	m.validating = true
	err := m.checkDNS(context.Background())
	var rep reportedError
	if !errors.As(err, &rep) {
		t.Fatalf("err = %v, want a reported error", err)
	}
	if !strings.Contains(buf.String(), "[fail] primary hostname does NOT resolve") ||
		!strings.Contains(buf.String(), "> add it to DNS or /etc/hosts on this host") {
		t.Errorf("the rows lack the remedy:\n%s", buf.String())
	}
}

// TestARunningContainerThatRestartedIsAWarn: a serving container with restarts is `[warn]`
// (the parity rule "restarts while serving"); no restarts, or a container that is not
// serving, leaves the row untagged. Under the unjudged `--all --detail` block it is untagged
// whatever the count.
func TestARunningContainerThatRestartedIsAWarn(t *testing.T) {
	run := func(status string, restarts int, judged bool) (string, *output.Tally) {
		body := fmt.Sprintf(`[{"Name": "/solbroker", "RestartCount": %d, "State": {"Status": %q,
		  "Running": %t, "StartedAt": "2026-09-08T10:11:12Z", "ExitCode": 0}, "Config": {"Image": "img"}, "Mounts": []}]`,
			restarts, status, status == "running")
		m, rr, buf := newCapMgr(ctrCfg(config.Docker, "false"), config.Docker)
		m.Tally = &output.Tally{}
		capOutFor(rr, func(string, []string) []byte { return []byte(body) })
		if err := m.inspectAndReportAs(context.Background(), "solbroker", judged); err != nil {
			t.Fatal(err)
		}
		return buf.String(), m.Tally
	}
	if out, _ := run("running", 3, true); !strings.Contains(out, "[warn] restarts") {
		t.Errorf("running with 3 restarts:\n%s", out)
	}
	if out, _ := run("running", 0, true); strings.Contains(out, "[warn] restarts") {
		t.Errorf("running with none:\n%s", out)
	}
	if out, _ := run("exited", 3, true); strings.Contains(out, "[warn] restarts") {
		t.Errorf("a stopped container is judged by its state alone:\n%s", out)
	}
	if out, tl := run("running", 3, false); strings.Contains(out, "[warn]") || tl.Failed() {
		t.Errorf("unjudged block:\n%s", out)
	}
}
