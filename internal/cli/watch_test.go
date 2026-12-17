package cli

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hafio/go-deploy-utility/exitcode"
	"github.com/hafio/go-deploy-utility/runner"
	"github.com/hafio/go-deploy-utility/runner/runnertest"
	"github.com/hafio/go-deploy-utility/watch"

	"solace/internal/engine"
)

// stopAfter is a Sleep seam that records each interval it was asked to wait and ends the
// watch on its nth call, so a test runs exactly n refreshes without waiting for any.
func stopAfter(n int, got *[]time.Duration) func(context.Context, time.Duration) error {
	return func(_ context.Context, d time.Duration) error {
		*got = append(*got, d)
		if len(*got) >= n {
			return context.Canceled
		}
		return nil
	}
}

// watchSection matches the timestamped section line an appended refresh opens with.
var watchSection = regexp.MustCompile(`(?m)^=== \d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2} =+$`)

// TestWatchRedrawsInPlaceOnATerminal: on a terminal every refresh clears the screen, names
// what it is watching and how often, then reruns the same report -- here twice, at the
// --interval asked for.
func TestWatchRedrawsInPlaceOnATerminal(t *testing.T) {
	var slept []time.Duration
	out, err := runRootWith(t, []string{"broker", "status", "--all", "--watch", "--interval", "1s",
		"--platform", "docker", "--env", writeCtrStandaloneEnv(t)}, func(a *App) {
		echoRunner(a)
		a.Terminal = func() bool { return true }
		a.Sleep = stopAfter(2, &slept)
	})
	if err != nil {
		t.Fatalf("err = %v, want nil: the watch ends cleanly", err)
	}
	if got := strings.Count(out, watch.ClearScreen); got != 2 {
		t.Errorf("cleared the screen %d times, want once per refresh (2):\n%q", got, out)
	}
	if got := strings.Count(out, "Every 1s: solace-util broker status --all"); got != 2 {
		t.Errorf("header shown %d times, want 2:\n%s", got, out)
	}
	if got := strings.Count(out, "+ docker ps"); got != 2 {
		t.Errorf("the report ran %d times, want 2:\n%s", got, out)
	}
	if len(slept) != 2 || slept[0] != time.Second {
		t.Errorf("slept %v, want two waits of 1s", slept)
	}
}

// TestWatchAppendsWhenNotATerminal: piped or redirected, a refresh never writes an escape
// byte -- each report is appended under its own timestamped section line instead, so a log
// of a watch stays plain text.
func TestWatchAppendsWhenNotATerminal(t *testing.T) {
	var slept []time.Duration
	out, err := runRootWith(t, []string{"broker", "status", "--watch",
		"--platform", "docker", "--env", writeCtrStandaloneEnv(t)}, func(a *App) {
		echoRunner(a)
		a.Terminal = func() bool { return false }
		a.Sleep = stopAfter(2, &slept)
	})
	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if strings.Contains(out, "\x1b") {
		t.Errorf("a redirected watch wrote an escape sequence:\n%q", out)
	}
	if got := len(watchSection.FindAllString(out, -1)); got != 2 {
		t.Errorf("found %d timestamped section lines, want one per refresh (2):\n%s", got, out)
	}
	if len(slept) != 2 || slept[0] != watch.DefaultInterval {
		t.Errorf("slept %v, want the 5s default each time", slept)
	}
}

// TestWatchChecksTheEngineOncePerRefresh: each refresh of a container status is a command of
// its own, so it asks `<runtime> info` first, once -- two refreshes, two checks, not one for
// the whole watch and not one per call the refresh makes.
func TestWatchChecksTheEngineOncePerRefresh(t *testing.T) {
	var slept []time.Duration
	out, err := runRootWith(t, []string{"broker", "status", "--detail", "--watch",
		"--platform", "docker", "--env", writeCtrStandaloneEnv(t)}, func(a *App) {
		echoRunner(a)
		a.Terminal = func() bool { return false }
		a.Sleep = stopAfter(2, &slept)
	})
	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if n := strings.Count(out, "+ docker info\n"); n != 2 {
		t.Errorf("%d `info` calls over two refreshes, want 2:\n%s", n, out)
	}
}

// TestWatchKeepsGoingAfterAFailedRefresh: a refresh that fails -- here the engine refusing
// the listing -- is shown, and the next one still runs. Someone watching wants to see an
// outage come and go, not restart the watch by hand.
func TestWatchKeepsGoingAfterAFailedRefresh(t *testing.T) {
	ps := 0
	rr := &opRunner{fail: func(c opCall) error {
		if len(c.args) > 0 && c.args[0] == "ps" {
			ps++
			if ps == 1 {
				return errors.New("engine unreachable")
			}
		}
		return nil
	}}
	var slept []time.Duration
	var err error
	errOut := captureStderr(t, func() {
		_, err = runRootWith(t, []string{"broker", "status", "--all", "--watch", "--interval", "2s",
			"--platform", "docker", "--env", writeCtrStandaloneEnv(t)}, func(a *App) {
			a.NewRunner = func(*App) runner.Runner { return rr }
			a.Terminal = func() bool { return false }
			a.Sleep = stopAfter(2, &slept)
		})
	})
	if err != nil {
		t.Fatalf("err = %v, want nil: a failed refresh does not end the watch", err)
	}
	if !strings.Contains(errOut, "engine unreachable") || !strings.Contains(errOut, "trying again in 2s") {
		t.Errorf("stderr = %q, want the failure shown with the retry", errOut)
	}
	// The first refresh fails at its first listing; the second runs the find's two (the name and
	// image listing, then the label listing), so the refresh after the failure did run.
	if ps != 3 {
		t.Errorf("the listing ran %d times, want 3 -- the refresh after the failure must still run", ps)
	}
}

// TestWatchEndsQuietlyWhenInterrupted: Ctrl-C mid-read makes the read fail too (its child
// got the same interrupt), and that failure is the watch ending, not something to report
// or retry.
func TestWatchEndsQuietlyWhenInterrupted(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	runs := 0
	var err error
	errOut := captureStderr(t, func() {
		captureStdout(t, func() {
			err = watchLoop(ctx, &App{Terminal: func() bool { return false }}, "broker status", time.Second,
				func() error { runs++; return errors.New("signal: interrupt") })
		})
	})
	if err != nil || runs != 1 {
		t.Errorf("err = %v after %d run(s), want nil after exactly one", err, runs)
	}
	if strings.Contains(errOut, "trying again") {
		t.Errorf("an interrupted read was reported as a failure to retry: %q", errOut)
	}
}

// TestWatchDrawsTheRefreshAsOneFrame: a refresh's report, its warning and the stdout and
// stderr of the command it runs are collected into one frame and drawn under the header,
// in the order they were written, with nothing reaching stdout or stderr on the side; the
// App's sinks and runner are its own again once the refresh is drawn.
func TestWatchDrawsTheRefreshAsOneFrame(t *testing.T) {
	fake := &runnertest.Fake{Script: runnertest.Seq(
		runnertest.Reply{Stdout: "child stdout\n", Stderr: "child stderr\n"},
	)}
	var slept []time.Duration
	a := &App{Runner: fake, Terminal: func() bool { return true }, Sleep: stopAfter(1, &slept)}
	var err error
	var out string
	errOut := captureStderr(t, func() {
		out = captureStdout(t, func() {
			err = watchLoop(context.Background(), a, "operator status", time.Second, func() error {
				fmt.Fprintln(a.stdout(), "report line")
				a.lineSink()("[warn] a refused read")
				return engine.Run(context.Background(), a.Runner, runner.Cmd{Argv: []string{"kubectl", "describe", "deployment"}})
			})
		})
	})
	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	head := watch.ClearScreen + "Every 1s: solace-util operator status   "
	// The refresh ends with its own summary, counted from the rows it printed (none here).
	body := "Ctrl-C to stop\n\nreport line\n[warn] a refused read\nchild stdout\nchild stderr\n" +
		"--- summary " + strings.Repeat("-", 48) + "\n" +
		"[ ok ] operator status: 0 ok, 0 warn, 0 skip, 0 fail\n"
	if !strings.HasPrefix(out, head) || !strings.HasSuffix(out, body) || strings.Count(out, watch.ClearScreen) != 1 {
		t.Errorf("stdout =\n%q\nwant one frame: the clear and header, then everything the refresh wrote, in order", out)
	}
	for _, leak := range []string{"report line", "a refused read", "child stdout", "child stderr"} {
		if strings.Contains(errOut, leak) {
			t.Errorf("stderr got %q, want it drawn in the frame: %q", leak, errOut)
		}
	}
	if a.frameOut != nil || a.frameLog != nil || a.Runner != runner.Runner(fake) {
		t.Errorf("after the refresh frameOut=%v, frameLog set=%v, runner=%v; want the App's own back",
			a.frameOut, a.frameLog != nil, a.Runner)
	}
}

// TestWatchDrawsNothingForARefreshCutShort: Ctrl-C while a refresh is being collected
// draws nothing of it, not even the header, so the last complete report stays on screen,
// and the watch ends cleanly.
func TestWatchDrawsNothingForARefreshCutShort(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := &App{Terminal: func() bool { return true }}
	var err error
	out := captureStdout(t, func() {
		err = watchLoop(ctx, a, "broker status", time.Second, func() error {
			fmt.Fprintln(a.stdout(), "half a report")
			cancel()
			return nil
		})
	})
	if err != nil || out != "" {
		t.Errorf("err = %v, stdout = %q; want nil and nothing drawn", err, out)
	}
}

// TestWatchNeverRedrawsIntoAPipe: with no seam, canRedraw falls back to watch.CanRedraw,
// which needs stdout to be a terminal, so output going into a pipe -- as a test's captured
// stdout does -- is never sent escape bytes.
func TestWatchNeverRedrawsIntoAPipe(t *testing.T) {
	var redraw bool
	captureStdout(t, func() { redraw = (&App{}).canRedraw() })
	if redraw {
		t.Error("canRedraw() = true with stdout a pipe; escape bytes would land in the pipe")
	}
}

// TestWatchIntervalIsValidated: each bad --interval is a usage error (exit 2) refused before
// anything runs -- the echo runner prints nothing -- including an --interval given without
// --watch, which a script would expect to start a watch it never gets. An --interval above
// 1h is refused too, while 1s and 1h exactly are accepted.
func TestWatchIntervalIsValidated(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"below 1s", []string{"--watch", "--interval", "500ms"}, "below 1s"},
		{"not a duration", []string{"--watch", "--interval", "soon"}, "not a duration"},
		{"above 1h", []string{"--watch", "--interval", "61m"}, "above 1h"},
		{"without --watch", []string{"--interval", "10s"}, "means nothing without --watch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"broker", "status", "--platform", "docker", "--env", writeCtrStandaloneEnv(t)}, tc.args...)
			out, err := runRootWith(t, args, func(a *App) {
				echoRunner(a)
				a.Sleep = func(context.Context, time.Duration) error {
					t.Fatal("a refused --interval must not start a watch")
					return nil
				}
			})
			if err == nil || exitcode.Code(err) != exitcode.Usage || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v (exit %d), want a usage error containing %q", err, exitcode.Code(err), tc.want)
			}
			if out != "" {
				t.Errorf("a refused --interval still ran the report: %q", out)
			}
		})
	}
	for _, edge := range []string{"1s", "1h"} {
		d, err := watchInterval(&App{watch: true, interval: edge})
		if err != nil {
			t.Errorf("--interval %s refused: %v, want it accepted as a bound", edge, err)
		}
		if want, _ := time.ParseDuration(edge); d != want {
			t.Errorf("--interval %s = %s, want %s", edge, d, want)
		}
	}
}

// TestStatusWithoutWatchRunsOnce: the flags change nothing unless --watch is given.
func TestStatusWithoutWatchRunsOnce(t *testing.T) {
	out, err := runRootWith(t, []string{"broker", "status", "--platform", "docker", "--env", writeCtrStandaloneEnv(t)},
		func(a *App) {
			echoRunner(a)
			a.Sleep = func(context.Context, time.Duration) error {
				t.Fatal("status without --watch must not wait for a second run")
				return nil
			}
		})
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if got := strings.Count(out, "+ docker ps"); got != 1 {
		t.Errorf("the report ran %d times, want once", got)
	}
}

// TestOperatorStatusWatches: the operator report watches the same way, its header naming
// --detail when that widens it.
func TestOperatorStatusWatches(t *testing.T) {
	var slept []time.Duration
	out, err := runRootWith(t, append(withEnv("operator", "status", "--detail", "--watch", "--interval", "3s"),
		"--platform", "kubernetes"), func(a *App) {
		echoRunner(a)
		a.Terminal = func() bool { return true }
		a.Sleep = stopAfter(1, &slept)
	})
	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if !strings.Contains(out, "Every 3s: solace-util operator status --detail") {
		t.Errorf("stdout = %q, want the header naming the watched command", out)
	}
	if len(slept) != 1 || slept[0] != 3*time.Second {
		t.Errorf("slept %v, want one wait of 3s", slept)
	}
}
