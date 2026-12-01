package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/Madokana127/alkanet/internal/term"
)

func printHelp(cmd *cobra.Command, _ []string) {
	out := cmd.OutOrStdout()
	style := term.DetectOutput(out)
	commandPath := cmd.CommandPath()
	if !cmd.HasParent() {
		fmt.Fprintf(out, "Alkanet (aknt) %s - %s\n\n", Version, cmd.Short)
		fmt.Fprintf(out, "Usage: %s [command] [options]\n", style.Blue(commandPath))
		helpRow(out, 4, "aknt", "Show connected agents and their providers", style.Blue)
	} else {
		description := cmd.Short
		if cmd.Long != "" {
			description = cmd.Long
		}
		fmt.Fprintln(out, description)
		fmt.Fprintf(out, "\nUsage: %s", style.Blue(commandPath))
		if _, args, ok := strings.Cut(cmd.Use, " "); ok {
			fmt.Fprint(out, " "+args)
		} else if cmd.HasAvailableSubCommands() {
			fmt.Fprint(out, " [command]")
		}
		fmt.Fprintln(out, " [options]")
	}

	fmt.Fprintln(out, "\nOptions:")
	printOptions(out, cmd, 4, style)
	helpRow(out, 4, "-h, --help", "Show help for this command", nil)
	if cmd.HasAvailableSubCommands() {
		fmt.Fprintln(out, "\nCommands:")
		printCommands(out, cmd, 4, style)
	}
	if cmd.Example != "" {
		fmt.Fprintln(out, "\nExamples:")
		for _, line := range strings.Split(cmd.Example, "\n") {
			if suffix, ok := strings.CutPrefix(line, commandPath+" "); ok {
				line = style.Blue(commandPath) + " " + suffix
			}
			fmt.Fprintln(out, "    "+line)
		}
	}
}

func printCommands(out io.Writer, cmd *cobra.Command, indent int, style term.Style) {
	for _, child := range cmd.Commands() {
		if child.Hidden || (!child.IsAvailableCommand() && child.Name() != "help") {
			continue
		}
		helpRow(out, indent, child.Name(), child.Short, style.Blue)
		printOptions(out, child, indent+4, style)
		printCommands(out, child, indent+4, style)
	}
}

func printOptions(out io.Writer, cmd *cobra.Command, indent int, style term.Style) {
	cmd.LocalNonPersistentFlags().VisitAll(func(flag *pflag.Flag) {
		if flag.Hidden || flag.Name == "help" {
			return
		}
		label := "--" + flag.Name
		if flag.Shorthand != "" {
			label = "-" + flag.Shorthand + ", " + label
		}
		name, description := pflag.UnquoteUsage(flag)
		if name != "" {
			label += " <" + name + ">"
		}
		if len(flag.Annotations[cobra.BashCompOneRequiredFlag]) > 0 {
			description += " " + style.Orange("(required)")
		} else if flag.DefValue != "" && flag.DefValue != "false" {
			description += " (default: " + flag.DefValue + ")"
		}
		helpRow(out, indent, label, description, nil)
	})
}

func helpRow(out io.Writer, indent int, label, description string, highlight func(string) string) {
	gap := max(34-indent-len(label), 2)
	if highlight != nil {
		label = highlight(label)
	}
	fmt.Fprintf(out, "%s%s%s%s\n", strings.Repeat(" ", indent), label, strings.Repeat(" ", gap), description)
}
