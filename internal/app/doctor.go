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
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/wso2/wso2-cli/internal/auth"
	"github.com/wso2/wso2-cli/internal/auth/session"
	"github.com/wso2/wso2-cli/internal/catalog"
	"github.com/wso2/wso2-cli/internal/contexts"
	"github.com/wso2/wso2-cli/internal/output"
	"github.com/wso2/wso2-cli/internal/runlog"
	"github.com/wso2/wso2-cli/sdk/problem"
)

// doctorUsage is the way back from a refused choreo doctor invocation.
const doctorUsage = "Run choreo doctor [--context <name>] [--online] [--output table|json]."

// doctorOnlineFlag is choreo doctor's own flag, declared on the command rather
// than a shell-owned one: no other command has a reason to gate a network
// call this way.
const doctorOnlineFlag = "online"

// The check names doctor reports, and the names findings and tests key on.
const (
	checkContext     = "context"
	checkDefaults    = "defaults"
	checkSecureStore = "secure-store"
	checkSession     = "session"
	checkIssuer      = "issuer"
	checkCatalog     = "catalog"
	checkLastRun     = "last-run"
	checkRunLog      = "run-log"
	checkSkill       = "skill"
)

// The outcomes a check reports.
//
// none is the session check's word for products with no session of their
// own while the login session stands: each is established when a command
// first needs it, so pass would claim a session that does not exist and fail
// a fault that is not one. A context with no login session at all fails.
const (
	statusPass          = "pass"
	statusFail          = "fail"
	statusNotApplicable = "not-applicable"
	statusNone          = "none"
	// statusDiffers is the defaults check's word for a record whose frozen
	// values differ from what its installed product would write now. It is
	// not a failure: a product update changes nothing until a context is
	// applied again (ADR 0016), and a value set deliberately differs too.
	statusDiffers = "differs"
	// statusNotice is the last-run check's word for an earlier run that
	// failed. It is not this machine's health and never decides doctor's
	// exit; it points at where that run's record is kept.
	statusNotice = "notice"
)

// severityRank orders the checks whose failure can decide the exit status,
// most severe first, per R1 (#112, #121).
//
// This is a rank the command defines for choosing WHICH failing check decides
// the exit status. It is not the numeric order of the exit classes those
// checks carry, and reading it off that order would be wrong: secure-store and
// session both carry exit.AuthPolicy while context carries exit.Usage, so two
// of the three share a class and the third has a smaller number despite
// ranking in the middle. TestDoctorRanksTheDocumentAboveAnAbsentSession and
// TestMostSevereFailure (doctor_internal_test.go) pin this against cases where
// the numeric class of a lower-ranked failure is larger.
//
// The two --online checks rank below every unconditional check: they are
// the optional ones and the only ones whose failure may be the network's
// rather than the machine's, so a real machine problem always outranks them.
// Between the two, issuer outranks catalog: a context whose issuer cannot be
// read fails every product command, while an unreachable catalog only stops
// an install. Neither mints an exit class: issuer carries exit.AuthPolicy
// through the same problems a product command's own discovery raises, and
// catalog's exit.ModuleProcess (70) is already documented in
// docs/reference/commands.md's exit-class table — Global Constraint 2's "no
// new exit class" bars minting a class that table does not already carry,
// not reusing one that it does.
var severityRank = []string{checkSecureStore, checkContext, checkSession, checkIssuer, checkCatalog}

// onlineProbeTimeout bounds each --online check, so a doctor run cannot hang
// on an unreachable origin or issuer.
const onlineProbeTimeout = 10 * time.Second

// doctorFinding is what one check reports. Both renderings walk the same
// slice of these, so they cannot disagree about which checks ran or what each
// one found.
type doctorFinding struct {
	Check    string `json:"check"`
	Status   string `json:"status"`
	Detail   string `json:"detail"`
	Recovery string `json:"recovery,omitempty"`
}

// doctorReport is what choreo doctor --output json publishes.
type doctorReport struct {
	Checks []doctorFinding `json:"checks"`
}

func (s Shell) doctorCommand() *cobra.Command {
	var online bool
	command := &cobra.Command{
		Use:                   "doctor",
		Short:                 "Check the shell's context, secure-store, and session health.",
		Args:                  noArguments(doctorUsage),
		DisableFlagsInUseLine: true,
		RunE: func(command *cobra.Command, args []string) error {
			return s.doctor(command, online)
		},
	}
	command.Flags().BoolVar(&online, doctorOnlineFlag, false,
		"Also check that the selected context's issuer and the module catalog can be "+
			"reached, which requires a network connection.")
	// doctor reports ON a selected context, so naming one with --context is
	// meaningful, and its findings are read by scripts as much as by a person.
	declareContextFlag(command.Flags())
	return command
}

// doctor runs every check, reports every finding, and reports the exit status
// of the most severe failing one.
//
// The report is written before every check outcome is known to be final, but
// not before every return in this function: shellOutputMode and s.stateRoot
// failing (nothing to check against yet) and an unresolvable --context
// (`return selErr` below, the caller's argument mistake rather than a health
// fact — see contextUse and contextCurrent, which refuse the same way) all
// return before a single finding exists, so `choreo doctor --context nosuch
// --output json` exits 64 with no JSON at all. Once the checks start running,
// every one of them completes and is rendered before this returns, on a
// failing run as much as a passing one, so a caller reading --output json can
// always read the findings off a run that got that far.
func (s Shell) doctor(command *cobra.Command, online bool) error {
	mode, err := s.shellOutputMode(command)
	if err != nil {
		return err
	}
	root, err := s.stateRoot()
	if err != nil {
		return err
	}
	// --context wins over CHOREO_CONTEXT, which wins over the document's default
	// context — the same precedence Shell.selectionAndDocument applies for
	// choreo login and choreo logout (internal/app/invoke.go:152). It is
	// duplicated rather than reused because this command needs the document
	// even when selection fails (to run the context and secure-store checks
	// against it), while selectionAndDocument returns only a combined error
	// that cannot be told apart from a load failure.
	// TestDoctorHonorsContextPrecedence pins that this stays in step with
	// selectionAndDocument's own precedence.
	contextName := ""
	if flag := shellFlag(command, contextFlag); flag != nil {
		contextName = flag.Value.String()
	}
	if contextName == "" {
		contextName = os.Getenv("CHOREO_CONTEXT")
	}

	document, loadErr := contexts.Load(root)

	failures := make(map[string]problem.Problem, len(severityRank))
	var findings []doctorFinding

	// documentPath is named in the context check's own detail, whatever the
	// outcome, so a user reading the report never has to already know where
	// the shell keeps the document to act on what this check says about it
	// (#170). nameDocument only appends it when the detail does not already
	// carry it — contexts.Load's own unreadable-file message already does —
	// so the path is never printed twice.
	documentPath := contexts.Path(root)
	switch {
	case loadErr != nil:
		typed := doctorProblem(loadErr)
		failures[checkContext] = typed
		findings = append(findings, doctorFinding{
			Check:    checkContext,
			Status:   statusFail,
			Detail:   nameDocument(typed.Message, documentPath),
			Recovery: typed.Recovery,
		})
	case len(document.Contexts) == 0:
		findings = append(findings, notApplicableFinding(checkContext,
			nameDocument("no context document is configured", documentPath)))
	default:
		findings = append(findings, passFinding(checkContext,
			nameDocument("the context document is valid", documentPath)))
		if drifts := recordDrifts(document, s.installedDescriptors()); len(drifts) > 0 {
			facts := make([]string, len(drifts))
			adopt := make([]string, len(drifts))
			for i, drift := range drifts {
				facts[i], adopt[i] = drift.fact, drift.adopt
			}
			// The commands are in the recovery, which is renamed to the name
			// the shell was invoked as; the detail is data and is not.
			findings = append(findings, doctorFinding{Check: checkDefaults, Status: statusDiffers,
				Detail: strings.Join(facts, " ") + " If that was set deliberately, nothing needs doing.",
				Recovery: "To adopt the new values, run " + strings.Join(adopt, "; ") +
					", or apply the context file again with choreo context apply -f <file>."})
		} else {
			findings = append(findings, passFinding(checkDefaults,
				"every product record matches what its installed product would write"))
		}
	}

	store := session.Store{StateRoot: root}
	// The secure-store probe never reads the context document, so its answer
	// is a real fact about the machine whether or not the document is
	// readable. It only becomes not-applicable on the fresh machine R2
	// exempts: no document, or one with no contexts declared.
	secureStoreApplicable := loadErr != nil || len(document.Contexts) > 0
	if !secureStoreApplicable {
		findings = append(findings, notApplicableFinding(checkSecureStore,
			"no context is configured, so the secure store was not probed"))
	} else if probeErr := store.Probe(); probeErr != nil {
		typed := doctorProblem(probeErr)
		failures[checkSecureStore] = typed
		findings = append(findings, failFinding(checkSecureStore, typed))
	} else {
		findings = append(findings, passFinding(checkSecureStore, "the OS secure store is reachable"))
	}

	// selected is the context the session and issuer checks report on. It
	// stays nil when no context can be selected, and each check says why.
	var selected *contexts.Selection

	switch {
	case loadErr != nil:
		// No identity can be read from a document that failed to decode or
		// validate, so there is no credential reference to ask the store
		// about. That is a fact this command cannot establish, not a fact
		// that it is absent: Store.Load("") would always report "no session",
		// regardless of the actual machine, because nothing is ever stored
		// under an empty reference. Reporting that fixed answer as a failure
		// would tell a user with a perfectly good session to log in again
		// over an unrelated document typo, so this is not-applicable instead.
		findings = append(findings, notApplicableFinding(checkSession,
			"the context document could not be read, so no credential reference could be resolved"))
	case len(document.Contexts) == 0:
		// Nothing can run on a machine with no context, so the check fails
		// rather than calling the absence not-applicable (ADR 0024).
		typed := problem.New(problem.CategoryAuthPolicy, "auth.login_required",
			"no context is configured, so nothing is signed in").WithRecovery(contextSetupHint)
		failures[checkSession] = typed
		findings = append(findings, failFinding(checkSession, typed))
	case contextName == "" && document.DefaultContext == "":
		typed := problem.New(problem.CategoryAuthPolicy, "auth.context_not_selected",
			"no context is selected, so no command has a sign-in to run with").
			WithRecovery("Run choreo context use <name> to select one; choreo context list shows them.")
		failures[checkSession] = typed
		findings = append(findings, failFinding(checkSession, typed))
	default:
		chosen, selErr := document.Select(contextName)
		if selErr != nil {
			// An unresolvable --context name is the caller's argument
			// mistake, not a health finding: it is refused the way every
			// other context-selecting command refuses it, rather than
			// folded into the report. See this function's doc comment.
			return selErr
		}
		selected = &chosen
		switch selected.Identity.Auth.Kind {
		case contexts.KindClientCredentials:
			// A client-credentials identity acquires access inline, one
			// grant per command, and holds no session at all — there is
			// nothing this check could find missing, so it is
			// not-applicable rather than a pass or a fail.
			findings = append(findings, notApplicableFinding(checkSession,
				"the selected context acquires access inline and holds no session"))
		default:
			var missing []string
			for _, access := range selected.Identity.Accesses() {
				// The platform session is established by the first project
				// command, not by a login, so its absence is no finding.
				if selected.Identity.IsPlatform(access.Namespace) {
					continue
				}
				name := access.Namespace
				if name == "" {
					name = "the login session"
				}
				stored, storedErr := store.Stored(access.SessionRef)
				if storedErr != nil {
					// An unusable secure store is the one failure worth
					// stopping on: the loop cannot tell a genuinely missing
					// session from one it simply could not ask about, so it
					// fails the check on the store's own terms instead of
					// reporting products as missing that might well have one.
					typed := doctorProblem(storedErr)
					failures[checkSession] = typed
					findings = append(findings, failFinding(checkSession, typed))
					missing = nil
					break
				}
				if !stored && access.SessionRef == selected.Identity.LoginAccess().SessionRef {
					// No login session means no product command can run, so
					// the check fails, with the class a command refused for
					// no login exits with.
					typed := problem.New(problem.CategoryAuthPolicy, "auth.login_required",
						fmt.Sprintf("the %q context is not logged in: no login session is stored for it",
							selected.Context.Name)).
						WithRecovery("Run choreo login to log in.")
					failures[checkSession] = typed
					findings = append(findings, failFinding(checkSession, typed))
					missing = nil
					break
				}
				if !stored {
					// A product session is established when a command first
					// needs it, so a product without one while the login
					// session stands is a state, not a fault. Only absence
					// is normal; an entry that exists but cannot be read
					// still fails.
					missing = append(missing, name)
					continue
				}
				if _, sessionErr := store.Load(access.SessionRef); sessionErr != nil {
					typed := doctorProblem(sessionErr)
					failures[checkSession] = typed
					findings = append(findings, failFinding(checkSession, typed))
					missing = nil
					break
				}
			}
			if _, failed := failures[checkSession]; failed {
				break
			}
			if len(missing) > 0 {
				findings = append(findings, noneFinding(checkSession,
					fmt.Sprintf("no stored session exists for %s", strings.Join(missing, ", ")),
					"Run choreo login to authorize every product, or choreo login --only <product> for one."))
			} else {
				findings = append(findings, passFinding(checkSession,
					"a stored session exists for every product of the selected context"))
			}
		}
	}

	if online {
		finding, issuerErr := issuerCheck(selected)
		findings = append(findings, finding)
		if issuerErr != nil {
			failures[checkIssuer] = *issuerErr
		}
		finding, catalogErr := catalogCheck(root, s.log)
		findings = append(findings, finding)
		if catalogErr != nil {
			failures[checkCatalog] = *catalogErr
		}
	}

	if finding, installed := s.skillFinding(root); installed {
		findings = append(findings, finding)
	}
	if finding, failed := s.lastRunFinding(root); failed {
		findings = append(findings, finding)
	}
	if finding, unwritable := s.runLogFinding(root); unwritable {
		findings = append(findings, finding)
	}

	if writeErr := renderDoctorReport(s.Streams.Out, mode, findings); writeErr != nil {
		return writeErr
	}
	return mostSevereFailure(failures)
}

// renderDoctorReport writes every finding, in table or JSON form.
func renderDoctorReport(w io.Writer, mode output.Mode, findings []doctorFinding) error {
	if mode == output.ModeJSON {
		var recoveries []string
		for _, finding := range findings {
			recoveries = append(recoveries, finding.Recovery)
		}
		return encodeJSONWithNext(w, doctorReport{Checks: findings}, strings.Join(recoveries, " "))
	}
	// A recovery is a sentence with a command in it; as a column it stretched
	// every row past the terminal's width, so each is a line after the table.
	table := output.NewTable("check", "status", "detail")
	var recoveries []string
	for _, finding := range findings {
		table.Append(finding.Check, finding.Status, finding.Detail)
		if finding.Recovery != "" {
			recoveries = append(recoveries, finding.Check+": "+finding.Recovery)
		}
	}
	if err := table.Render(w); err != nil {
		return err
	}
	if len(recoveries) == 0 {
		return nil
	}
	if _, err := fmt.Fprintln(w, "\nNext"); err != nil {
		return err
	}
	for _, recovery := range recoveries {
		if _, err := fmt.Fprintf(w, "  %s\n", output.Hint(w, recovery)); err != nil {
			return err
		}
	}
	return nil
}

// issuerCheck reads the OpenID configuration of every issuer the selected
// context's identity names, reachable only with --online. It exists for the
// failure the offline checks cannot see: a deployment whose certificate this
// machine does not trust passes every one of them and then fails every
// product command at discovery. The probe is the broker's own discovery, so
// it refuses with the same problem — auth.certificate_untrusted naming the
// host and the commands that trust it, or auth.discovery_failed for anything
// else — and it dials through the process-wide client, which is the one
// CHOREO_CA_FILE has widened. The second return value is non-nil exactly when
// the finding is a failure.
func issuerCheck(selected *contexts.Selection) (doctorFinding, *problem.Problem) {
	if selected == nil {
		return notApplicableFinding(checkIssuer,
			"no context is selected, so there is no issuer to reach"), nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), onlineProbeTimeout)
	defer cancel()
	// Each issuer is probed once, with the identifier the access plan carries
	// for it: the login's declared one at the login issuer, none elsewhere.
	var issuers []string
	for _, access := range append([]contexts.ProductAccess{selected.Identity.LoginAccess()},
		selected.Identity.Accesses()...) {
		if access.Issuer == "" || slices.Contains(issuers, access.Issuer) {
			continue
		}
		issuers = append(issuers, access.Issuer)
		if err := auth.ProbeIssuer(ctx, http.DefaultClient, access.Issuer, access.IssuerID); err != nil {
			typed := doctorProblem(err)
			return failFinding(checkIssuer, typed), &typed
		}
	}
	return passFinding(checkIssuer, fmt.Sprintf("the OpenID configuration of %s is readable",
		strings.Join(issuers, ", "))), nil
}

// catalogCheck is the last check, reachable only with --online. The second
// return value is non-nil exactly when the finding is a failure, so the
// caller can add it to doctor's failures map without re-deriving the outcome
// from the finding's Status string.
func catalogCheck(stateRoot string, log catalog.DebugLog) (doctorFinding, *problem.Problem) {
	ctx, cancel := context.WithTimeout(context.Background(), onlineProbeTimeout)
	defer cancel()
	origin := catalog.Origin(stateRoot)
	// The log is the same one --verbose turns on for module commands, so a
	// probe that fails for transport reasons surfaces the raw detail there
	// exactly as choreo product list would (review on #161).
	client := catalog.Client{Origin: origin, OriginConfigured: catalog.OriginConfigured(stateRoot), Log: log}
	if _, err := client.Index(ctx); err != nil {
		typed := doctorProblem(err)
		return failFinding(checkCatalog, typed), &typed
	}
	return passFinding(checkCatalog, fmt.Sprintf("the module catalog at %s is reachable", origin)), nil
}

// mostSevereFailure reports the exit-deciding problem, per R1's rank. A check
// this command did not run, or ran and passed or found not-applicable, never
// appears in failures and cannot be returned.
func mostSevereFailure(failures map[string]problem.Problem) error {
	for _, name := range severityRank {
		if typed, failed := failures[name]; failed {
			return typed
		}
	}
	return nil
}

// doctorProblem recovers the typed problem a doctor check's error always carries.
//
// contexts.Load, every session.Store method, and catalog.Client.Index
// (internal/catalog/client.go:203-220, every one of originUnreachable,
// unreadable, and schemaUnsupported) return a problem.Problem on every error
// path they define, and auth.ProbeIssuer returns an auth.Denial that carries
// one, so the fallback below is unreached by any call site in this file
// today. It exists so a future check that forgets to type its failure fails
// safely, as a module-process error, rather than by panicking this command.
func doctorProblem(err error) problem.Problem {
	var denied auth.Denial
	if errors.As(err, &denied) {
		return denied.Reported()
	}
	var typed problem.Problem
	if errors.As(err, &typed) {
		return typed
	}
	return problem.New(problem.CategoryModuleProcess, "shell.unexpected_failure", err.Error())
}

func passFinding(check, detail string) doctorFinding {
	return doctorFinding{Check: check, Status: statusPass, Detail: detail}
}

func notApplicableFinding(check, detail string) doctorFinding {
	return doctorFinding{Check: check, Status: statusNotApplicable, Detail: detail}
}

func noneFinding(check, detail, recovery string) doctorFinding {
	return doctorFinding{Check: check, Status: statusNone, Detail: detail, Recovery: recovery}
}

func failFinding(check string, typed problem.Problem) doctorFinding {
	return doctorFinding{Check: check, Status: statusFail, Detail: typed.Message, Recovery: typed.Recovery}
}

// nameDocument appends the context document's path to a check detail, unless
// the detail already names it. contexts.Load's own unreadable-file message
// already does, and appending a second time would read as two different
// files rather than one detail stated twice.
func nameDocument(detail, path string) string {
	if strings.Contains(detail, path) {
		return detail
	}
	return fmt.Sprintf("%s (context document: %s)", detail, path)
}

// lastRunFinding reports the newest earlier run when it failed, pointing at
// the run log that recorded it. Earlier doctor runs are passed over: a doctor
// that failed has already said why.
func (s Shell) lastRunFinding(root string) (doctorFinding, bool) {
	current := ""
	if s.invocation != nil {
		current = s.invocation.runID
	}
	run, found := runlog.LastFinished(root, func(run runlog.Run) bool {
		return run.Invocation == current || run.Command == recordedCommand("doctor")
	})
	if !found || run.ExitCode == 0 {
		return doctorFinding{}, false
	}
	detail := fmt.Sprintf("the last run, %s at %s, exited %d", run.Command,
		run.Time.Local().Format(time.DateTime), run.ExitCode)
	if run.Problem != "" {
		detail += " with " + run.Problem
	}
	return doctorFinding{
		Check:  checkLastRun,
		Status: statusNotice,
		Detail: detail,
		Recovery: fmt.Sprintf("Run it again with CHOREO_DEBUG=1 to record its diagnostics, then read %s.",
			runlog.Path(root)),
	}, true
}

// runLogFinding reports a run log this run could not open. Every run is
// silent about it, so a read-only home is not noisy; this is where it is said
// once. It never decides doctor's exit status.
func (s Shell) runLogFinding(root string) (doctorFinding, bool) {
	if s.invocation == nil {
		return doctorFinding{}, false
	}
	err := s.invocation.runLogErr
	if err == nil && s.invocation.runLog != nil {
		err = s.invocation.runLog.Err()
	}
	if err == nil {
		return doctorFinding{}, false
	}
	reason, target := err.Error(), filepath.Dir(runlog.Path(root))
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		reason, target = pathErr.Err.Error(), pathErr.Path
	}
	recovery := fmt.Sprintf("Make %s a directory you can write to, or set CHOREO_HOME to a state root you own.", target)
	if strings.HasPrefix(filepath.Base(target), filepath.Base(runlog.Path(root))) {
		recovery = fmt.Sprintf("Make %s writable by you, or remove it; the next run creates it again.", target)
	}
	return doctorFinding{
		Check:    checkRunLog,
		Status:   statusNotice,
		Detail:   fmt.Sprintf("runs are not recorded, because %s cannot be written (%s)", target, reason),
		Recovery: recovery,
	}, true
}

// skillFinding reports whether the choreo-cli skill choreo skill install wrote
// is the version this CLI ships. It is reported only once a skill is
// installed, and an older one is not a failure: the agent still has a skill,
// one command from current.
func (s Shell) skillFinding(root string) (doctorFinding, bool) {
	installed, stale, err := s.skillStatus(root)
	if err != nil {
		return failFinding(checkSkill, doctorProblem(err)), true
	}
	if !installed {
		return doctorFinding{}, false
	}
	if len(stale) == 0 {
		return passFinding(checkSkill, "the installed choreo-cli skill is the version this CLI ships"), true
	}
	paths := make([]string, 0, len(stale))
	for _, install := range stale {
		paths = append(paths, install.Path)
	}
	return doctorFinding{Check: checkSkill, Status: statusDiffers,
		Detail:   "the choreo-cli skill in " + strings.Join(paths, ", ") + " is older than this CLI",
		Recovery: "Run choreo skill update."}, true
}
