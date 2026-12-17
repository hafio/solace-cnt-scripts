package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"

	"github.com/hafio/go-deploy-utility/exitcode"
	"github.com/spf13/cobra"

	"solace/internal/broker"
	"solace/internal/config"
	"solace/internal/engine"
)

// followContext is the context a log read runs under. With --follow it is cancelled by
// Ctrl-C, which is how a follow is meant to end; without it nothing cancels it.
func followContext(a *App) (context.Context, context.CancelFunc) {
	if !a.follow {
		return bg(), func() {}
	}
	return signal.NotifyContext(bg(), os.Interrupt)
}

// endedByInterrupt turns the error of a follow that Ctrl-C ended into success (exit 0): the
// read stopped because the operator stopped it. Any other error stays.
func endedByInterrupt(ctx context.Context, err error) error {
	if err != nil && ctx.Err() != nil {
		return nil
	}
	return err
}

// emit writes rendered bytes to stdout. Used by `gen` and `--gen` paths so the
// artifact is the command's only stdout (progress/warnings go to stderr).
func emit(b []byte) error {
	_, err := os.Stdout.Write(b)
	return err
}

// renderAnnotation marks a command that ONLY renders -- it never executes an
// external command, whatever flags it is given. `gen` is the whole set today. It
// exists so willExecute can tell the announcements and the podman account check that
// there is nothing to run.
const renderAnnotation = "solace_render_only"

// renderOnly tags a command as never executing, and returns it so registration can
// wrap inline: renderOnly(genCapable(...)).
func renderOnly(c *cobra.Command) *cobra.Command {
	if c.Annotations == nil {
		c.Annotations = map[string]string{}
	}
	c.Annotations[renderAnnotation] = "true"
	return c
}

// fullEnvAnnotation marks the commands that read the whole env file -- validate,
// deploy and generate, on the broker, the operator and the top level -- and so load it
// with config.Load, the full check. Every other command loads it with config.LoadLight,
// which needs only the keys that command uses (app.load).
const fullEnvAnnotation = "solace_full_env"

// fullEnv tags a command as reading the whole env file, and returns it so registration
// can wrap inline the way renderOnly does.
func fullEnv(c *cobra.Command) *cobra.Command {
	if c.Annotations == nil {
		c.Annotations = map[string]string{}
	}
	c.Annotations[fullEnvAnnotation] = "true"
	return c
}

// needsFullEnv reports whether cmd reads the whole env file (fullEnv). A nil command is
// the full check, the stricter of the two.
func needsFullEnv(cmd *cobra.Command) bool {
	return cmd == nil || cmd.Annotations[fullEnvAnnotation] == "true"
}

// underBroker reports whether cmd sits in the `broker` group, whose commands all act on
// the broker the env file names.
func underBroker(cmd *cobra.Command) bool {
	for c := cmd; c != nil; c = c.Parent() {
		if c.Name() == "broker" {
			return true
		}
	}
	return false
}

// withLong attaches extended help to a command built by leaf or dispatchLeaf,
// which take a Short and nothing else. It returns the command so registration can
// wrap inline the way onlyOn and renderOnly do -- onlyOn(withLong(leaf(...), x), ...)
// -- rather than forcing a named variable and a separate assignment for every
// command that has something more to say than its one-line Short.
//
// A Long is a BRIEF summary -- one to four lines -- of what the command does and how
// to invoke it. Mechanics, constraints and history belong in docs/operations.md, not
// in help; a destructive command carries exactly one sentence saying what it
// destroys. The generator skips a Long equal to the Short (commanddoc_test.go), so a
// Long that would only restate the Short is not written at all.
func withLong(c *cobra.Command, long string) *cobra.Command {
	c.Long = long
	return c
}

// willExecute reports whether this invocation can reach an external command. Only
// the render-only commands cannot: they build an artifact from the env file and
// print it, touching nothing.
func (a *App) willExecute(cmd *cobra.Command) bool {
	return cmd.Annotations[renderAnnotation] != "true"
}

// opFunc is a leaf handler that needs only the app context.
type opFunc func(*App) error

// roleOpFunc is a leaf handler parameterized by a broker node role (p|b|m).
type roleOpFunc func(*App, config.Role) error

// leaf builds a no-arg subcommand that dispatches straight to fn. It takes no
// arguments, so NoFileCompletions is what it should offer -- cobra's default is
// to fall back to filenames, which would be wrong for every command built here.
func leaf(app *App, use, short string, fn opFunc) *cobra.Command {
	return wireExec(app, &cobra.Command{
		Use:               use,
		Short:             short,
		Args:              cobra.NoArgs,
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE:              func(*cobra.Command, []string) error { return fn(app) },
	})
}

// resolveScriptPath is the one rule for the file operand of `broker perform cli-script`
// and `shell-script` (verb is the leaf name), on every platform: the operand is a NAME,
// the file lives in broker.cliScriptsDir, and nothing else is consulted -- not the
// working directory, not a path the operator typed.
//
// Both used to be accepted, so `x.cli` meant the folder's file and `./x.cli` the working
// directory's -- one script, two spellings, two different files -- and a name the folder
// lacked surfaced as an opaque kubectl/docker/podman cp failure. Now a path of any shape
// is refused, even one into the folder or a subfolder of it: the in-broker name is the
// base name, so `a/x.cli` and `x.cli` would land on the same file. config.Load has made
// the folder absolute against the env file's directory, so the join does not depend on
// the working directory and the error names the exact path it looked at; an empty
// folder (a Config that never went through Load) is refused rather than letting the join
// fall back to the working directory.
//
// Every refusal is a usage error (exit 2): the operator chose the name, and running the
// same command line again cannot fix it. The checks run here, before anything connects,
// and not in broker.Ops or a Transport, whose tests hand them paths that were never
// created. The file found is announced, since which file runs is the whole question.
func resolveScriptPath(a *App, file, verb string) (string, error) {
	who := "broker perform " + verb
	dir := a.Cfg.Broker.CLIScriptsDir
	if dir == "" {
		return "", exitcode.Usagef("%s: broker.cliScriptsDir is empty, and scripts are read from nowhere else", who)
	}
	if file == "" {
		return "", exitcode.Usagef("%s: a script file name is required -- it is read from broker.cliScriptsDir (%s)", who, dir)
	}
	if config.HasPathSeparator(file) {
		return "", exitcode.Usagef("%s runs scripts from broker.cliScriptsDir (%s) only: give the script's file name, "+
			"not a path (got %q) -- the current directory is never searched", who, dir, file)
	}
	p := filepath.Join(dir, file)
	fi, err := os.Stat(p)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if _, derr := os.Stat(dir); errors.Is(derr, os.ErrNotExist) {
			return "", exitcode.Usagef("%s: broker.cliScriptsDir (%s) does not exist -- create it and put %q there: %w",
				who, dir, file, err)
		}
		return "", exitcode.Usagef("%s: %q is not in broker.cliScriptsDir (%s) -- put it there, or point "+
			"broker.cliScriptsDir at the folder that holds it: %w", who, file, dir, err)
	case err != nil:
		return "", exitcode.Usagef("%s: cannot use %q from broker.cliScriptsDir: %w", who, file, err)
	case !fi.Mode().IsRegular():
		return "", exitcode.Usagef("%s: %s is not a regular file", who, p)
	}
	if err := broker.ValidScriptName(strings.TrimSuffix(verb, "-script"), file); err != nil {
		return "", exitcode.Usagef("%s: %w", who, err)
	}
	step("script: %s", p)
	return p, nil
}

// emitOrWrite sends body to stdout, or to app.out when --out named a file.
//
// The overwrite question is asked the same way every destructive question in this tree is
// asked (confirmAction): an exact prompt when there is a terminal, yes under --no-prompt,
// and an error that names the flag when there is neither. `what` describes the artifact
// for the confirmation line, since "overwrite x.yaml?" is more useful when it says what is
// about to be written over it.
func emitOrWrite(a *App, body []byte, what string) error {
	if a.out == "" {
		return emit(body)
	}
	if fi, err := os.Lstat(a.out); err == nil {
		// A symlink is refused, not followed: the artifact carries secrets, and writing
		// through a link an operator did not notice puts them wherever it points.
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing to write %q: it is a symbolic link; name the real file", a.out)
		}
		ok, err := confirmAction(a, "Overwrite", "overwrite", fmt.Sprintf("%s with the %s", a.out, what))
		if err != nil {
			return err
		}
		if !ok {
			return engine.ErrDeclined
		}
	}
	// Written to a fresh 0600 file beside the target and RENAMED over it, rather than
	// opened and truncated in place. Three things that buys, all of which the plain
	// write got wrong:
	//
	// The mode is right before the first byte exists -- os.WriteFile honours its
	// permission only when it CREATES the file, so an overwrite left the artifact at
	// whatever mode was already there (0644 under a default umask) while the admin
	// password, pre-shared key and TLS private key were being written into it.
	//
	// A symlink at the target is REPLACED, not followed. The Lstat above refuses one it
	// can see, but a confirmation prompt sits between that check and the write, which is
	// an arbitrary amount of time for the path to become a link; rename overwrites the
	// link itself, so the window cannot be used.
	//
	// And a failed write leaves the previous file intact instead of a truncated one.
	tmp, err := os.CreateTemp(filepath.Dir(a.out), ".solace-*.tmp")
	if err != nil {
		return fmt.Errorf("write %q: %w", a.out, err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op once the rename below has succeeded
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("restrict %q to owner-only: %w", a.out, err)
	}
	if _, err := tmp.Write(body); err != nil {
		tmp.Close()
		return fmt.Errorf("write %q: %w", a.out, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write %q: %w", a.out, err)
	}
	if err := os.Rename(tmpName, a.out); err != nil {
		return fmt.Errorf("write %q: %w", a.out, err)
	}
	step("wrote the %s to %s", what, a.out)
	return nil
}
