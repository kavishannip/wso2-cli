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
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/wso2/wso2-cli/internal/catalog"
	"github.com/wso2/wso2-cli/internal/install"
	"github.com/wso2/wso2-cli/internal/output"
	"github.com/wso2/wso2-cli/sdk/problem"
)

// catalogTimeout bounds one install. It covers the whole operation rather than
// one request, so a stalled origin cannot hold a command open indefinitely.
const catalogTimeout = 10 * time.Minute

// The way back from each subcommand's usage refusals.
const (
	moduleListUsage = "Run choreo product list."

	moduleInstallMissing = "Run choreo product list to see the products, " +
		"then choreo product install <product> [--channel <channel>]."
	moduleRemoveMissing = "Run choreo product list to see the installed products, " +
		"then choreo product remove <product> [--yes] [--dry-run]."
	moduleUpdateMissing = "Run choreo product list to see the installed products, " +
		"then choreo product update <product>, or choreo product update --all."
	moduleInstallUsage = "Run choreo product install <product> [--channel <channel>], " +
		"or choreo product install <product>@<version> to pin an exact version."
	moduleRemoveUsage = "Run choreo product remove <product> [--yes] [--dry-run] [--no-input]."
	moduleUpdateUsage = "Run choreo product update <product> [--yes] [--dry-run] [--no-input], " +
		"or choreo product update --all [--yes] [--dry-run] [--no-input]."
)

const moduleRecovery = "Run choreo product list to see what is installed and what can be, " +
	"choreo product install <product> to install one, choreo product update --all to update what is " +
	"installed, or choreo product remove <product> to take one off this machine."

// moduleCommand builds the choreo product tree.
//
// Every subcommand below declares its own flags directly (#89): available,
// install, list, remove, and update all had DisableFlagParsing and hand-scanned
// their own argument list until now. install's --channel and update's --all
// were the two spellings a user could get wrong with no recovery guidance
// beyond a hand-written switch's own message; the rest (--yes, --dry-run,
// --no-input) scanned the same list but never had a spelling problem, since a
// bare boolean flag has only one to get right. Declaring all of them together
// is what retires the loops rather than leaving a mix of declared and scanned
// flags in the same command bodies.
func (s Shell) productCommand() *cobra.Command {
	command := &cobra.Command{
		Use:                   "product <subcommand>",
		Short:                 "Install, list, and update the Choreo product CLIs from the catalog.",
		Long:                  moduleRecovery,
		DisableFlagsInUseLine: true,
		// A RunE is declared for the reason org's and identity's are: Cobra
		// validates a non-leaf command's arguments only when it is Runnable,
		// so leaving this nil would print help and exit 0 for a mistyped
		// subcommand. Never cobra.NoArgs or cobra.ExactArgs here — both bypass
		// the flag-error hook and exit 70 instead of 64.
		//
		// A bare choreo product is the other arm, and is deliberately not a
		// refusal. See helpForBareFamily.
		RunE: func(command *cobra.Command, args []string) error {
			if len(args) == 0 {
				return helpForBareFamily(command)
			}
			return problem.New(problem.CategoryUsage, "shell.unknown_command",
				fmt.Sprintf("%q is not a choreo product subcommand", args[0])).
				WithRecovery(moduleRecovery)
		},
	}
	// The family takes no --context: an install or an update names its target
	// as an argument. Under --output json, list renders a document of its own
	// and the others' prose is carried as a message (ADR 0023).
	command.AddCommand(s.moduleAvailableCommand(), s.moduleInstallCommand(), s.moduleListCommand(),
		s.moduleRemoveCommand(), s.moduleUpdateCommand())
	return command
}

// moduleAvailableCommand keeps choreo product available working as the deprecated
// spelling of choreo product list, which ADR 0015 merged it into.
//
// It is hidden, so help teaches only the one word, and it says so on the
// diagnostic stream for the reason moduleAliasCommand does: an alias that works
// silently teaches nobody the new word. The notice repeats the path as typed,
// so under choreo module it does not correct a spelling the user never wrote. Its
// refusals name choreo product list, since that is the command a corrected
// invocation should run.
func (s Shell) moduleAvailableCommand() *cobra.Command {
	command := s.moduleListCommand()
	command.Use = "available"
	command.Short = "Deprecated spelling of choreo product list."
	command.Hidden = true
	command.RunE = func(command *cobra.Command, args []string) error {
		_, _ = fmt.Fprintf(s.Streams.Err,
			"%s is now choreo product list; run choreo product list instead.\n", command.CommandPath())
		mode, err := s.shellOutputMode(command)
		if err != nil {
			return err
		}
		return s.moduleList(mode)
	}
	return command
}

func (s Shell) moduleListCommand() *cobra.Command {
	command := &cobra.Command{
		Use:   "list",
		Short: "List every product: the installed version, and the update or install available.",
		Args:  noArguments(moduleListUsage),
		RunE: func(command *cobra.Command, args []string) error {
			mode, err := s.shellOutputMode(command)
			if err != nil {
				return err
			}
			return s.moduleList(mode)
		},
	}
	// Every module subcommand recovers with its own usage line, so a mistyped
	// flag here names this command rather than the shell's general help.
	command.SetFlagErrorFunc(func(command *cobra.Command, err error) error {
		return flagProblemWithRecovery(command, err, moduleListUsage)
	})
	return command
}

func (s Shell) moduleInstallCommand() *cobra.Command {
	var channel string
	command := &cobra.Command{
		Use:   "install <product>[@<version>]",
		Short: "Install one product from the catalog.",
		// The @<version> form is accepted, acted on, and until now appeared
		// nowhere in this command's help: a user could create a pin without
		// being told the syntax exists, let alone how to undo it (F7).
		Long: "Install one product module from the catalog.\n\n" +
			"Without a version, the newest version on the chosen release channel that this " +
			"shell can launch is installed. Naming the product as <product>@<version> installs " +
			"that exact version and pins it: choreo product update passes a pinned module over " +
			"until a plain choreo product install <product> clears the pin.",
		Args: exactlyOneArgument("a product to install", moduleInstallMissing, moduleInstallUsage),
		RunE: func(command *cobra.Command, args []string) error {
			// The module may be named as "<module>@<version>" to pin an exact
			// version; Cut on an absent "@" leaves version empty, which is
			// catalog.Policy's zero value for "no pin".
			namespace, version, _ := strings.Cut(args[0], "@")
			policy := catalog.Policy{Channel: channel, Version: version}
			if policy.Channel != "" && policy.Version != "" {
				return problem.New(problem.CategoryUsage, "shell.conflicting_arguments",
					"a pinned version and a channel cannot both be given").
					WithRecovery("Pin a version, or choose a channel, but not both.")
			}
			return s.moduleInstall(namespace, policy)
		},
	}
	command.Flags().StringVar(&channel, "channel", "",
		"Install the newest version on this release channel, instead of the default.")
	// A tailored FlagErrorFunc, not the root's inherited one: a missing
	// --channel value or an unknown flag on this command should point back at
	// this command's own usage rather than at the generic "choreo help".
	command.SetFlagErrorFunc(func(command *cobra.Command, err error) error {
		return flagProblemWithRecovery(command, err, moduleInstallUsage)
	})
	return command
}

func (s Shell) moduleRemoveCommand() *cobra.Command {
	var opts removeOptions
	command := &cobra.Command{
		Use:   "remove <product>",
		Short: "Take one installed product off this machine.",
		Args:  exactlyOneArgument("the product to remove", moduleRemoveMissing, moduleRemoveUsage),
		RunE: func(command *cobra.Command, args []string) error {
			opts.namespace = args[0]
			return s.moduleRemove(opts)
		},
	}
	command.Flags().BoolVar(&opts.yes, "yes", false, "Remove without asking for confirmation.")
	command.Flags().BoolVar(&opts.dryRun, "dry-run", false, "Show what would be removed without removing it.")
	command.Flags().BoolVar(&opts.noInput, "no-input", false, "Refuse rather than prompt for confirmation.")
	command.SetFlagErrorFunc(func(command *cobra.Command, err error) error {
		return flagProblemWithRecovery(command, err, moduleRemoveUsage)
	})
	return command
}

func (s Shell) moduleUpdateCommand() *cobra.Command {
	var opts updateOptions
	var all bool
	command := &cobra.Command{
		Use:   "update (<product> | --all)",
		Short: "Bring installed products to the newest version their channel publishes.",
		// Not exactlyOneArgument or noArguments: this command takes zero or one
		// product name, and which count is valid depends on --all, so the
		// combination is checked in RunE once both are parsed.
		Args: cobra.ArbitraryArgs,
		RunE: func(command *cobra.Command, args []string) error {
			opts.namespaces = args
			if all && len(opts.namespaces) > 0 {
				// The problem code here is load-bearing: it is the same
				// "naming a module together with --all is ambiguous" refusal
				// this command has always given, now reached by a declared
				// flag instead of a hand-written scan, and an automation
				// contract keyed on this code must not see it change.
				return problem.New(problem.CategoryUsage, "shell.conflicting_arguments",
					"--all updates every installed product, so naming one as well is ambiguous").
					WithRecovery("Run choreo product update <product>, or choreo product update --all.")
			}
			if !all && len(opts.namespaces) == 0 {
				return problem.New(problem.CategoryUsage, "shell.missing_argument",
					"choreo product update needs a product, or --all").
					WithRecovery(moduleUpdateMissing)
			}
			if len(opts.namespaces) > 1 {
				return problem.New(problem.CategoryUsage, "shell.unexpected_argument",
					fmt.Sprintf("%s takes one argument, got %d", command.CommandPath(), len(opts.namespaces))).
					WithRecovery("Run choreo product update <product>, or choreo product update --all.")
			}
			return s.moduleUpdate(opts)
		},
	}
	command.Flags().BoolVar(&all, "all", false, "Update every installed product that is not pinned.")
	command.Flags().BoolVar(&opts.yes, "yes", false, "Update without asking for confirmation.")
	command.Flags().BoolVar(&opts.dryRun, "dry-run", false, "Show what would be updated without updating it.")
	command.Flags().BoolVar(&opts.noInput, "no-input", false, "Refuse rather than prompt for confirmation.")
	command.SetFlagErrorFunc(func(command *cobra.Command, err error) error {
		return flagProblemWithRecovery(command, err, moduleUpdateUsage)
	})
	return command
}

// moduleRemove takes one installed module off this machine.
//
// Exactly one namespace is named. Removing several at once would have to decide
// what a run that failed halfway had done, and a user removing one module at a
// time never has to ask.
//
// What is removed is the module: its versions, its receipts, its active-version
// pointer, and its version policy. What is not removed is everything else. A
// user who removes a module has said nothing about their identity, so the
// credential store and the configuration are left exactly as they were — this
// is not a logout.
//
// #112 §7: this used to remove on sight, with no confirmation, no --yes, and
// no --dry-run. The store is asked whether the namespace is installed before
// anything else runs, deliberately in that order: confirming the removal of
// something that turns out not to be there would ask the wrong question, and
// a typo would look, for one prompt, like a real module about to be deleted.
func (s Shell) moduleRemove(opts removeOptions) error {
	if opts.yes && opts.dryRun {
		return conflictingConfirmationFlags("choreo product remove")
	}

	store, err := s.store()
	if err != nil {
		return err
	}
	installed, err := store.Installed(opts.namespace)
	if err != nil {
		return err
	}
	if !installed {
		return notInstalledProblem(opts.namespace)
	}

	if opts.dryRun {
		_, err := fmt.Fprintf(s.Streams.Out,
			"Would remove the %s module. Nothing was removed.\n", opts.namespace)
		return err
	}

	if !opts.yes {
		if may, reason := s.mayPrompt(opts.noInput); !may {
			return nonInteractiveConfirmation(
				fmt.Sprintf("removing the %s module", opts.namespace), reason)
		}
		confirmed, err := s.confirm(fmt.Sprintf(
			"Remove the %s product? This deletes it from this machine and cannot be undone.",
			opts.namespace))
		if err != nil {
			return err
		}
		if !confirmed {
			_, err := fmt.Fprintf(s.Streams.Out,
				"Removal cancelled; the %s product is unchanged.\n", opts.namespace)
			return err
		}
	}

	removed, err := store.Remove(opts.namespace)
	if err != nil {
		return err
	}
	if !removed {
		// The check above found it installed; this is the race of another
		// process (or another run of this one) removing it in between, not a
		// second, different kind of failure. Reported the same way as the
		// check, because from the user's side it is the same fact.
		return notInstalledProblem(opts.namespace)
	}

	_, err = fmt.Fprintf(s.Streams.Out, "Removed the %s product.\n", opts.namespace)
	return err
}

// notInstalledProblem reports that a named namespace has nothing installed.
// Reporting success here would tell a user their module is gone when what is
// installed is something else under the name they meant.
func notInstalledProblem(namespace string) problem.Problem {
	return problem.New(problem.CategoryNotFound, "shell.module_not_installed",
		fmt.Sprintf("no %s module is installed", namespace)).
		WithRecovery("Run choreo product list to see what is installed.")
}

// removeOptions is choreo product remove's parsed arguments.
type removeOptions struct {
	namespace string
	yes       bool
	dryRun    bool
	noInput   bool
}

// conflictingConfirmationFlags refuses --yes and --dry-run together: one
// skips the confirmation and acts, the other skips acting entirely, and a
// command asked to do both at once has been given no coherent instruction.
func conflictingConfirmationFlags(command string) problem.Problem {
	return problem.New(problem.CategoryUsage, "shell.conflicting_arguments",
		fmt.Sprintf("%s cannot take both --yes and --dry-run", command)).
		WithRecovery("Pass --yes to act without a prompt, or --dry-run to preview without acting, but not both.")
}

// nonInteractiveConfirmation reports that a destructive action needed
// confirmation and mayPrompt refused it, naming which control fired: subject
// is what needed confirming, and reason is mayPrompt's own wording for why it
// would not ask.
//
// The recovery is chosen from that same reason rather than fixed, because
// only one of the three ways out is true at a time. mayPrompt consults
// --no-input and CHOREO_NO_INPUT before it looks at the terminal, so in CI —
// where a non-interactive control is usually set deliberately — a recovery
// saying "run this where standard input is a terminal" advises a change that
// would not alter the outcome. A refusal that already knows which control
// fired has no excuse for naming a different one.
//
// This carries CategoryUsage and shell.non_interactive where login.go's gate
// on the same shared predicate carries CategoryAuthPolicy and
// auth.non_interactive. The predicate is shared so the two cannot disagree
// about whether anything may be asked; the reports differ because the
// refusals are not the same refusal. Login's says access could not be
// acquired and its documented exit class 77 tells a script to go and
// authenticate; this one says the invocation was incomplete, and its exit
// class 64 tells the same script to add --yes. One code for both would have
// to lie about one of them.
func nonInteractiveConfirmation(subject, reason string) problem.Problem {
	recovery := "Pass --yes to proceed without a prompt, or run this where standard input is a terminal."
	switch reason {
	case reasonNoInputFlag:
		recovery = "Pass --yes to proceed without a prompt, or drop --no-input to be asked."
	case reasonNoInputEnv:
		recovery = "Pass --yes to proceed without a prompt, or unset " + NoInputEnvVar + " to be asked."
	}
	return problem.New(problem.CategoryUsage, "shell.non_interactive",
		fmt.Sprintf("%s needs to be confirmed, and %s", subject, reason)).
		WithRecovery(recovery)
}

// moduleInstall installs one product module from the catalog.
//
// The module may be named as "<module>@<version>" to install an exact version,
// which is what a pipeline pins so its behaviour does not depend on what is
// newest that day. Without a pin, the newest version on the chosen channel that
// this shell can launch on this platform is installed. moduleInstallCommand's
// RunE has already split the "@" and refused a pin given together with
// --channel, so policy arrives here as exactly what this install acts under.
func (s Shell) moduleInstall(namespace string, policy catalog.Policy) error {
	installer, err := s.installer()
	if err != nil {
		return err
	}
	// A failed install turns on which catalog was asked, and the origin is read
	// from an environment variable, so a user pointed at the wrong one has no
	// other way to see it. The policy is logged beside it because "no version
	// matched" means nothing without the constraint that failed to match.
	s.log.Debug("installing a module from the catalog",
		"namespace", namespace,
		"catalog_origin", installer.Client.Origin,
		"channel", policy.Channel,
		"pinned_version", policy.Version)

	ctx, cancel := context.WithTimeout(context.Background(), catalogTimeout)
	defer cancel()
	installed, err := installer.Run(ctx, install.Request{Namespace: namespace, Policy: policy})
	if err != nil {
		return err
	}
	s.log.Debug("the module was installed",
		"namespace", installed.Namespace,
		"selected_version", installed.Version,
		"platform", installed.Platform.String())

	if _, err := fmt.Fprintf(s.Streams.Out,
		"Installed %s v%s for %s.\nThe artifact was checked against the digest the catalog publishes. "+
			"Artifacts are integrity-checked, not signed.\n",
		installed.Namespace, installed.Version, installed.Platform); err != nil {
		return err
	}
	// A pin is created and cleared as a side effect of how the module was
	// named, so both are reported here rather than discovered later when an
	// update run passes the module over — and the report names the way out,
	// because a plain install being the way to clear a pin is written nowhere
	// a user would otherwise look (F7).
	switch {
	case installed.PinnedVersion != "":
		_, err = fmt.Fprintf(s.Streams.Out,
			"Pinned %s to v%s. It will not be updated until the pin is cleared; "+
				"run choreo product install %s to clear it.\n",
			installed.Namespace, installed.PinnedVersion, installed.Namespace)
	case installed.ClearedPinnedVersion != "":
		_, err = fmt.Fprintf(s.Streams.Out,
			"The pin to v%s was cleared; %s follows its release channel again "+
				"and choreo product update can move it.\n",
			installed.ClearedPinnedVersion, installed.Namespace)
	}
	return err
}

// installer builds the installer this invocation uses: one store, one catalog
// origin, and this shell's own identity.
func (s Shell) installer() (install.Installer, error) {
	store, err := s.store()
	if err != nil {
		return install.Installer{}, err
	}
	identity, err := s.identity()
	if err != nil {
		return install.Installer{}, err
	}
	root, err := s.stateRoot()
	if err != nil {
		return install.Installer{}, err
	}
	return install.Installer{
		Store: store,
		Client: catalog.Client{
			Origin: catalog.Origin(root),
			// The client is told where its origin came from and given the
			// diagnostic log so a failure to reach the origin can name the
			// actual fix (choreo config, when a preference chose it) and keep
			// the raw transport error under --verbose. See
			// catalog.Client.originUnreachable.
			OriginConfigured: catalog.OriginConfigured(root),
			HTTP:             &http.Client{},
			Log:              s.log,
		},
		Shell: identity,
		// The archive's size is known before Download starts (it comes from
		// the catalog entry, not a response header), so the factory only
		// needs the namespace being downloaded (for the rendered label, so
		// an update moving several modules draws which one) and that size;
		// which of the three renderings comes back is decided by
		// output.NewProgress from s.Streams.Err and whether --verbose has
		// turned s.log on.
		Progress: func(namespace string, total int64) output.Progress {
			return output.NewProgress(s.Streams.Err, s.log, namespace, total, output.SystemClock{})
		},
	}, nil
}

// moduleList names every product the catalog publishes or this machine has
// installed: the installed version or none, the channel each follows, and the
// update available on it. ADR 0015 merged choreo product available into this
// table, so a product that is not installed is a row saying what installing it
// would take.
//
// The whole report costs one request whatever is installed, because the index
// carries the latest version per channel and no version history is fetched: a
// listing selects nothing, and selecting is what a history is for.
func (s Shell) moduleList(mode output.Mode) error {
	installer, err := s.installer()
	if err != nil {
		return err
	}
	// The update column is an answer about a catalog, so it is unreadable
	// without the one that answered — and this command reaches the network for
	// the same origin an install would.
	s.log.Debug("listing products against the catalog",
		"catalog_origin", installer.Client.Origin)
	ctx, cancel := context.WithTimeout(context.Background(), catalogTimeout)
	defer cancel()
	statuses, err := installer.List(ctx)
	if err != nil {
		var unreachable problem.Problem
		if !errors.As(err, &unreachable) || unreachable.Code != "catalog.origin_unreachable" {
			return err
		}
		// An unreachable catalog fails only half of this command's question.
		// What is installed is purely local — choreo version already answers it
		// offline — so the installed half is still reported, the update column
		// says "unknown" rather than guessing, and the catalog failure is
		// downgraded to a diagnostic (fix round 2, F4). The run exits 0: the
		// stderr warning, not the exit code, is where the degraded half is
		// reported, the same contract a corrupt preferences document already
		// has.
		return s.moduleListOffline(installer, unreachable, mode)
	}

	if mode == output.ModeJSON {
		return encodeJSONWithNext(s.Streams.Out, productListing(statuses, true),
			strings.Join(listSummary(statuses), " "))
	}
	if len(statuses) == 0 {
		_, err := fmt.Fprintln(s.Streams.Out, "No products are installed, and the catalog publishes none.")
		return err
	}
	table := output.NewTable("product", "installed", "channel", "update")
	for _, status := range statuses {
		table.Append(status.Namespace, installedColumn(status), channelColumn(status), updateColumn(status))
	}
	if err := table.Render(s.Streams.Out); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(s.Streams.Out); err != nil {
		return err
	}
	for _, line := range listSummary(statuses) {
		line = output.Rename(line, output.NameOf(s.Streams.Out))
		if _, err := fmt.Fprintln(s.Streams.Out, line); err != nil {
			return err
		}
	}
	return nil
}

// moduleListOffline renders the installed modules from local state alone,
// with the catalog failure that forced it reported as a warning.
//
// The update column says "unknown" for every module the catalog would have
// been asked about: nothing was asked, which is a different fact from "the
// catalog publishes nothing", and reusing the unpublished wording would claim
// the catalog answered. A pin is a local fact, so it is still reported. The
// products the catalog publishes and this machine does not have cannot be
// listed at all, and the summary lines are omitted — every one of them is a
// claim about the catalog's answer. The warning is what accounts for both,
// carrying the same recovery the hard failure would have (which names choreo
// config unset when the "catalog-origin" preference chose the origin). It is
// given even when nothing is installed, because there it is all that stops an
// empty report reading as "the catalog offers nothing".
func (s Shell) moduleListOffline(installer install.Installer, unreachable problem.Problem, mode output.Mode) error {
	statuses, err := installer.CheckLocal()
	if err != nil {
		return err
	}
	if mode == output.ModeJSON {
		if err := encodeJSON(s.Streams.Out, productListing(statuses, false)); err != nil {
			return err
		}
	} else if len(statuses) == 0 {
		if _, err := fmt.Fprintln(s.Streams.Out, "No products are installed."); err != nil {
			return err
		}
	} else {
		table := output.NewTable("product", "installed", "channel", "update")
		for _, status := range statuses {
			update := "unknown"
			if status.Pinned {
				update = "pinned to v" + status.PinnedVersion
			}
			table.Append(status.Namespace, installedColumn(status), channelColumn(status), update)
		}
		if err := table.Render(s.Streams.Out); err != nil {
			return err
		}
	}
	output.Diagnostic(s.Streams.Err, problem.New(unreachable.Category, unreachable.Code,
		"the module catalog could not be reached, so update availability and the products it offers are unknown").
		WithRecovery(unreachable.Recovery))
	return nil
}

// moduleState is the one classification choreo product list reports.
//
// The UPDATE column and the summary beneath the table both derive from it, so
// they cannot disagree. They used to disagree: the column distinguished four
// states and the summary was driven by the Update boolean alone, which is false
// for three of them. A pinned module has Update false because a pin holds it
// where the user put it, and an unpublished one has it false because there is
// nothing to compare against; neither is a statement that the installed version
// is current, and the summary called both current. #143, and #135 one layer
// down.
type moduleState int

const (
	// stateUpdatable has a newer version on the channel it follows.
	stateUpdatable moduleState = iota
	// statePinned is held at an exact version. Installer.statuses does resolve
	// Available and compare it for a pinned module — it suppresses Update
	// afterwards rather than skipping the comparison — so what is true of a pin
	// is that the module will not be moved, not that nothing was asked.
	statePinned
	// stateUnpublished follows a channel the catalog publishes no version of
	// this module on, so whether it is current is unknown, not true.
	stateUnpublished
	// stateCurrent is at the newest version its channel publishes.
	stateCurrent
	// stateNotInstalled is published by the catalog and absent from this
	// machine, so Available is what a plain install would take.
	stateNotInstalled
)

// word is the state as choreo product list --output json names it.
func (state moduleState) word() string {
	switch state {
	case stateUpdatable:
		return "updatable"
	case statePinned:
		return "pinned"
	case stateUnpublished:
		return "not-published"
	case stateNotInstalled:
		return "not-installed"
	default:
		return "current"
	}
}

// stateOf classifies one module. The order matters: a module that is not
// installed has no pin or installed version for the rest to be about, and a
// pin overrides the channel (catalog.Policy documents that), so those two are
// asked about first.
func stateOf(status install.Status) moduleState {
	switch {
	case status.Installed == "":
		return stateNotInstalled
	case status.Pinned:
		return statePinned
	case status.Update:
		return stateUpdatable
	case status.Available == "":
		return stateUnpublished
	default:
		return stateCurrent
	}
}

// listSummary accounts for every module beneath the table.
//
// It returns one line per state that has any modules in it, so nothing is
// folded into a claim that is not true of it, and it names a command wherever
// there is something to run. A pin names none on purpose: a pinned module is
// where the user put it, and there is nothing to do about it.
//
// The short, reassuring line survives for the case it is right for — every
// installed module genuinely at the newest version its channel publishes —
// because that case is the common one. Products that are not installed are
// counted on a line of their own, so they neither spoil that line nor are
// folded into it.
func listSummary(statuses []install.Status) []string {
	counts := map[moduleState]int{}
	var notInstalled []install.Status
	for _, status := range statuses {
		state := stateOf(status)
		counts[state]++
		if state == stateNotInstalled {
			notInstalled = append(notInstalled, status)
		}
	}
	lines := installedSummary(counts, len(statuses)-len(notInstalled))
	if len(notInstalled) > 0 {
		lines = append(lines, notInstalledLine(notInstalled))
	}
	return lines
}

// installedSummary is listSummary's account of the installed modules alone.
func installedSummary(counts map[moduleState]int, installed int) []string {
	if installed == 0 {
		return nil
	}
	if counts[stateCurrent] == installed {
		return []string{"Every installed product is current."}
	}

	var lines []string
	if n := counts[stateUpdatable]; n > 0 {
		lines = append(lines, fmt.Sprintf(
			"%d %s an update available. Run choreo product update --all to take %s.",
			n, pluralize(n, "product has", "products have"), pluralize(n, "it", "them")))
	}
	if n := counts[stateCurrent]; n > 0 {
		lines = append(lines, fmt.Sprintf("%d %s current.",
			n, pluralize(n, "product is", "products are")))
	}
	if n := counts[statePinned]; n > 0 {
		lines = append(lines, fmt.Sprintf(
			"%d %s pinned and will not be updated.",
			n, pluralize(n, "product is", "products are")))
	}
	if n := counts[stateUnpublished]; n > 0 {
		lines = append(lines, fmt.Sprintf(
			"%d %s not published on the channel %s, so whether %s current is unknown. %s",
			n, pluralize(n, "product is", "products are"),
			pluralize(n, "it follows", "they follow"),
			pluralize(n, "it is", "they are"),
			followPublishedChannel("<product>")))
	}
	return lines
}

// notInstalledLine counts the products the catalog publishes that are not
// installed and names the command that installs one. A lone product is named
// outright, with the channel flag it needs; several share a placeholder, and
// the flag is spelled out with the products reachable only through it.
func notInstalledLine(statuses []install.Status) string {
	if len(statuses) == 1 {
		return fmt.Sprintf("1 product is not installed. Run %s to install it.", installCommand(statuses[0]))
	}
	line := fmt.Sprintf("%d products are not installed. Run choreo product install <product> to install one",
		len(statuses))
	var channels []string
	products := map[string][]string{}
	for _, status := range statuses {
		if status.Channel == catalog.ChannelStable {
			continue
		}
		if products[status.Channel] == nil {
			channels = append(channels, status.Channel)
		}
		products[status.Channel] = append(products[status.Channel], status.Namespace)
	}
	if len(channels) == 0 {
		return line + "."
	}
	flags := make([]string, 0, len(channels))
	for _, channel := range channels {
		flags = append(flags, fmt.Sprintf("--channel %s for %s", channel, strings.Join(products[channel], ", ")))
	}
	return fmt.Sprintf("%s, adding %s.", line, strings.Join(flags, " and "))
}

// followPublishedChannel is the way out for a module whose channel publishes
// nothing, shared by the list summary and both update renderings so they cannot
// name different ones. choreo product list names a product once, on the channel
// it follows, so it cannot answer where else one is published; an install
// naming a channel either moves the module onto one that publishes it or is
// refused with the channels that do.
func followPublishedChannel(product string) string {
	return "Run choreo product install " + product +
		" --channel <channel> to follow a channel that publishes it."
}

// installCommand is the install that takes what a not-installed row offers. A
// plain install follows stable, so any other channel the row names has to be
// asked for.
func installCommand(status install.Status) string {
	command := "choreo product install " + status.Namespace
	if status.Channel != catalog.ChannelStable {
		command += " --channel " + status.Channel
	}
	return command
}

// pluralize chooses the clause that agrees with a count. Each summary line
// above spells out both of its readings rather than synthesizing one with a
// "(s)", because "1 module(s) are pinned" reads as a sentence nobody finished
// writing (F7).
func pluralize(n int, singular, plural string) string {
	if n == 1 {
		return singular
	}
	return plural
}

// channelColumn says which channel a module follows, or says nothing when it
// follows none. A pin overrides the channel — catalog.Policy documents that,
// and it is why a pinned prerelease is installable without putting the module
// on that channel — so a module pinned with no channel recorded has no
// followed channel to name while the pin holds. The UPDATE column already
// declines to derive a verdict from a channel in that case; this is the same
// honesty one column to the left. #128.
func channelColumn(status install.Status) string {
	if status.Pinned && status.PolicyChannel == "" {
		return "—"
	}
	return status.Channel
}

// installedColumn names the installed version, or says nothing for a product
// the catalog publishes and this machine does not have.
func installedColumn(status install.Status) string {
	if status.Installed == "" {
		return "—"
	}
	return "v" + status.Installed
}

// updateColumn says what is available for one module in the terms that decide
// it: an update to take, a pin holding it where it is, a channel the catalog
// publishes nothing on, or the version an install would take.
func updateColumn(status install.Status) string {
	switch stateOf(status) {
	case stateNotInstalled:
		return "v" + status.Available + " to install"
	case statePinned:
		return "pinned to v" + status.PinnedVersion
	case stateUpdatable:
		return "v" + status.Available + " available"
	case stateUnpublished:
		return "not published"
	default:
		return "current"
	}
}

// moduleUpdate brings installed modules to the newest version their own channel
// publishes.
//
// A pinned module is passed over rather than moved, so updating everything else
// cannot silently take a module off the version it is held at. A module whose
// update is refused keeps the version that was active before the run, and the
// refusal is reported rather than swallowed.
//
// #112 §7 named choreo product update --all specifically as acting immediately
// with no confirmation, no --yes, and no --dry-run, so the confirmation guards
// only the unnamed, --all form. The reason is unboundedness, not
// destructiveness: activate (install.go) never deactivates a module until a
// replacement has been downloaded and verified into its own version
// directory, and moving to a new version never touches the directory the
// previous version lives in — each version has its own path under
// versions/, so a named update is recoverable and not especially dangerous
// even without a prompt. --all is what is unbounded — it is the run whose
// scope is "however many modules happen to be installed", decided by the
// state of the machine rather than by anything the caller typed. --dry-run
// and --yes are accepted on either form; --yes is simply a no-op when
// nothing was going to ask.
func (s Shell) moduleUpdate(opts updateOptions) error {
	if opts.yes && opts.dryRun {
		return conflictingConfirmationFlags("choreo product update")
	}

	installer, err := s.installer()
	if err != nil {
		return err
	}

	if opts.dryRun {
		return s.reportUpdatePlan(installer, opts.namespaces)
	}

	if len(opts.namespaces) == 0 && !opts.yes {
		// NothingWouldMove is a local-only, network-free check: nothing
		// installed, or everything installed pinned. Asking permission to do
		// nothing trains a person to answer without reading, so this run
		// skips straight to reporting that outcome instead of asking first.
		// When something might move, everythingCurrent asks the catalog
		// whether anything would (#217). That answer is then the whole run:
		// it is reported as read, with no second catalog request, so a
		// version published between two requests cannot be installed by a run
		// that never asked.
		skip, err := installer.NothingWouldMove(opts.namespaces)
		if err != nil {
			return err
		}
		if !skip {
			if statuses, current := s.everythingCurrent(installer); current {
				return s.reportUpdateOutcomes(install.Outcomes(statuses))
			}
		}
		if !skip {
			if may, reason := s.mayPrompt(opts.noInput); !may {
				return nonInteractiveConfirmation("updating every installed product", reason)
			}
			confirmed, err := s.confirm(
				"This updates every installed product that has a newer version on its channel. Continue?")
			if err != nil {
				return err
			}
			if !confirmed {
				_, err := fmt.Fprintln(s.Streams.Out, "Update cancelled; nothing was changed.")
				return err
			}
		}
	}

	// An empty namespace list is choreo product update --all, so what was asked
	// for is logged as it was parsed rather than as it was typed: an update
	// that moved a module the user did not name is read here.
	s.log.Debug("updating modules from the catalog",
		"namespaces", strings.Join(opts.namespaces, " "),
		"all", len(opts.namespaces) == 0,
		"catalog_origin", installer.Client.Origin)
	ctx, cancel := context.WithTimeout(context.Background(), catalogTimeout)
	defer cancel()
	outcomes, err := installer.Update(ctx, opts.namespaces)
	if err != nil {
		return err
	}
	return s.reportUpdateOutcomes(outcomes)
}

// reportUpdateOutcomes renders what an update run did, one line per product,
// and returns the first refusal when any product's update was refused.
func (s Shell) reportUpdateOutcomes(outcomes []install.Outcome) error {
	if len(outcomes) == 0 {
		_, err := fmt.Fprintln(s.Streams.Out, "No products are installed.")
		return err
	}

	var failures []error
	for _, outcome := range outcomes {
		line, failure := updateLine(outcome)
		if _, err := fmt.Fprintln(s.Streams.Out, line); err != nil {
			return err
		}
		if failure != nil {
			failures = append(failures, failure)
		}
	}
	if len(failures) == 0 {
		return nil
	}
	// Every module is attempted, every refusal is reported, and the first is
	// what the run exits on, so a run that moved some modules and refused
	// others is neither silent about the refusals nor reported as a success.
	for _, failure := range failures[1:] {
		output.Diagnostic(s.Streams.Err, asProblem(failure))
	}
	return failures[0]
}

// everythingCurrent reports whether the catalog says choreo product update
// --all would update nothing. A catalog that cannot be read answers false, so
// the run asks as it always did and then reports that failure itself. The
// statuses read are returned so the caller reports them rather than asking
// the catalog again.
func (s Shell) everythingCurrent(installer install.Installer) ([]install.Status, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), catalogTimeout)
	defer cancel()
	statuses, err := installer.Check(ctx)
	if err != nil {
		return nil, false
	}
	for _, status := range statuses {
		if status.Update {
			return nil, false
		}
	}
	return statuses, true
}

// reportUpdatePlan renders what choreo product update would do without doing it.
//
// It reads Installer.Check rather than a second planner of its own: Check
// already computes, in one index request, exactly the []Status Update acts
// on, so a preview built from anything else could disagree with the run it
// is previewing.
func (s Shell) reportUpdatePlan(installer install.Installer, namespaces []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), catalogTimeout)
	defer cancel()
	statuses, err := installer.Check(ctx, namespaces...)
	if err != nil {
		return err
	}
	if len(statuses) == 0 {
		_, err := fmt.Fprintln(s.Streams.Out, "No products are installed.")
		return err
	}
	for _, status := range statuses {
		if _, err := fmt.Fprintln(s.Streams.Out, dryRunUpdateLine(status)); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintln(s.Streams.Out, "\nNothing was changed. Run without --dry-run to apply this.")
	return err
}

// dryRunUpdateLine renders what Update would do to one module, from the same
// Status it would act on: the four branches mirror updateOne's exactly.
// module_test.go exercises the first three (TestModuleUpdateAllDryRunReports*)
// and module_internal_test.go the fourth (the unpublished branch), so this
// claim is enforced rather than merely asserted in a comment.
func dryRunUpdateLine(status install.Status) string {
	switch {
	case status.Pinned:
		return fmt.Sprintf("%s is pinned to v%s and would not be updated. "+
			"Run choreo product install %s to clear the pin.",
			status.Namespace, status.PinnedVersion, status.Namespace)
	case status.Available == "":
		return fmt.Sprintf("The catalog publishes no version of %s on the %s channel, "+
			"so whether v%s is up to date is unknown. %s",
			status.Namespace, status.Channel, status.Installed, followPublishedChannel(status.Namespace))
	case status.Update:
		return fmt.Sprintf("%s would be updated from v%s to v%s.",
			status.Namespace, status.Installed, status.Available)
	default:
		return fmt.Sprintf("%s is already current at v%s.", status.Namespace, status.Installed)
	}
}

// updateLine renders one module's outcome, and reports the refusal to exit on.
func updateLine(outcome install.Outcome) (string, error) {
	switch outcome.Action {
	case install.ActionUpdated:
		return fmt.Sprintf("Updated %s from v%s to v%s.", outcome.Namespace, outcome.From, outcome.To), nil
	case install.ActionPinned:
		// The escape hatch is named because it lives nowhere the user could
		// otherwise find it: a plain install clearing a pin is a side effect
		// of the install path, not a command of its own (F7).
		return fmt.Sprintf("%s is pinned to v%s and was not updated. "+
			"Run choreo product install %s to clear the pin.",
			outcome.Namespace, outcome.From, outcome.Namespace), nil
	case install.ActionFailed:
		return fmt.Sprintf("%s could not be updated. v%s is still active.",
			outcome.Namespace, outcome.From), outcome.Err
	case install.ActionNotPublished:
		return fmt.Sprintf("The catalog publishes no version of %s on the %s channel, "+
			"so whether v%s is up to date is unknown. %s",
			outcome.Namespace, outcome.Channel, outcome.From, followPublishedChannel(outcome.Namespace)), nil
	default:
		return fmt.Sprintf("%s is current at v%s.", outcome.Namespace, outcome.From), nil
	}
}

// updateOptions is choreo product update's parsed arguments.
type updateOptions struct {
	namespaces []string
	yes        bool
	dryRun     bool
	noInput    bool
}

// asProblem renders a refusal that is not the one this run exits on, so a
// second failure is still reported in the shell's own idiom.
func asProblem(err error) problem.Problem {
	var typed problem.Problem
	if errors.As(err, &typed) {
		return typed
	}
	return problem.New(problem.CategoryModuleProcess, "modules.update_failed", err.Error())
}

// moduleAliasCommand keeps choreo module working, as the deprecated spelling of
// choreo product.
//
// It is a whole command rather than a Cobra alias because Cobra's aliases are
// matched on a subcommand, not on a root family, and because the deprecation
// has to be said out loud: an alias that works silently teaches nobody the new
// word, and the old one then outlives the release that replaced it. The notice
// goes to the diagnostic stream, so a script parsing the result on stdout is
// unaffected by it.
//
// ADR 0015 keeps this alias and refuses one for identity. The difference is
// not politeness: no product is named module, so this word shadows no
// namespace and reserving it stops one claiming it later, while identity is a
// namespace the shell must leave free to dispatch.
func (s Shell) moduleAliasCommand() *cobra.Command {
	command := s.productCommand()
	command.Use = "module <subcommand>"
	command.Short = "Deprecated spelling of choreo product."
	command.Hidden = true
	// PersistentPreRunE and not PersistentPreRun, and it calls the root's hook
	// rather than replacing it: Cobra runs only the closest hook in the chain,
	// so a hook declared here silently disables the shell-flag handling the
	// root declares — --output, --context and --verbose would all stop working
	// under the alias while continuing to work under choreo product.
	command.PersistentPreRunE = func(command *cobra.Command, args []string) error {
		_, _ = fmt.Fprintln(s.Streams.Err,
			"choreo module is the deprecated spelling of choreo product; run choreo product instead.")
		return s.applyShellFlags(command, args)
	}
	return command
}

// productListReport is choreo product list as JSON.
type productListReport struct {
	Products []productListEntry `json:"products"`
	// CatalogReachable is false when the catalog could not be read, so only
	// the installed products are listed and their state is unknown.
	CatalogReachable bool `json:"catalogReachable"`
}

type productListEntry struct {
	Product   string `json:"product"`
	Installed string `json:"installed"`
	Channel   string `json:"channel"`
	Available string `json:"available"`
	Pinned    string `json:"pinned,omitempty"`
	State     string `json:"state"`
}

// productListing reports the same statuses the table does, with versions
// bare rather than prefixed, and the state the update column words.
func productListing(statuses []install.Status, reachable bool) productListReport {
	report := productListReport{Products: []productListEntry{}, CatalogReachable: reachable}
	for _, status := range statuses {
		entry := productListEntry{Product: status.Namespace, Installed: status.Installed,
			Channel: status.PolicyChannel, Available: status.Available, Pinned: status.PinnedVersion}
		if entry.Channel == "" && !status.Pinned {
			entry.Channel = status.Channel
		}
		switch {
		case !reachable && status.Pinned:
			entry.State = "pinned"
		case !reachable:
			entry.State = "unknown"
		default:
			entry.State = stateOf(status).word()
		}
		report.Products = append(report.Products, entry)
	}
	return report
}
