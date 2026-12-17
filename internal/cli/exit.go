package cli

import (
	"github.com/hafio/go-deploy-utility/exitcode"
	"github.com/spf13/cobra"
)

// The exit-status contract (0 worked, 1 could not, 2 the request was wrong, a
// session's own status for `cli` and `shell`) lives in the shared exitcode package,
// which also holds the usage and child-exit markers. This file keeps only what is
// specific to this command tree.
//
// A mistyped TOP-LEVEL command is a usage error like every other: the root is runnable and
// carries an Args validator (rootArgs), so cobra's own unknown-command error, which it
// produces in Find before any hook of ours runs and which exits 1, is never reached. No
// command at all is the same, and so is a bare noun (group): the help goes to stderr and the
// run is a usage error, so no word and no omission looks like success. See
// TestTheRootRefusesAWordThatIsNoCommand and TestExitCodeContract.

// usageArgs wraps a positional-argument validator so its refusal carries the usage
// marker. A nil validator stays nil: cobra then applies its own default, which for the
// commands that own subcommands is no check at all (group's RunE refuses the stray word).
func usageArgs(v cobra.PositionalArgs) cobra.PositionalArgs {
	if v == nil {
		return nil
	}
	return func(cmd *cobra.Command, args []string) error { return exitcode.AsUsage(v(cmd, args)) }
}

// markUsageArgs marks every argument validator in the tree, walking it the way
// applyAliases does rather than wrapping at each declaration. There are fifteen
// declaration sites across four files; a walk cannot be forgotten at a sixteenth,
// and TestEveryArgValidatorIsAUsageError pins that it was not.
func markUsageArgs(c *cobra.Command) {
	c.Args = usageArgs(c.Args)
	for _, sub := range c.Commands() {
		markUsageArgs(sub)
	}
}
