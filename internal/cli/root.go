package cli

import (
	"fmt"
	"strings"

	"github.com/hafio/go-deploy-utility/exitcode"
	"github.com/spf13/cobra"

	"solace/internal/config"
)

// Execute builds the command tree and runs it. main() calls this.
func Execute() error {
	app := &App{}
	root := newRootCmd(app)
	return root.Execute()
}

// rootArgs refuses a word the root does not own. With the root runnable, cobra no longer
// answers it with its own error (an exit 1); this is the usage error, with the nearest
// command it knows to suggest.
func rootArgs(cmd *cobra.Command, args []string) error {
	if len(args) == 0 {
		return nil
	}
	if cmd.SuggestionsMinimumDistance <= 0 {
		cmd.SuggestionsMinimumDistance = 2 // cobra's own default, which it sets only on its own path
	}
	msg := fmt.Sprintf("unknown command %q for %q", args[0], cmd.CommandPath())
	if near := cmd.SuggestionsFor(args[0]); len(near) > 0 {
		msg += "; did you mean " + strings.Join(near, " or ") + "?"
	}
	return exitcode.Usagef("%s", msg)
}

// usageWithHelp prints cmd's help on stderr and returns the usage error: a run that did
// nothing for want of a command is an error, so stdout stays clean for a script.
func usageWithHelp(cmd *cobra.Command, format string, args ...any) error {
	out := cmd.OutOrStdout()
	cmd.SetOut(cmd.ErrOrStderr())
	defer cmd.SetOut(out)
	_ = cmd.Help()
	return exitcode.Usagef(format, args...)
}

// newHelpCmd is cobra's help command with one change: a topic that is not a command is a
// usage error (exit 2), found by looking the topic up, not by matching cobra's message.
func newHelpCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "help [command]",
		Short: "Help about any command",
		Long: "Help about any command. Run `help` with the words of a command, for example\n" +
			"`help broker deploy`.",
		ValidArgsFunction: func(c *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			var names []string
			cmd, rest, e := c.Root().Find(args)
			if e != nil || cmd == nil || len(rest) > 0 {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}
			for _, sub := range cmd.Commands() {
				if sub.IsAvailableCommand() && strings.HasPrefix(sub.Name(), toComplete) {
					names = append(names, sub.Name()+"\t"+sub.Short)
				}
			}
			return names, cobra.ShellCompDirectiveNoFileComp
		},
		RunE: func(c *cobra.Command, args []string) error {
			cmd, rest, err := c.Root().Find(args)
			if err != nil || cmd == nil || len(rest) > 0 {
				return exitcode.Usagef("%q is not a help topic: run `%s help` to see the commands",
					strings.Join(args, " "), c.Root().Name())
			}
			cmd.InitDefaultHelpFlag()
			return cmd.Help()
		},
	}
}

func newRootCmd(app *App) *cobra.Command {
	root := &cobra.Command{
		Use:   "solace-util",
		Short: "Deploy and operate Solace PubSub+ brokers on Kubernetes, Docker, or Podman",
		Long: "Deploy and operate Solace PubSub+ Event Brokers from one YAML env file, with the\n" +
			"same commands on every platform. Name the thing, then the verb:\n" +
			"\n" +
			"  broker <verb>      the broker this env file describes\n" +
			"  operator <verb>    the cluster-scoped EventBroker Operator (kubernetes only)\n" +
			"  validate           check the whole env file\n" +
			"  examples           write a starting env file\n" +
			"\n" +
			"Every command takes -e/--env <file>; the platform comes from that file, or from\n" +
			"--platform kubernetes|docker|podman when it declares more than one.\n" +
			"\n" +
			"Exit status: 0 worked, 2 bad command line or env file, 1 anything else.",
		SilenceUsage:  true,
		SilenceErrors: true,
		// Runnable, so cobra's own handling of a word that is not a command (which ends in
		// exit 1 before any hook of ours runs) is out of the way: Args refuses it as a usage
		// error, and no command at all is the same, with the help on stderr.
		Args: rootArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return usageWithHelp(cmd, "%s needs a command; the commands are listed above", cmd.CommandPath())
		},
	}
	root.SetHelpCommand(newHelpCmd())
	// newCompletionCmd below replaces the one cobra would add during Execute, which
	// never appeared in the generated reference because that renders this tree
	// without executing it. Disabling cobra's is explicit rather than relying on it
	// standing down for a same-named command of ours.
	root.CompletionOptions.DisableDefaultCmd = true
	// Cobra runs a WINDOWS-ONLY pre-exec hook that decides whether this binary was
	// double-clicked in Explorer, so it can print "this is a command line application"
	// instead of running. Setting the text to "" is cobra's own switch for turning that
	// off, and it belongs off here for two independent reasons.
	//
	// It is wrong for this tool. `solace-util` is driven from a terminal, from scripts
	// and from CI; the message is for a GUI user who has no console, and a tool that
	// refuses to run because of how it was launched is a failure mode nobody here wants.
	//
	// And it is not free. The check walks the OS process table on every single
	// Execute(): `syscall.Getppid` plus a snapshot scan to find the parent. A CPU
	// profile of internal/cli put it at 37% of the whole suite -- 10.6 seconds of a
	// 13.8-second run, and 85% of everything cobra itself did, against 1.8 seconds for
	// the commands under test. Tests pay it once per command they run and a real
	// invocation pays it once, so this is a startup cost for operators too, not just a
	// test-suite one.
	cobra.MousetrapHelpText = ""
	// A flag pflag refuses -- unknown, or a bad value for its type -- is a usage
	// error, not a runtime failure, and must exit 2 like every other one. Cobra
	// resolves this hook through the nearest ancestor that sets it, so setting it
	// on root covers every command in the tree.
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return exitcode.AsUsage(err) })

	root.PersistentFlags().StringVarP(&app.EnvName, "env", "e", config.EnvFileDefault, "env file name, searched in the base dir then <base-dir>/env; a value with a directory is used as-is")
	root.PersistentFlags().StringVar(&app.BaseDir, "base-dir", "", "directory searched for the env file, and holding env/ (default: current directory)")
	root.PersistentFlags().BoolVarP(&app.Verbose, "verbose", "v", false, "announce every external command as it runs; by default the binaries this env file names are resolved and listed once, up front")
	root.PersistentFlags().StringVar(&app.PlatformFlag, "platform", "",
		"platform to drive: kubernetes (kube), docker (dk) or podman (pm). Default: the one the env file declares, "+
			"or a prompt if it declares several")

	// The persistent flags that take a value worth suggesting. An inherited
	// flag is the same *pflag.Flag in every subcommand, and cobra keys completion
	// functions by that pointer, so registering here covers the whole tree.
	registerFlagCompletion(root, "env", completeEnvFiles(app))
	registerFlagCompletion(root, "base-dir", completeDirs)
	registerFlagCompletion(root, "platform", completePlatforms)

	addCommands(root, app)
	root.AddCommand(
		newConvertCmd(app),
		newExamplesCmd(app),
		newCompletionCmd(),
		newVersionCmd(),
	)
	// Last, so it sees the whole tree: the abbreviations are attached by walking it,
	// and the collision check that comes with them can only be complete once every
	// command is in place.
	applyAliases(root)
	// Also last, and for the same reason: markUsageArgs wraps every Args validator in
	// the tree so a refusal from one exits 2 rather than 1. It has to run after every
	// command is attached, and after applyAliases, so nothing added later is missed.
	markUsageArgs(root)
	return root
}
