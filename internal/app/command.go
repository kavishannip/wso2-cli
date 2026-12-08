// Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
//
// WSO2 LLC. licenses this file to you under the Apache License,
// Version 2.0 (the "License"); you may not use this file except
// in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing,
// software distributed under the License is distributed on an
// "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
// KIND, either express or implied.  See the License for the
// specific language governing permissions and limitations
// under the License.

package app

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/wso2/wso2-cli/internal/output"
	"github.com/wso2/wso2-cli/internal/preferences"
	"github.com/wso2/wso2-cli/internal/version"
	"github.com/wso2/wso2-cli/sdk/diag"
	"github.com/wso2/wso2-cli/sdk/problem"
)

// The flags every shell command shares, declared once on the root command.
const (
	contextFlag = "context"
	outputFlag  = "output"
	verboseFlag = "verbose"
)

// helpTemplate preserves the help shape the shell published before Cobra routed
// it. The wording is a user-facing contract, so it is templated rather than
// left to Cobra's default layout. What Cobra supplies is that the command list
// is walked from the real tree, so it cannot omit a command that exists.
//
// The root page's command sections and closing lines are read from annotations
// rather than written here, because its product section depends on what is
// installed: rootHelp fills them in when a help page is rendered, and only
// then, so a command that never shows help still reads no module store.
const helpTemplate = `Usage: {{.UseLine}}
{{if .Long}}
{{.Long}}
{{end}}{{if not .HasParent}}{{with .Annotations.commandSections}}{{.}}{{end}}{{else if .HasAvailableSubCommands}}
Shell commands
{{range .Commands}}{{if or .IsAvailableCommand (eq .Name "help")}}   {{rpad .Name .NamePadding}}   {{.Short}}
{{end}}{{end}}{{end}}{{if .HasAvailableFlags}}
Flags
{{.Flags.FlagUsages}}{{end}}{{if not .HasParent}}{{with .Annotations.productFooter}}
{{.}}{{end}}{{end}}`

// The root annotations the help template reads its command sections and its
// closing lines from.
const (
	commandSectionsAnnotation = "commandSections"
	productFooterAnnotation   = "productFooter"
)

// rootCommand builds the shell's command tree.
//
// Only shell-owned commands are registered. A product namespace is resolved
// from the managed module store instead, so built-in precedence stays a
// property of dispatch order rather than an interaction between Cobra's command
// lookup and a command set discovered at runtime. The store is read for help
// exactly once, when a page that names the installed modules is rendered, and
// never to build the tree.
// renderPage renders one help or usage page through Cobra, naming shell
// commands after the name the shell was invoked as. Cobra writes the page
// itself, so it is captured and renamed as a whole: a help page is all prose.
func (s Shell) renderPage(root *cobra.Command, render func() error) error {
	name := output.NameOf(s.Streams.Out)
	if name == output.SourceName {
		return render()
	}
	var out, errOut bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	defer func() {
		root.SetOut(s.Streams.Out)
		root.SetErr(s.Streams.Err)
	}()
	err := render()
	_, _ = io.WriteString(s.Streams.Out, output.RenameLines(out.String(), name))
	_, _ = io.WriteString(s.Streams.Err, output.RenameLines(errOut.String(), name))
	return err
}

func (s Shell) rootCommand() *cobra.Command {
	root := &cobra.Command{
		Use:  output.NameOf(s.Streams.Out) + " <command> [arguments]",
		Args: cobra.ArbitraryArgs,
		// The shell reports every failure as a typed problem through one exit
		// path, so Cobra must not write errors or usage itself.
		SilenceErrors: true,
		SilenceUsage:  true,
		// A shell flag is accepted on either side of a command name.
		TraverseChildren:      true,
		DisableFlagsInUseLine: true,
		// The shell offers its own suggestions, so that they cover installed
		// product namespaces as well as built-in commands (suggestionFor).
		DisableSuggestions: true,
		// SuggestionsFor is used directly, so the distance Cobra would default
		// during Execute has to be set here.
		SuggestionsMinimumDistance: suggestionDistance,
		PersistentPreRunE:          s.applyShellFlags,
		// Arguments left after the root's own flags are a product namespace and
		// its arguments. Reaching them here is how a shell flag written before
		// the namespace is honored.
		RunE: func(command *cobra.Command, args []string) error {
			if len(args) == 0 {
				return s.help(command.Root())
			}
			// A product namespace honors every shell flag, and its own parser
			// reads them back off the argument list.
			return s.dispatchNamespace(command.Root(), args[0],
				forwardToNamespace(command, args[1:]))
		},
	}
	// Only a flag-parsing failure becomes a usage problem. Cobra reports one
	// through this hook, so wrapping here keeps every other error a command
	// returns — an unwritable stream, a failed lookup — classified as what it
	// is instead of as the user's mistake.
	root.SetFlagErrorFunc(func(command *cobra.Command, err error) error {
		return flagProblem(command, err)
	})
	root.SetHelpTemplate(helpTemplate)
	root.SetUsageTemplate(helpTemplate)
	// The root page's sections are filled in from the installed inventory only
	// when a help page is actually shown. A user who has just installed a
	// module looks at help first, and a page that never mentioned the
	// installation read as the installation having failed. A usage render
	// shares the template, so it fills them in the same way rather than
	// printing a root page with no command sections.
	root.Annotations = map[string]string{}
	fillRootPage := func(command *cobra.Command) {
		if !command.HasParent() {
			command.Annotations[commandSectionsAnnotation], command.Annotations[productFooterAnnotation] =
				s.rootHelp(command)
		}
	}
	renderHelp, renderUsage := root.HelpFunc(), root.UsageFunc()
	root.SetHelpFunc(func(command *cobra.Command, args []string) {
		fillRootPage(command)
		_ = s.renderPage(root, func() error { renderHelp(command, args); return nil })
	})
	root.SetUsageFunc(func(command *cobra.Command) error {
		fillRootPage(command)
		return s.renderPage(root, func() error { return renderUsage(command) })
	})
	root.SetOut(s.Streams.Out)
	root.SetErr(s.Streams.Err)

	// Flag parsing stops at the first argument that is not a flag. Everything
	// after it may be a product namespace and the module's own flags, and those
	// must reach the module verbatim rather than being parsed here. Without
	// this, "choreo --context prod api list --env stage" fails on --env, which is
	// the module's flag and none of the shell's business.
	root.Flags().SetInterspersed(false)

	// --help, --verbose, --output and --no-input are persistent because every
	// command honors them, so an agent never has to know which commands render
	// JSON or which ones could prompt before asking (ADR 0023). A command that
	// renders only prose is wrapped into one JSON document by Run.
	//
	// --context is not. It is declared by each command that can act on one,
	// and here only for the root's own job of dispatching a product namespace.
	// Declaring it persistently would put it in the help of commands that
	// refuse it.
	root.PersistentFlags().BoolP("help", "h", false, "Show help for a command.")
	root.PersistentFlags().Bool(verboseFlag, false, "Write diagnostics about what the shell attempted to stderr.")
	declareOutputFlag(root.PersistentFlags())
	root.PersistentFlags().Bool(noInputFlag, false, "Refuse rather than prompt, open a browser, or wait for a person.")
	declareContextFlag(root.Flags())

	root.AddCommand(s.configCommand(), s.contextCommand(), s.doctorCommand(),
		s.loginCommand(), s.logoutCommand(), s.productCommand(), s.moduleAliasCommand(), s.orgCommand(), s.projectCommand(), s.skillCommand(), s.versionCommand(),
		s.whoamiCommand())

	// Cobra's generated help command describes itself generically. The shell
	// published its own summary for it, and that wording is kept. Its body is
	// replaced too: Cobra's own answers an unrecognized topic with the root
	// page and success, which told a user asking about an installed module —
	// or a typo — that they had asked about nothing in particular. helpTopic
	// answers a product namespace from its declaration and refuses an unknown
	// name the way dispatch does.
	root.InitDefaultHelpCmd()

	// Completion covers product commands as well as built-ins, because every
	// module declares its command tree in its receipt (completion.go). The
	// command is added here rather than by Execute so that dispatch finds it
	// among the shell's own commands. It also sets completion up for the user
	// (completion_setup.go).
	root.InitDefaultCompletionCmd()
	for _, command := range root.Commands() {
		if command.Name() == "completion" {
			s.extendCompletionCommand(command)
		}
		if command.Name() == "help" {
			command.Short = "Show the shell command tree."
			command.Run = nil
			command.RunE = func(command *cobra.Command, args []string) error {
				return s.helpTopic(command, args)
			}
		}
	}
	return root
}

// applyShellFlags refuses an unusable value for a shell-owned flag before any
// command runs, so the refusal is one typed problem rather than one per command,
// and turns on the diagnostic log when the user asked for it.
//
// The log is opened here because this is the first point at which the flags are
// parsed and no command body has run yet: a failure inside the very first thing
// a command does is still explained.
func (s Shell) applyShellFlags(command *cobra.Command, args []string) error {
	// The preferences diagnostic used to be surfaced here, once per
	// invocation. It moved to dispatch, before this and the product-namespace
	// path fork apart (fix round 1, F1): this hook is Cobra's own
	// PersistentPreRunE, which a product namespace never triggers at all, so
	// the diagnostic silently never fired for the ordinary case of a choreo
	// <namespace> command. See dispatch's comment in app.go.
	if err := refuseShellFlagsWrittenEarly(command); err != nil {
		return err
	}
	mode, err := s.shellOutputMode(command)
	if err != nil {
		return err
	}
	if s.invocation != nil && command.HasParent() {
		// The root's own name is the binary as invoked; the record uses one
		// spelling whatever the binary is called.
		s.invocation.commandPath = recordedCommand(strings.Fields(command.CommandPath())[1:]...)
	}
	if flag := shellFlag(command, noInputFlag); s.invocation != nil && flag != nil && flag.Changed {
		s.invocation.noInput, _ = strconv.ParseBool(flag.Value.String())
	}
	// The error is discarded rather than reported: it can only mean the flag is
	// absent or is not a boolean, and both are this file's own mistake to make,
	// not a user's to be told about.
	verbose, _ := command.Flags().GetBool(verboseFlag)
	written := false
	if flag := command.Flags().Lookup(verboseFlag); flag != nil && flag.Changed {
		written = true
		if s.invocation != nil {
			s.invocation.verbose = &verbose
		}
	}
	// The root dispatching a product namespace leaves the decision to
	// dispatchNamespace, where a --verbose written after the namespace is
	// read and can still win. A completion request runs on every Tab and
	// writes nothing to stderr.
	dispatching := !command.HasParent() && len(args) > 0
	if dispatching || isCompletionRequest(command.Name()) {
		return nil
	}
	if diagnosticsAsked(written, verbose) {
		s.enableDiagnostics(command, mode)
	}
	return nil
}

// diagnosticsAsked decides whether diagnostics are on: a --verbose written on
// the line, else CHOREO_DEBUG. The flag wins because it is what the person
// running the command can see and drop.
func diagnosticsAsked(written, verbose bool) bool {
	if written {
		return verbose
	}
	return diag.Requested(os.Getenv(diag.EnvVar))
}

// shellOutputMode reports the rendering this invocation asked for, refusing an
// unusable value before any command runs.
//
// The --output flag wins when given. Otherwise the "output" preference
// (choreo config set output table|json) wins over the built-in default,
// output.ModeTable — configuration is always the new, lowest layer above a
// built-in default, never something that overrides a more specific source.
func (s Shell) shellOutputMode(command *cobra.Command) (output.Mode, error) {
	flag := shellFlag(command, outputFlag)
	if flag != nil && flag.Changed {
		mode, ok := output.ParseMode(flag.Value.String())
		if !ok {
			return "", outputModeProblem(flag.Value.String())
		}
		return mode, nil
	}
	return s.preferredMode(), nil
}

func outputModeProblem(value string) problem.Problem {
	return problem.New(problem.CategoryUsage, "shell.unknown_output_mode",
		fmt.Sprintf("%q is not an output mode", value)).
		WithRecovery("Use --output table or --output json.")
}

// refuseUnknownOutputMode refuses the last --output value on a line that no
// flag parser reads, the way shellOutputMode refuses one that is parsed.
func refuseUnknownOutputMode(args []string) error {
	if separator := slices.Index(args, "--"); separator >= 0 {
		args = args[:separator]
	}
	var (
		value   string
		written bool
	)
	for index, argument := range args {
		switch {
		case (argument == "--"+outputFlag || argument == "-o") && index+1 == len(args):
			return usageProblem(fmt.Errorf("flag needs an argument: %s", argument))
		case argument == "--"+outputFlag || argument == "-o":
			value, written = args[index+1], true
		case attachedOutput(argument):
			value, written = outputFlagValue(argument)
		}
	}
	if _, ok := output.ParseMode(value); written && !ok {
		return outputModeProblem(value)
	}
	return nil
}

// preferredMode is the "output" preference, or output.ModeTable when none is
// usable.
func (s Shell) preferredMode() output.Mode {
	root, err := s.stateRoot()
	if err != nil {
		// Left to the caller: nearly every command resolves its own state root
		// immediately afterward and reports this properly. Defaulting to
		// output.ModeTable here costs nothing, because the command never
		// reaches a point where that default is rendered.
		return output.ModeTable
	}
	document, _ := preferences.Load(root)
	if configured, set := document.Get(preferences.KeyOutputMode); set {
		if mode, ok := output.ParseMode(configured); ok {
			return mode
		}
		// A stored value Set already validates cannot fail to parse here in
		// production; this is only reached by a document edited by hand.
		// Falling back rather than refusing keeps R9's asymmetry: a bad
		// preference must not break every command that reads it.
	}
	return output.ModeTable
}

// enableDiagnostics opens the diagnostic log, once.
//
// Diagnostics go to the stream that carries diagnostics, never to the one that
// carries the result, so --verbose cannot break a caller parsing standard
// output. See docs/adr/0003-shell-owned-output.md.
//
// It is idempotent because there are two doors into it: the root's flag
// parser, which every built-in command inherits --verbose through wherever it
// is written, and the product-namespace path's productVerbose, which parses
// its own arguments by hand because a module's flags must reach it unparsed.
// Either door also opens for CHOREO_DEBUG when no --verbose was written.
func (s Shell) enableDiagnostics(command *cobra.Command, mode output.Mode) {
	if s.log.Enabled() {
		return
	}
	s.log.Enable(s.Streams.Err, mode)
	// The first line every verbose run writes, so that a bug report pasted
	// from a terminal names the shell that produced it. The argument list
	// is deliberately absent: a product command's arguments belong to the
	// module, and a module is free to take a credential as one.
	s.log.Debug("the shell started",
		"command", command.Name(),
		"shell_version", version.Shell(),
		"platform", version.Platform(),
		"output_mode", string(mode))
}

// productVerbose takes --verbose from a product command line and decides
// whether diagnostics are on. The last --verbose on the line wins, after the
// namespace or before it, as pflag decides for a flag written twice.
func (s Shell) productVerbose(args []string) (remaining []string, asked bool, err error) {
	remaining, asked, written, err := takeBoolFlag(args, verboseFlag)
	if err != nil {
		return nil, false, err
	}
	if !written && s.invocation != nil && s.invocation.verbose != nil {
		asked, written = *s.invocation.verbose, true
	}
	return remaining, diagnosticsAsked(written, asked), nil
}

// takeNoInput removes every spelling of --no-input from a product command
// line and reports whether it asked that nothing prompt. It is taken here,
// like --verbose, because a boolean the module never declared cannot be
// stepped over by the command router, which assumes an unknown flag takes a
// value; the shell owns it wherever it is written, and the module is told
// through CHOREO_NO_INPUT instead.
func takeNoInput(args []string) (remaining []string, asked bool, err error) {
	remaining, asked, _, err = takeBoolFlag(args, noInputFlag)
	return remaining, asked, err
}

// productNoInput takes --no-input from a product command line. One written
// there overrides one written before the namespace, the last occurrence
// winning as it does for every flag pflag parses, and the invocation is left
// agreeing with the answer.
func (s Shell) productNoInput(args []string) (remaining []string, asked bool, err error) {
	remaining, asked, written, err := takeBoolFlag(args, noInputFlag)
	if err != nil {
		return nil, false, err
	}
	if !written {
		asked = s.invocation.asksNoInput()
	}
	if s.invocation != nil {
		s.invocation.noInput = asked
	}
	return remaining, asked, nil
}

// takeBoolFlag removes every spelling of a shell-owned boolean flag from an
// argument list and reports whether the list asked for it.
//
// The last occurrence wins, because that is what pflag does with the same
// argument list before a command name. A spelling that means one thing written
// before the command and another written after it would be a worse answer than
// refusing the flag was: the user would be reading a log they had switched off.
//
// "Wherever it is written" ends at the first bare "--", which is the same place
// the shell's claim on --output and --context ends (parseProductArgs). After the
// separator there are no flags at all, only words the module was handed, and a
// scan that read one anyway did two things at once: it deleted an argument the
// module was given — "invoke /path -- --no-input" reached the module as a bare
// "--" — and switched the shell non-interactive on a word that was addressed to
// the module. The separator is left in place and forwarded, as it is by every
// other reader of a product line, because it is the module's own argument too.
func takeBoolFlag(args []string, flag string) (remaining []string, asked, written bool, err error) {
	remaining = make([]string, 0, len(args))
	for index, argument := range args {
		switch {
		case argument == "--":
			return append(remaining, args[index:]...), asked, written, nil
		case argument == "--"+flag:
			asked, written = true, true
		case strings.HasPrefix(argument, "--"+flag+"="):
			value := strings.TrimPrefix(argument, "--"+flag+"=")
			enabled, parseErr := strconv.ParseBool(value)
			if parseErr != nil {
				return nil, false, false, usageProblem(fmt.Errorf("invalid argument %q for %q flag: %w",
					value, "--"+flag, parseErr))
			}
			asked, written = enabled, true
		default:
			remaining = append(remaining, argument)
		}
	}
	return remaining, asked, written, nil
}

// noInputFlag is the spelling of the shell's non-interactive flag.
const noInputFlag = "no-input"

// diagnosticMode reports the rendering the diagnostics must follow.
//
// The arguments are read before the parsed flag because the commands that reach
// here have disabled Cobra's flag parsing: for "choreo logout --output json" the
// root's flag is still at its default while the command's own parser renders
// JSON, and diagnostics interleaved with a machine-readable result have to be
// machine-readable too. An unusable value is left in place rather than refused
// here, so that the parser that owns the flag is the one that explains it.
func (s Shell) diagnosticMode(command *cobra.Command, args []string) (output.Mode, error) {
	if mode, found := argumentOutputMode(args); found {
		return mode, nil
	}
	return s.shellOutputMode(command)
}

// argumentOutputMode reports the rendering an argument list names, in every
// spelling parseProductArgs accepts, and whether it named one at all. The last
// occurrence wins, as it does for every other flag pflag parses.
func argumentOutputMode(args []string) (output.Mode, bool) {
	var (
		mode  output.Mode
		found bool
	)
	for index, argument := range args {
		var value string
		switch {
		case argument == "--"+outputFlag || argument == "-o":
			if index+1 >= len(args) {
				continue
			}
			value = args[index+1]
		case attachedOutput(argument):
			value, _ = outputFlagValue(argument)
		default:
			continue
		}
		if parsed, ok := output.ParseMode(value); ok {
			mode, found = parsed, true
		}
	}
	return mode, found
}

// shellFlag finds a shell-owned flag on the command that is running, or on a
// family it inherits one from, honoring the spelling written before the command
// name.
//
// A shell flag is accepted on either side of a command name, and the root
// parses the ones written before it into its own flag set. So "choreo --output
// json whoami" and "choreo whoami --output json" have to reach the same value
// from two different flag sets. The command's own wins when it was given, and
// the root's stands in when it was not.
//
// The command's declaration remains the whole truth about what it accepts: the
// root's copy is only consulted for a flag the command itself declares. A flag
// written before the name of a command that does not take it is refused by
// refuseShellFlagsWrittenEarly, not silently honored here.
func shellFlag(command *cobra.Command, name string) *pflag.Flag {
	own := command.Flags().Lookup(name)
	if own != nil && own.Changed {
		return own
	}
	if own == nil {
		return nil
	}
	if early := command.Root().Flags().Lookup(name); early != nil && early.Changed {
		return early
	}
	return own
}

// refuseShellFlagsWrittenEarly refuses --context written before the name of a
// command that cannot act on it.
//
// Cobra parses a flag written before the command name into the root's flag set,
// so the command's own parser never sees it and cannot refuse it. Without this,
// "choreo --context prod version" would be accepted and silently ignored, while
// "choreo version --context prod" is refused — the same request answered two ways
// depending on where it was written.
func refuseShellFlagsWrittenEarly(command *cobra.Command) error {
	if command == command.Root() {
		return nil
	}
	early := command.Root().Flags().Lookup(contextFlag)
	if early == nil || !early.Changed || command.Flags().Lookup(contextFlag) != nil {
		return nil
	}
	return unsupportedFlag(command, contextFlag)
}

// declareContextFlag declares --context on a command that acts on a named
// context.
//
// A command that selects no context does not call this, and a user who writes
// --context on one gets Cobra's own refusal, classified by flagProblem. There
// is no allowlist to keep in step with the declaration: the declaration is the
// allowlist.
func declareContextFlag(flags *pflag.FlagSet) {
	flags.String(contextFlag, "", "Use the named context instead of the selected one.")
}

// declareOutputFlag declares --output, which the root declares once for every
// command.
func declareOutputFlag(flags *pflag.FlagSet) {
	flags.StringP(outputFlag, "o", string(output.ModeTable), "Render results as table or json.")
}

// forwardToNamespace re-attaches the shell flags Cobra parsed to the arguments
// bound for a product module, whose own parser reads them back off the list.
//
// The root honors both flags, so unlike the built-ins there is nothing to
// refuse here: what this does is carry a flag written before the namespace
// ("choreo --output json api list") through to the parser that reads one written
// after it.
func forwardToNamespace(command *cobra.Command, args []string) []string {
	forwarded := make([]string, 0, len(args)+4)
	for _, name := range []string{contextFlag, outputFlag} {
		flag := command.Flags().Lookup(name)
		if flag == nil || !flag.Changed {
			continue
		}
		forwarded = append(forwarded, "--"+name, flag.Value.String())
	}
	return append(forwarded, args...)
}

// flagProblem classifies a flag-parsing failure, telling a flag that does not
// exist anywhere from one the shell owns that this command cannot act on.
//
// The distinction is worth keeping and used to be drawn by a hand-maintained
// allowlist. It is drawn here from the command tree instead: a flag the root
// declares is a real shell flag, so naming it on a command that did not declare
// it is a different mistake from a typo, and deserves a different message. The
// command that failed is named, rather than the family it belongs to, because
// naming the family sent the user to a help page for a command they had not
// typed (#147).
func flagProblem(command *cobra.Command, err error) error {
	name, ok := unknownFlagName(command.Root(), err)
	if !ok {
		return usageProblem(err)
	}
	if !ownsShellFlag(command.Root(), name) {
		return usageProblem(err)
	}
	return unsupportedFlag(command, name)
}

// flagProblemWithRecovery classifies as flagProblem does, but points a failure
// that is a plain typo at the command's own usage line. A shell flag the command
// cannot act on keeps flagProblem's recovery, which names the help that lists
// what it does accept.
func flagProblemWithRecovery(command *cobra.Command, err error, recovery string) error {
	if name, ok := unknownFlagName(command.Root(), err); ok && ownsShellFlag(command.Root(), name) {
		return unsupportedFlag(command, name)
	}
	return usageProblemWithRecovery(err, recovery)
}

// unsupportedFlag reports a shell-owned flag named on a command that does not
// declare it, naming the command typed rather than the family it belongs to.
func unsupportedFlag(command *cobra.Command, name string) error {
	path := command.CommandPath()
	return problem.New(problem.CategoryUsage, "shell.unsupported_flag",
		fmt.Sprintf("%s does not take the flag --%s", path, name)).
		WithRecovery(fmt.Sprintf("Run %s --help to see the flags it accepts.", path))
}

// ownsShellFlag reports whether a name is a shell-owned flag at all, which is
// what separates "this command does not take it" from "no such flag".
func ownsShellFlag(root *cobra.Command, name string) bool {
	if root.PersistentFlags().Lookup(name) != nil {
		return true
	}
	return root.Flags().Lookup(name) != nil
}

// unknownFlagName reads the flag name out of Cobra's unknown-flag error.
//
// Cobra reports the failure as text and offers no structured form of it, so the
// name is recovered from the message. A message this does not recognize falls
// back to usageProblem, which reports it verbatim: a worse message, never a
// wrong one.
//
// Both spellings are read, because pflag words them differently and reading
// only the long one meant a flag refused by its shorthand never reached the
// shell's own refusal: the long spelling got shell.unsupported_flag and the
// short one pflag's own "unknown shorthand flag: 'o' in -o", one request with
// two problem codes, the second leaking the parser's vocabulary.
//
// The shorthand is resolved to its name against the root's own flag sets, which
// is also what decides the question: a letter the root declares is a shell flag
// named on a command that did not declare it, and a letter it does not is an
// ordinary typo that keeps pflag's message.
func unknownFlagName(root *cobra.Command, err error) (string, bool) {
	message := err.Error()
	if name, ok := after(message, "unknown flag: --"); ok {
		return cutAt(name, "= "), true
	}
	shorthand, ok := after(message, "unknown shorthand flag: '")
	if !ok {
		return "", false
	}
	shorthand = cutAt(shorthand, "'")
	if shorthand == "" {
		return "", false
	}
	flag := root.PersistentFlags().ShorthandLookup(shorthand)
	if flag == nil {
		flag = root.Flags().ShorthandLookup(shorthand)
	}
	if flag == nil {
		return "", false
	}
	return flag.Name, true
}

// after returns what follows the first occurrence of prefix in message.
func after(message, prefix string) (string, bool) {
	index := strings.Index(message, prefix)
	if index < 0 {
		return "", false
	}
	return message[index+len(prefix):], true
}

// cutAt truncates text at the first byte in cutset, or leaves it whole.
func cutAt(text, cutset string) string {
	if cut := strings.IndexAny(text, cutset); cut >= 0 {
		return text[:cut]
	}
	return text
}

// loginCommand declares its own flags directly, and reads the two the shell
// declares once on the root (--context, --verbose) off the parsed flag set
// rather than a second time here — declaring them again would shadow the
// root's and leave two flags of one name disagreeing about what was asked.
//
// Cobra's allowlist for unknown flags could not have been used to reach this
// for any of the commands that used to disable flag parsing (login, logout,
// module): it does not forward an unknown flag, it discards it together with
// its value, so a command would have run without a flag the user gave and
// without any diagnostic. Declaring the flags directly, as all three now do,
// is what let each one drop DisableFlagParsing instead.
func (s Shell) loginCommand() *cobra.Command {
	var flags loginFlags
	command := &cobra.Command{
		Use:                   "login",
		Short:                 "Log in to the selected context, or create one when an issuer is named.",
		DisableFlagsInUseLine: true,
		Args:                  noArguments(loginUsageRecovery),
		RunE: func(command *cobra.Command, args []string) error {
			// login logs in to a named context, so it declares --context.
			// Its report is prose, carried as a message under --output json;
			// a caller that wants the outcome as data reads choreo whoami.
			if flag := shellFlag(command, contextFlag); flag != nil {
				flags.contextName = flag.Value.String()
			}
			flags.command = command
			return s.login(flags)
		},
	}
	command.Flags().StringVar(&flags.issuer, "url", "",
		"Log in against this issuer, creating the context it authenticates.")
	command.Flags().StringVar(&flags.clientID, "client-id", "",
		"Present this registered OAuth application. Required with --url.")
	command.Flags().BoolVar(&flags.noInput, "no-input", false,
		"Refuse rather than prompt, open a browser, or wait for a human.")
	command.Flags().StringVar(&flags.only, "only", "",
		"Authorize only the named product.")
	command.Flags().BoolVar(&flags.noProducts, "no-products", false,
		"Authorize only the login session, not the products.")
	command.Flags().BoolVar(&flags.device, "device", false,
		"Sign in with a device code. Recorded on a context this login creates.")
	declareContextFlag(command.Flags())
	return command
}

func (s Shell) logoutCommand() *cobra.Command {
	var keepBrowser bool
	command := &cobra.Command{
		Use:                   "logout",
		Short:                 "End the selected context's session.",
		DisableFlagsInUseLine: true,
		Args:                  noArguments(logoutUsageRecovery),
		RunE: func(command *cobra.Command, args []string) error {
			// logout acts on a named context, so it declares --context. It
			// renders a machine-readable result because what the issuer was
			// told about the ended session is not observable any other way.
			mode, err := s.shellOutputMode(command)
			if err != nil {
				return err
			}
			var contextName string
			if flag := shellFlag(command, contextFlag); flag != nil {
				contextName = flag.Value.String()
			}
			return s.logout(logoutFlags{contextName: contextName, mode: mode, keepBrowser: keepBrowser})
		},
	}
	command.Flags().BoolVar(&keepBrowser, "keep-browser-session", false,
		"Leave the identity providers' browser sessions in place; end only the shell's own sessions.")
	declareContextFlag(command.Flags())
	return command
}

func (s Shell) versionCommand() *cobra.Command {
	return &cobra.Command{
		Use:                   "version",
		Short:                 "Show the shell, protocol, and installed product versions.",
		DisableFlagsInUseLine: true,
		// version selects no context, so it takes no --context.
		RunE: func(command *cobra.Command, args []string) error {
			mode, err := s.shellOutputMode(command)
			if err != nil {
				return err
			}
			return s.version(args, mode)
		},
	}
}

// usageProblem wraps a flag-parsing failure as a typed problem.
//
// Cobra and pflag report a parse failure as a plain error with no category and
// no recovery guidance, and the process would exit 1. The shell's exit classes
// are a documented contract, so a parse failure has to arrive as a usage
// problem like any other.
//
// It is reached only from the flag-error hook, so every error it sees is a parse
// failure. An error a command body returns is left alone for the shell's own
// classification.
func usageProblem(err error) error {
	var typed problem.Problem
	if errors.As(err, &typed) {
		return typed
	}
	message := err.Error()
	code := "shell.flag_invalid"
	switch {
	case strings.Contains(message, "needs an argument"):
		code = "shell.flag_needs_value"
	case strings.Contains(message, "unknown flag"), strings.Contains(message, "unknown shorthand flag"):
		code = "shell.unknown_flag"
	}
	return problem.New(problem.CategoryUsage, code, message).
		WithRecovery("Run choreo help to see the shell commands and the flags they accept.")
}

// usageProblemWithRecovery classifies a flag-parsing failure exactly as
// usageProblem does, but points the recovery at the command that failed
// rather than at the generic "choreo help".
//
// A command whose own flag set is worth naming in the recovery — choreo module
// update's --yes, --dry-run, and --no-input, for instance, which a mistyped
// flag most needs reminding of — sets this as its own FlagErrorFunc instead
// of inheriting the root's. It is still reached only from a flag-error hook,
// so, like usageProblem, every error it sees is a parse failure.
func usageProblemWithRecovery(err error, recovery string) error {
	wrapped := usageProblem(err)
	var typed problem.Problem
	if errors.As(wrapped, &typed) {
		return typed.WithRecovery(recovery)
	}
	return wrapped
}

// installedProduct is what a suggestion can offer from one installed product:
// its namespace and the commands its declared tree names directly beneath it.
type installedProduct struct {
	namespace string
	commands  []string
}

// suggestionFor reports the shell commands, installed product namespaces, and
// product commands closest to an unrecognized name, so a typo costs a
// keystroke rather than a search through the documentation.
//
// Cobra suggests only the commands in its tree, and a namespace never enters
// it, so installed namespaces are offered on the same terms beside them: within
// the same distance, or starting with what was typed. A namespace a built-in
// shadows is left out, because dispatch would never reach it.
//
// A product's own command is offered with its namespace in front, for the user
// who typed it without one. One that matches exactly is always offered; one
// that is only close is offered when nothing else is, because every product
// has short command names and a near miss on each of them is noise.
func suggestionFor(root *cobra.Command, name string, installed []installedProduct) string {
	candidates := root.SuggestionsFor(name)
	typed := strings.ToLower(name)
	for _, product := range installed {
		if isShellCommand(root, product.namespace) || slices.Contains(candidates, product.namespace) {
			continue
		}
		if editDistance(typed, product.namespace) <= suggestionDistance || strings.HasPrefix(product.namespace, typed) {
			candidates = append(candidates, product.namespace)
		}
	}
	var exact, near []string
	for _, product := range installed {
		if isShellCommand(root, product.namespace) {
			continue
		}
		for _, command := range product.commands {
			switch distance := editDistance(typed, command); {
			case distance == 0:
				exact = append(exact, product.namespace+" "+command)
			case distance <= suggestionDistance:
				near = append(near, product.namespace+" "+command)
			}
		}
	}
	candidates = append(candidates, exact...)
	if len(candidates) == 0 {
		candidates = near
	}
	if len(candidates) == 0 {
		return ""
	}
	quoted := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		quoted = append(quoted, "choreo "+candidate)
	}
	return fmt.Sprintf("Did you mean %s?", strings.Join(quoted, " or "))
}
