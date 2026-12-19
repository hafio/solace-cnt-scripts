package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/hafio/go-deploy-utility/output"
	"github.com/spf13/cobra"

	"solace/internal/engine"
)

// closing.go is how a command ends. Every command built through wireExec (leaf, dispatchLeaf
// and the hand-built ones) or wireClosing is wrapped once, so the closing line has one
// definition and each command only DECLARES what kind of ending it has, where it is built:
//
//   - the default, a command that changes something: `[ ok ] deploy podman`, or, on failure,
//     the error wrapped as `deploy podman: <reason>` for main to print as `[fail] ...`;
//   - summarized, a list of checks or a report: the rows were counted into App.tally and the
//     command ends with output.Summary, whose error is the exit status;
//   - selfClosed, a command whose function ends its own report (import-config's verification);
//   - closedIfOut, a command whose stdout is an artifact unless --out sends it to a file;
//   - unclosed, an interactive session or a stream, whose output is the whole of it.
//
// A declined question (engine.ErrDeclined) is none of these: one info line, no closing line,
// exit 0, because nothing was changed.

// closingAnnotation holds the kind of ending; absent is the default, a Result.
const closingAnnotation = "solace_closing"

const (
	closeSummary = "summary"
	closeOwn     = "own"
	closeIfOut   = "if-out"
	closeNone    = "none"
)

func closingKind(c *cobra.Command, kind string) *cobra.Command {
	if c.Annotations == nil {
		c.Annotations = map[string]string{}
	}
	c.Annotations[closingAnnotation] = kind
	return c
}

// summarized declares a list of checks or a report: it ends with output.Summary.
func summarized(c *cobra.Command) *cobra.Command { return closingKind(c, closeSummary) }

// selfClosed declares a command whose function prints its own closing summary.
func selfClosed(c *cobra.Command) *cobra.Command { return closingKind(c, closeOwn) }

// closedIfOut declares a command whose stdout is an artifact unless --out names a file.
func closedIfOut(c *cobra.Command) *cobra.Command { return closingKind(c, closeIfOut) }

// unclosed declares an interactive session or a stream: no closing line.
func unclosed(c *cobra.Command) *cobra.Command { return closingKind(c, closeNone) }

// declined is the error of a question answered no: err when the question could not be
// asked, else engine.ErrDeclined.
func declined(err error) error {
	if err != nil {
		return err
	}
	return engine.ErrDeclined
}

// commandWhat is the command as the closing line names it: its path without the program and
// without the `broker` noun (`deploy`, `configure server-certs`, `operator deploy`).
func commandWhat(cmd *cobra.Command) string {
	path := strings.TrimPrefix(cmd.CommandPath(), cmd.Root().Name()+" ")
	return strings.TrimPrefix(path, "broker ")
}

// wireClosing wraps the command's RunE so it ends as its kind says, and starts the tally
// the entry types count into.
func wireClosing(app *App, c *cobra.Command) *cobra.Command {
	run := c.RunE
	if run == nil {
		return c
	}
	c.RunE = func(cmd *cobra.Command, args []string) error {
		app.tally = &output.Tally{}
		if app.contextErr != nil {
			return app.closeCommand(cmd, app.contextErr)
		}
		return app.closeCommand(cmd, run(cmd, args))
	}
	return c
}

// alreadyReported is an error whose cause is already on the screen as its own [fail] row, so
// the command ends with the bare closing line, `[fail] <what>`, and no second copy of the cause.
type alreadyReported struct{ err error }

func (e alreadyReported) Error() string { return e.err.Error() }
func (e alreadyReported) Unwrap() error { return e.err }

// closeCommand is the one ending of every wrapped command, from its function's error.
func (a *App) closeCommand(cmd *cobra.Command, err error) error {
	if errors.Is(err, engine.ErrDeclined) {
		progress().Info("cancelled; nothing was changed")
		return nil
	}
	kind := cmd.Annotations[closingAnnotation]
	if kind == closeNone {
		return err
	}
	what := commandWhat(cmd)
	if a.Platform != "" {
		what += " " + string(a.Platform)
	}
	if err != nil {
		if output.Printed(err) {
			return err
		}
		var rep alreadyReported
		if errors.As(err, &rep) {
			progress().Fail("%s", what)
			return fmt.Errorf("%w: %w", &output.FailedError{What: what, Failed: 1}, err)
		}
		return fmt.Errorf("%s: %w", what, err)
	}
	switch kind {
	case closeSummary:
		if a.watch {
			return nil // the watch drew a summary in every frame
		}
		return output.New(a.stdout()).Summary(commandWhat(cmd), a.tally)
	case closeOwn:
		return nil
	case closeIfOut:
		if a.out == "" {
			return nil
		}
	}
	progress().Result(what, nil)
	return nil
}
