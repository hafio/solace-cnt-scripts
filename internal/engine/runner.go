// Package engine is this tool's wiring over the shared command runner
// (github.com/hafio/go-deploy-utility/runner): the verbose announcer, the holders'
// refusal to carry environment, and the helpers that point a command's streams at this
// process (or at a Redirect's writers). Execution, resolution, quoting and echoing all
// live in the shared module.
package engine

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/hafio/go-deploy-utility/exitcode"
	"github.com/hafio/go-deploy-utility/runner"

	"github.com/hafio/go-deploy-utility/output"
)

// NewExec builds the runner the CLI uses. With verbose, every command is announced to
// w as it runs, through the same shared output Sink the CLI's own progress lines use
// -- so both sides share the one `    :: ` definition instead of
// each spelling it out. Without verbose the runner says nothing: the preamble already
// reported what resolved.
func NewExec(w io.Writer, verbose bool) runner.Exec {
	if !verbose {
		return runner.Exec{}
	}
	sink := output.New(w)
	return runner.Exec{Announce: func(path string, args []string) {
		sink.Step("exec: %s", runner.DisplayQuote(path, args...))
	}}
}

// noEnv is the Runner NoEnv returns. It is a value type so IsEcho can see through it.
type noEnv struct{ runner.Runner }

// NoEnv narrows a Runner to one that refuses a Cmd carrying Env.
//
// Env is how a secret reaches a child without passing through an argv, and exactly ONE
// kind of caller in the tool needs it -- container.Manager, for docker's environment-sourced
// compose secrets and the rootless podman session variables, which it hands to the clients'
// own Env. Every other holder of a runner (k8s.Cluster, both
// transports, the replication mate channel) has no business passing environment to a
// child, so each wraps what it is given in NoEnv and a builder that starts putting a value
// there fails loudly instead of quietly widening what the child inherits.
func NoEnv(r runner.Runner) runner.Runner { return noEnv{r} }

// Unwrap names the Runner n narrows, so the shared module's clients see an Echo through it:
// an answer read under a previewing runner is ErrUnanswered, not an empty answer.
func (n noEnv) Unwrap() runner.Runner { return n.Runner }

// Run refuses a Cmd with Env, naming the program but never the entries: they are secret
// values as often as not.
func (n noEnv) Run(ctx context.Context, c runner.Cmd, stdout, stderr io.Writer) error {
	if err := refuseEnv(c); err != nil {
		return err
	}
	return n.Runner.Run(ctx, c, stdout, stderr)
}

// Attach is Run's counterpart for an attached session.
func (n noEnv) Attach(c runner.Cmd, stdin, stdout, stderr *os.File) (int, error) {
	if err := refuseEnv(c); err != nil {
		return 0, err
	}
	return n.Runner.Attach(c, stdin, stdout, stderr)
}

func refuseEnv(c runner.Cmd) error {
	if err := c.Check(); err != nil {
		return err
	}
	if len(c.Env) > 0 {
		return fmt.Errorf("%s: refusing to pass environment to the child: only the compose deploy may do that, "+
			"so this command must carry its values another way (the entries are not shown, in case they are secrets)",
			c.Argv[0])
	}
	return nil
}

// redirect is the Runner Redirect returns. It is a value type so IsEcho and streams can
// see through it.
type redirect struct {
	runner.Runner
	out, errOut io.Writer
}

// Unwrap names the Runner r redirects, as noEnv.Unwrap does.
func (r redirect) Unwrap() runner.Runner { return r.Runner }

// Redirect makes r's children write what Run and Output (and, through Setup, every client
// of the shared module) would send to this process's stdout and stderr to out and errOut instead. A `--watch` refresh uses it
// to collect a report into the frame it draws in one write, so a command's own output
// and kubectl's complaints land under the header with the rest of the report rather
// than on a screen the next frame clears. A buffer a helper captures into is unaffected.
func Redirect(r runner.Runner, out, errOut io.Writer) runner.Runner {
	return redirect{Runner: r, out: out, errOut: errOut}
}

// unwrap looks through the wrappers this package adds and reports the redirect among
// them, if any.
func unwrap(r runner.Runner) (runner.Runner, *redirect) {
	var d *redirect
	for {
		switch w := r.(type) {
		case noEnv:
			r = w.Runner
		case redirect:
			if d == nil {
				d = &w
			}
			r = w.Runner
		default:
			return r, d
		}
	}
}

// streams is where a child's output goes when no buffer captures it: the Redirect's
// writers, else this process's stdout and stderr.
func streams(r runner.Runner) (io.Writer, io.Writer) {
	if _, d := unwrap(r); d != nil {
		return d.out, d.errOut
	}
	return os.Stdout, os.Stderr
}

// IsEcho reports whether r only echoes (runner.Echo), looking through NoEnv and
// Redirect. Callers use it to skip work that only makes sense against a real engine:
// file writes, host probes, questions a preview cannot answer.
func IsEcho(r runner.Runner) bool {
	inner, _ := unwrap(r)
	_, ok := inner.(runner.Echo)
	return ok
}

// Run executes c with the child's output going to this process's stdout and stderr, or
// a Redirect's writers.
func Run(ctx context.Context, r runner.Runner, c runner.Cmd) error {
	out, errOut := streams(r)
	return r.Run(ctx, c, out, errOut)
}

// Output executes c and returns its captured stdout, with stderr streamed to this
// process's (or a Redirect's). It returns whatever the child managed to write even when
// it failed: a broker CLI or kubectl often says why in that same stream, and the callers
// that scan a transcript need the text more than they need the error alone.
func Output(ctx context.Context, r runner.Runner, c runner.Cmd) ([]byte, error) {
	_, errOut := streams(r)
	return runner.Output(ctx, r, c, errOut)
}

// Setup is the runner.Setup every client of the shared module is built from: r as it is
// (so a NoEnv wrapper keeps refusing environment) and the writers a child's stdout and
// stderr reach, which are this process's own or the ones of a Redirect. Where a command
// streams today, the client streams to the same place, and a `--watch` frame still collects
// the whole report.
func Setup(r runner.Runner) runner.Setup {
	out, errOut := streams(r)
	return runner.Setup{Runner: r, Stdout: out, Stderr: errOut}
}

// Terminal is how an interactive session (`exec -it`, a Solace CLI, a shell) is wired to
// this process's own terminal: input kept open, a pseudo-terminal, and the three files
// handed to the child as they are.
func Terminal() runner.AttachOptions {
	return runner.AttachOptions{Stdin: true, TTY: true, In: os.Stdin, Out: os.Stdout, Err: os.Stderr}
}

// Attached turns what a client's Attach returned into the error the command returns. A
// session that never ran is the error as it is; a non-zero session status is
// exitcode.Exited, which is a plain failure until the CLI marks it with exitcode.ChildExit.
func Attached(program string, res runner.Result, err error) error {
	if err != nil {
		return err
	}
	return exitcode.Exited(program, res.ExitCode)
}
