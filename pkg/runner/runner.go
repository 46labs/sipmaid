// Package runner executes SIP test scenarios step by step.
// It takes a TestDefinition (from the parser) and a map of Endpoints,
// then runs each step sequentially, collecting results.
package runner

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	assertpkg "github.com/46labs/sipmaid/pkg/assert"
	"github.com/46labs/sipmaid/pkg/audio"
	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/endpoint"
	mediapkg "github.com/46labs/sipmaid/pkg/media"
	"github.com/46labs/sipmaid/pkg/report"
	"github.com/46labs/sipmaid/pkg/sdp"
	"github.com/46labs/sipmaid/pkg/setup"
	"github.com/46labs/sipmaid/pkg/sipmime"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/46labs/sipmaid/pkg/variables"
	"github.com/emiago/diago/media"
	"github.com/pion/rtp"
)

const defaultStepTimeout = 5 * time.Second

// stepPass is step's result after it ran as expected.
func stepPass(step types.Step, start time.Time) report.StepResult {
	return report.StepResult{Index: step.Index, Label: stepLabel(step), Passed: true, Duration: time.Since(start)}
}

// stepFail is step's result when err stopped it.
func stepFail(step types.Step, start time.Time, err error) report.StepResult {
	return report.StepResult{Index: step.Index, Label: stepLabel(step), Duration: time.Since(start), Error: err}
}

// Runner executes a test definition against a set of endpoints.
type Runner struct {
	td                  *types.TestDefinition
	actions             *setup.Registry
	endpoints           map[string]endpoint.Endpoint
	dm                  *dialog.Manager
	vars                *variables.Variables
	dialogParticipants  map[string]map[string]bool // dialog name -> set of controlled participant names
	lastMediaCollectors map[string]*mediapkg.Collector
	// srtpWindow is each collector participant's SRTP counts over its last
	// media step.
	srtpWindow map[string]mediapkg.SRTPCounts
	// gapWindow is each participant's rtp_max_gap window over its last media
	// step, closed when the media ended, before the collectors' tail.
	gapWindow map[string]*mediapkg.GapWindow
	// contWindow is each participant's rtp_continuous window, taken at the
	// end of a media step that asserts it.
	contWindow map[string]*mediapkg.ContinuityWindow
	// sources is each participant's ssrc_constant snapshot, taken at the
	// end of the step that asserts it; nil when its call is not tracked.
	sources map[string][]mediapkg.SSRCCount
	// framesWindow is each participant's frames_in_order window, taken at
	// the end of a media step that asserts it.
	framesWindow map[string]*mediapkg.FramesWindow
	// framesTaken is set once the step's frames_in_order windows are taken.
	framesTaken bool
	// mediaEnd is when the current media step's media ended, as rtp_max_gap
	// closes its window; zero until it does.
	mediaEnd time.Time

	// cseqPending tracks unfinalized requests per (active dialog,
	// sender → receiver) so each response step can infer the request it
	// answers. LIFO; top is the most recent. See ExpectedCSeqMethod.
	cseqPending map[cseqKey][]pendingRequest
	// requestsTo counts request steps per receiver, dialog and method.
	requestsTo map[requestScope]int
	// finalsAwaitingAck counts INVITEs per key whose final was paired
	// and whose ACK has not been seen. An ACK retires one of these
	// rather than popping an INVITE that is still open.
	finalsAwaitingAck map[cseqKey]int

	// skipForeignSteps marks a role-scoped runner: one that controls only a
	// subset of the scenario's participants (a single leg of a shared-endpoint
	// benchmark). Such a runner treats a step whose sender AND receiver are both
	// uncontrolled as a no-op it should skip, not fail. A full run (all
	// participants controlled) leaves this false so a both-uncontrolled step —
	// which then signals an omitted endpoint or a scenario error — still
	// surfaces as a failure rather than a silent pass.
	skipForeignSteps bool
	// mediaDiagnostic: a failed media step or media assertion is recorded but
	// neither stops the steps after it nor fails the result.
	mediaDiagnostic bool
	// onCallEnd, when set, runs once the call is over (see finish).
	onCallEnd func()
	// lastSDP is the SDP each sender last sent each receiver on a dialog,
	// for `@assert.sdp.media stable` and `@assert.sdp.origin`.
	lastSDP map[sdpKey]sdpBody
}

// SkipForeignSteps marks this runner as role-scoped (see skipForeignSteps) and
// returns it for chaining. Used by the shared-endpoint benchmark, where each
// leg's runner only controls its own participant.
func (r *Runner) SkipForeignSteps() *Runner {
	r.skipForeignSteps = true
	return r
}

// MediaDiagnostic marks this runner's media as diagnostic (see
// mediaDiagnostic). The benchmark judges media on a sample.
func (r *Runner) MediaDiagnostic() *Runner {
	r.mediaDiagnostic = true
	return r
}

// OnCallEnd sets fn to run once the call is over: when the steps end with
// every dialog ended, else after cleanup's BYEs.
func (r *Runner) OnCallEnd(fn func()) *Runner {
	r.onCallEnd = fn
	return r
}

// cseqKey scopes the per-direction request stack by dialog name. The
// dialog comes from r.dm.ActiveName() at step execution time (NOT
// step.Dialog) so steps that INHERIT a named dialog via @dialog
// annotation pair correctly under the same scope.
type cseqKey struct {
	dialog, from, to string
}

// New creates a Runner for the given test definition and endpoint map.
func New(td *types.TestDefinition, endpoints map[string]endpoint.Endpoint, vars *variables.Variables) *Runner {
	return &Runner{
		td:                 td,
		endpoints:          endpoints,
		dm:                 dialog.NewManager(),
		vars:               vars,
		dialogParticipants: make(map[string]map[string]bool),
		lastSDP:            make(map[sdpKey]sdpBody),
		cseqPending:        make(map[cseqKey][]pendingRequest),
		requestsTo:         make(map[requestScope]int),
		finalsAwaitingAck:  make(map[cseqKey]int),
	}
}

// WithActions gives the runner the registry its steps' @action names resolve
// against. Without one, a step with an action fails.
func (r *Runner) WithActions(reg *setup.Registry) *Runner {
	r.actions = reg
	return r
}

// beforeStep runs the step's own actions, then its @wait, which every role
// waits.
func (r *Runner) beforeStep(ctx context.Context, step types.Step) error {
	for name, ep := range r.endpoints {
		if status, ok := types.OptionsStatus(step.OptionsAnswer, name); ok {
			ep.AnswerOptions(status)
		}
	}
	if err := r.runOwnActions(ctx, step); err != nil {
		return err
	}
	if d, ok := step.WaitDuration(); ok {
		if err := waitFor(ctx, d); err != nil {
			return fmt.Errorf("@wait %s: %w", d, err)
		}
	}
	return nil
}

// runOwnActions runs the step's @action hooks in order, with the scenario's
// variables; the first error stops them. A step another role owns
// (stepOwner) runs its actions there.
func (r *Runner) runOwnActions(ctx context.Context, step types.Step) error {
	if r.otherRole(r.stepOwner(step)) {
		return nil
	}
	for _, call := range step.Actions {
		var a setup.Action
		ok := r.actions != nil
		if ok {
			a, ok = r.actions.GetAction(call.Name)
		}
		if !ok {
			return fmt.Errorf("@action %s: not registered", call.Name)
		}
		if r.vars == nil {
			r.vars = variables.New()
		}
		params := json.RawMessage(call.Params)
		if len(params) == 0 {
			params = json.RawMessage("{}") // as setup and check hooks get
		}
		if err := a.Act(ctx, params, r.vars); err != nil {
			return fmt.Errorf("@action %s: %w", call.Name, err)
		}
	}
	return nil
}

// Run executes all steps in the test definition sequentially.
// It applies the test-level timeout and skips remaining steps on failure.
func (r *Runner) Run(ctx context.Context) report.FunctionalResult {
	start := time.Now()

	ctx, cancel := context.WithTimeout(ctx, cmp.Or(r.td.Timeout, types.DefaultTimeout))
	defer cancel()

	result := report.FunctionalResult{
		Name:   r.td.Name,
		Passed: true,
	}

	failed := false
	var copiesChecks []copiesCheck
	// Copy tracking costs a hash per message; only where a step needs it.
	for name, ep := range r.endpoints {
		if r.td.TracksCopies(name) {
			ep.CountCopies()
		}
	}
	// paired is each step as CSeq pairing stamped it, for its copies; nil
	// without one.
	var paired map[int]types.Step
	if slices.ContainsFunc(r.td.Steps, func(s types.Step) bool { return s.Retransmit }) {
		paired = make(map[int]types.Step)
	}
	for i, step := range r.td.Steps {
		if failed {
			sr := report.StepResult{Index: step.Index, Label: stepLabel(step), Skipped: true}
			result.Steps = append(result.Steps, sr)
			if step.Type == types.StepTypeMedia {
				result.RecordMedia(step, sr)
			}
			continue
		}

		if step.Type == types.StepTypeMedia && step.Media != nil {
			step.Media = r.roleMedia(step)
		}

		// Dialog context
		if step.Dialog != "" {
			r.dm.Set(step.Dialog)
			for _, ep := range r.endpoints {
				ep.SetDialog(step.Dialog)
			}
		}

		// record keeps an assertion's result on this step; a failure stops
		// the remaining steps.
		record := func(ar assertpkg.Result) {
			result.Assertions = append(result.Assertions, report.AssertionResult{StepIndex: step.Index, Dialog: r.dm.ActiveName(), Result: ar})
			if !ar.Passed && (!r.mediaDiagnostic || ar.Rule.Domain != types.AssertMedia) {
				failed = true
				result.Passed = false
			}
		}

		// Actions run first, so the step resolves the variables they set. A
		// step whose action failed never runs: nothing to collect or assert.
		// The step's owner runs them, so a split runs each once.
		if err := r.beforeStep(ctx, step); err != nil {
			sr := stepFail(step, time.Now(), err)
			sr.Dialog = r.dm.ActiveName()
			result.Steps = append(result.Steps, sr)
			if step.Type == types.StepTypeMedia {
				result.RecordMedia(step, sr)
			}
			failed, result.Passed = true, false
			continue
		}

		// Resolve variables in step headers
		resolvedStep := r.resolveStep(step)

		// CSeq pairing: stamp ExpectedCSeqMethod onto response
		// steps based on the LIFO request stack for this dialog.
		// MUST run after the dialog-set block above so the active
		// dialog is current (handles inherited-dialog scenarios).
		// A copy answers what its original answered and opens nothing.
		if step.Retransmit {
			o := paired[types.OriginalOf(r.td.Steps, i)]
			resolvedStep.RetransmitOf = o.Index
			resolvedStep.ExpectedCSeqMethod = o.ExpectedCSeqMethod
			resolvedStep.ExpectedRequestOrdinal = o.ExpectedRequestOrdinal
			resolvedStep.ExpectedRequestsSent = o.ExpectedRequestsSent
			resolvedStep.Dialog = cmp.Or(resolvedStep.Dialog, o.Dialog)
		} else {
			r.applyCSeqPairing(&resolvedStep)
		}
		if paired != nil {
			paired[i] = resolvedStep
		}

		// Set up media collectors BEFORE executing media steps with check assertions.
		collectStart := time.Now()
		if step.Type == types.StepTypeMedia && step.Media != nil && len(step.Media.Assertions) > 0 {
			r.lastMediaCollectors = make(map[string]*mediapkg.Collector)
			r.srtpWindow = make(map[string]mediapkg.SRTPCounts)
			participants := r.mediaParticipants(step)
			for _, name := range participants {
				c := mediapkg.New(name)
				if ep, ok := r.endpoints[name]; ok {
					setPayloadTypes(c, ep)
					ep.SetRTPObserver(c)
					ep.SetRTCPHandlers(c.OnRTCPRead, c.OnRTCPWrite)
				}
				c.Start()
				r.lastMediaCollectors[name] = c
				r.srtpWindow[name] = r.srtpCounts(name)
			}
		}

		if step.Type == types.StepTypeMedia && step.Media != nil {
			r.markGaps(step)
			r.mediaEnd = time.Time{}
			r.framesTaken = false
		}
		sr := r.executeStep(ctx, resolvedStep)
		if step.Type == types.StepTypeMedia && step.Media != nil {
			r.takeContinuity(step)
		}

		// Stop collectors AFTER media step execution.
		if step.Type == types.StepTypeMedia && r.lastMediaCollectors != nil {
			r.awaitRoundTrips(ctx, step, collectStart)
			for name, c := range r.lastMediaCollectors {
				c.Stop()
				r.srtpWindow[name] = r.srtpCounts(name).Sub(r.srtpWindow[name])
				if ep, ok := r.endpoints[name]; ok {
					ep.SetRTPObserver(nil)
					ep.SetRTCPHandlers(nil, nil)
				}
			}
		}

		sr.Dialog = r.dm.ActiveName()
		result.Steps = append(result.Steps, sr)

		// Track which controlled endpoints participate in each dialog.
		if step.Type != types.StepTypeMedia {
			dialogName := r.dm.ActiveName()
			if dialogName != "" {
				if r.dialogParticipants[dialogName] == nil {
					r.dialogParticipants[dialogName] = make(map[string]bool)
				}
				if _, ok := r.endpoints[step.From]; ok {
					r.dialogParticipants[dialogName][step.From] = true
				}
				if _, ok := r.endpoints[step.To]; ok {
					r.dialogParticipants[dialogName][step.To] = true
				}
			}
		}

		if !sr.Passed && (!r.mediaDiagnostic || !sr.IsMedia) {
			failed = true
			result.Passed = false
		}

		// Evaluate assertions on this step. Skipped steps did not execute for
		// this role (foreign leg in a shared-endpoint benchmark), so there is no
		// message context to assert against — skip their assertions too.
		// A step another role receives is judged there, on what arrived.
		if len(resolvedStep.Assertions) > 0 && !sr.Skipped {
			copiesChecks = append(copiesChecks, r.evaluateStepAssertions(step, resolvedStep, record)...)
		}
		// After the step's own assertions, so the next message compares with it.
		if step.Type != types.StepTypeMedia && !sr.Skipped && sr.Passed {
			r.rememberSDP(step)
		}

		// Evaluate media assertions on this step.
		if step.Type == types.StepTypeMedia && step.Media != nil && len(step.Media.Assertions) > 0 {
			r.evaluateMediaAssertions(step, record)
		}
		if step.Type == types.StepTypeMedia {
			result.RecordMedia(step, sr)
		}
	}

	result.StepsDuration = time.Since(start)
	r.finish(&result, copiesChecks)
	result.Duration = time.Since(start)
	return result
}

// evaluateStepAssertions evaluates a step's @assert rules against its
// message context and records each result. A copies rule is returned to be
// counted after the last step: a copy a DUT forwards can land after the step
// that received the original.
func (r *Runner) evaluateStepAssertions(step, resolved types.Step, record func(assertpkg.Result)) []copiesCheck {
	headers, body := r.getAssertionContext(step)
	var pending []copiesCheck
	for _, rule := range resolved.Assertions {
		if r.otherRole(assertJudge(step, rule)) {
			continue
		}
		var ar assertpkg.Result
		value, refErr := assertpkg.ResolveMessageRefs(rule.Value, headers)
		if refErr == nil {
			rule.Value = value
		}
		switch {
		case refErr != nil:
			ar = assertpkg.Result{Rule: rule, Error: refErr.Error()}
		case rule.Domain == types.AssertHeader:
			ar = assertpkg.EvaluateHeader(rule, headers)
		case rule.Domain == types.AssertAllow:
			allow := ""
			if headers != nil {
				allow = headerValue(headers, "Allow")
			}
			ar = assertpkg.EvaluateAllow(rule, allow)
		case rule.Domain == types.AssertSDP && rule.Subject == "media":
			prev := r.lastSDP[r.sdpKeyOf(step)]
			ar = assertpkg.EvaluateSDPMediaStable(rule, headerValue(headers, "Content-Type"), body, prev.contentType, prev.body)
		case rule.Domain == types.AssertSDP && rule.Subject == "origin":
			prev := r.lastSDP[r.sdpKeyOf(step)]
			ar = assertpkg.EvaluateSDPOrigin(rule, headerValue(headers, "Content-Type"), body, prev.contentType, prev.body)
		case rule.Domain == types.AssertSDP:
			ct := ""
			if headers != nil {
				ct = headerValue(headers, "Content-Type")
			}
			ar = assertpkg.EvaluateSDPIn(rule, ct, body)
		case rule.Domain == types.AssertBody:
			contentType := ""
			if headers != nil {
				contentType = headerValue(headers, "Content-Type")
			}
			ar = assertpkg.EvaluateBody(rule, contentType, string(body))
		case rule.Domain == types.AssertTLS:
			tc := r.getTransportContext(step)
			ar = assertpkg.EvaluateTLS(rule, tc.TLS)
		case rule.Domain == types.AssertIdentity:
			ar = assertpkg.EvaluateIdentity(rule, r.getSTIRResult(step))
		case rule.Domain == types.AssertRURI:
			ar = r.evaluateRURI(step, rule)
		case rule.Domain == types.AssertReason:
			ar = r.evaluateReason(step, rule)
		case rule.Domain == types.AssertCopies:
			if pc, err := r.pendingCopies(step, rule); err != nil {
				ar = assertpkg.Result{Rule: rule, Error: err.Error()}
			} else {
				pc.dialog = r.dm.ActiveName()
				pending = append(pending, pc)
				continue
			}
		default:
			ar = assertpkg.Result{
				Rule:   rule,
				Passed: false,
				Error:  fmt.Sprintf("assertion domain %q is not yet implemented", rule.Domain),
			}
		}

		record(ar)
	}
	return pending
}

// evaluateMediaAssertions evaluates a media step's @assert.media rules: the
// properties (srtp, crypto, rtp, codec, ...) per participant, then the
// checks against the collected RTP/RTCP stats, a cross-leg one over exactly
// two participants.
func (r *Runner) evaluateMediaAssertions(step types.Step, record func(assertpkg.Result)) {
	for _, ma := range step.Media.Assertions {
		for propKey, propVal := range ma.Properties {
			record(r.evaluateMediaProperty(ma.Participant, propKey, propVal, step))
		}
		if len(ma.Checks) == 0 {
			continue
		}
		// Expand "both" using the same fallback as property assertions.
		checkParticipants := []string{ma.Participant}
		if ma.Participant == "both" {
			checkParticipants = r.bothTargets(step)
		}
		for _, check := range ma.Checks {
			if mediapkg.IsCrossLegCheck(check) {
				// Cross-leg (passthrough / terminated): exactly two
				// participants in scope. A forking scenario with more
				// collectors would need an explicit leg-pairing grammar.
				var ar assertpkg.Result
				switch len(checkParticipants) {
				case 2:
					statsA := r.getCollectorStats(checkParticipants[0])
					statsB := r.getCollectorStats(checkParticipants[1])
					ar = mediapkg.EvaluateCrossLegCheck(check, statsA, statsB)
				default:
					ar = assertpkg.Result{
						Rule: types.AssertRule{
							Domain:   types.AssertMedia,
							Subject:  check,
							Operator: types.AssertPresent,
						},
						Passed: false,
						Error: fmt.Sprintf(
							"cross-leg check %q requires exactly 2 participants in scope; got %d (%v) — use '@assert.media both %s' on a 2-endpoint scenario",
							check, len(checkParticipants), checkParticipants, check,
						),
					}
				}
				record(ar)
				continue
			}
			// Single-leg check: evaluate per participant; none fails.
			if len(checkParticipants) == 0 {
				record(assertpkg.Result{
					Rule:  types.AssertRule{Domain: types.AssertMedia, Subject: check, Operator: types.AssertPresent},
					Error: "no controlled participant in scope: scope the media step with a Note or a @dialog",
				})
			}
			for _, pName := range checkParticipants {
				res := mediapkg.EvaluateCheck(check, r.getCollectorStats(pName))
				res.Rule.Selector = pName // tells a "both" check's two rows apart
				record(res)
			}
		}
	}
}

// finish runs what follows the last step: the settle after @retransmit copies,
// refresh answers still in flight, @assert.every, the message audit, the
// copies counts and dialog cleanup.
func (r *Runner) finish(result *report.FunctionalResult, copiesChecks []copiesCheck) {
	// The far end gets T1 to react to the last @retransmit copy before
	// copies are counted and the audit runs.
	for _, ep := range r.endpoints {
		ep.AwaitRetransmits()
	}

	// With every dialog ended the call is over before the audit's quiet
	// wait; one left up ends with cleanup's BYE.
	if r.dialogsEnded() {
		r.endCall()
	}
	defer r.endCall()

	// Wait until no endpoint has logged a SIP message for auditQuiet: the
	// audit, @assert.every, @assert.refreshes and the Call-IDs read what has
	// settled. A
	// benchmark role skips it on a failed call, which would hold its slot.
	if result.Passed || !r.skipForeignSteps {
		quiet, cancelQuiet := context.WithTimeout(context.Background(), auditQuietCeiling)
		r.awaitQuiet(quiet, auditQuiet)
		cancelQuiet()
	}
	// After the quiet wait, so a late OPTIONS probe is judged as it is
	// counted, and before cleanup, whose BYEs are not the scenario's.
	for _, ar := range r.evaluateEvery() {
		result.Assertions = append(result.Assertions, ar)
		if !ar.Result.Passed {
			result.Passed = false
		}
	}
	// Post-test audit: every message in each log must be accounted for by
	// a step.
	if result.Passed {
		// Once quiet, inbound handling (an ACK's answer) has settled: an ICE
		// or WebRTC leg that failed after it started (an ICE restart, a
		// re-INVITE before it armed) fails the scenario, media step or not.
		for name, ep := range r.endpoints {
			if st := ep.WebRTCState(); st.Started && st.Err != nil {
				result.Passed = false
				result.Error = errors.Join(result.Error, fmt.Errorf("%s: %w", name, st.Err))
			}
		}
		if auditErr := r.auditMessages(); auditErr != nil {
			result.Passed = false
			result.Error = errors.Join(result.Error, auditErr)
		}
	}
	// After the quiet wait, so a refresh late in the run counts; answers
	// still in flight finish here, before cleanup's BYEs.
	result.Refreshes, result.Options = r.autoAnswered()
	result.CallIDs = r.callIDs()
	for _, a := range slices.Concat(result.Refreshes, result.Options) {
		if a.Err != nil {
			result.Passed = false
			result.Error = errors.Join(result.Error, fmt.Errorf("%s: answering %s CSeq %d: %w", a.Participant, a.Method, a.CSeq, a.Err))
		}
	}
	judge := func(rule types.AssertRule, n int, what string) {
		if r.vars != nil {
			rule.Value = r.vars.Resolve(rule.Value)
		}
		ar := assertpkg.EvaluateAnswered(rule, n, what)
		result.Assertions = append(result.Assertions, report.AssertionResult{StepIndex: -1, Result: ar})
		if !ar.Passed {
			result.Passed = false
		}
	}
	for _, rule := range r.td.Refreshes {
		judge(rule, len(result.Refreshes), "session refreshes")
	}
	for _, rule := range r.td.Options {
		if r.otherRole(rule.Subject) {
			continue
		}
		n := 0
		for _, a := range result.Options {
			if rule.Subject == "" || a.Participant == rule.Subject {
				n++
			}
		}
		judge(rule, n, "OPTIONS")
	}
	for _, pc := range copiesChecks {
		ar := pc.evaluate()
		result.Assertions = append(result.Assertions, report.AssertionResult{StepIndex: pc.stepIndex, Dialog: pc.dialog, Result: ar})
		if !ar.Passed {
			result.Passed = false
		}
	}

	// Send BYE to clean up established dialogs regardless of test result.
	// Without this, failed tests leave calls open in the SBC until timeout.
	// After the audit and copy counts: its BYEs are not the scenario's.
	r.cleanupDialogs()

	result.Dialogs = r.dm.Names()
	transitions := r.dm.Transitions()
	for _, name := range result.Dialogs {
		if trans, ok := transitions[name]; ok {
			result.DialogTransitions = append(result.DialogTransitions, report.DialogTransition{Name: name, Transitions: trans})
		}
	}
}

// dialogsEnded reports whether every dialog of every controlled endpoint has
// ended or never began.
func (r *Runner) dialogsEnded() bool {
	for _, ep := range r.endpoints {
		dm := ep.DialogManager()
		if dm == nil {
			continue
		}
		for _, ds := range dm.AllDialogs() {
			switch ds.CurrentPhase() {
			case dialog.PhaseInit, dialog.PhaseCancelled, dialog.PhaseTerminated:
			default:
				return false
			}
		}
	}
	return true
}

// endCall runs the OnCallEnd hook, once.
func (r *Runner) endCall() {
	if fn := r.onCallEnd; fn != nil {
		r.onCallEnd = nil
		fn()
	}
}

// evaluateRURI checks the Request-URI a controlled sender wrote, else the one
// the controlled receiver got.
func (r *Runner) evaluateRURI(step types.Step, rule types.AssertRule) assertpkg.Result {
	if step.Type != types.StepTypeSend {
		return assertpkg.Result{Rule: rule, Error: "a response has no Request-URI"}
	}
	ep, sent := r.endpoints[step.From], true
	if ep == nil {
		ep, sent = r.endpoints[step.To], false
	}
	if ep == nil {
		return assertpkg.Result{Rule: rule, Error: "endpoint cannot report a Request-URI"}
	}
	uri := ep.LastRequestURI(sent)
	headers := map[string]string{}
	if uri != "" {
		headers["Request-URI"] = uri
	}
	return assertpkg.EvaluateHeader(rule, headers)
}

// evaluateReason checks the reason phrase of the step's response, read from
// the side getAssertionContext reads: the controlled receiver's last
// received response, else the sender's last sent one.
func (r *Runner) evaluateReason(step types.Step, rule types.AssertRule) assertpkg.Result {
	if step.Type != types.StepTypeResponse {
		return assertpkg.Result{Rule: rule, Error: "a request has no reason phrase"}
	}
	ep, sent := r.endpoints[step.To], false
	if ep == nil {
		ep, sent = r.endpoints[step.From], true
	}
	if ep == nil {
		return assertpkg.Result{Rule: rule, Error: "endpoint cannot report a reason phrase"}
	}
	return assertpkg.EvaluateHeader(rule, map[string]string{types.ReasonPhrase: ep.LastReason(sent)})
}

// copiesCheck is an @assert.copies rule with the message it counts, taken
// when its step ran and evaluated after the last step. A response step
// counts by resp, a request step by key.
type copiesCheck struct {
	stepIndex int
	dialog    string
	rule      types.AssertRule
	receiver  endpoint.Endpoint
	key       endpoint.RequestCopy
	resp      *endpoint.ResponseCopy
}

// pendingCopies identifies the step's message: from the receiver's last
// received request or response when it expected the step, otherwise (both
// ends controlled, nothing in between) from the sender's last sent one.
func (r *Runner) pendingCopies(step types.Step, rule types.AssertRule) (copiesCheck, error) {
	recv, ok := r.endpoints[step.To]
	if !ok {
		return copiesCheck{}, fmt.Errorf("receiver %q cannot count copies", step.To)
	}
	sender, senderOK := r.endpoints[step.From]
	if step.Type == types.StepTypeResponse {
		resp := recv.LastResponseCopy(false)
		if senderOK {
			resp = sender.LastResponseCopy(true)
		}
		if resp.Branch == "" || resp.Status != step.StatusCode {
			return copiesCheck{}, fmt.Errorf("no %d response recorded for step %d", step.StatusCode, step.Index)
		}
		return copiesCheck{stepIndex: step.Index, rule: rule, receiver: recv, resp: &resp}, nil
	}
	key := recv.LastRequestCopy(false)
	if senderOK {
		key = sender.LastRequestCopy(true)
	}
	if key.Branch == "" || !strings.EqualFold(key.Method, step.Method) {
		return copiesCheck{}, fmt.Errorf("no %s request recorded for step %d", step.Method, step.Index)
	}
	return copiesCheck{stepIndex: step.Index, rule: rule, receiver: recv, key: key}, nil
}

func (pc copiesCheck) evaluate() assertpkg.Result {
	if pc.resp != nil {
		what := fmt.Sprintf("%d to %s CSeq %d branch %s", pc.resp.Status, pc.resp.Method, pc.resp.CSeq, pc.resp.Branch)
		return assertpkg.EvaluateCopies(pc.rule, pc.receiver.ResponseCopies(*pc.resp), what)
	}
	what := fmt.Sprintf("%s CSeq %d branch %s", pc.key.Method, pc.key.CSeq, pc.key.Branch)
	return assertpkg.EvaluateCopies(pc.rule, pc.receiver.RequestCopies(pc.key), what)
}

// auditMessages checks that every message in each endpoint's log was
// accounted for by a test step. Returns an error describing any unexpected
// messages.
func (r *Runner) auditMessages() error {
	// Each step is one message: sent by its From, received by its To.
	expected := make(map[string][]auditKey)
	for _, step := range r.td.Steps {
		// Media steps produce no SIP messages; a copy is a retransmission,
		// which the audit skips.
		if step.Type == types.StepTypeMedia || step.Retransmit {
			continue
		}
		if _, ok := r.endpoints[step.From]; ok {
			expected[step.From] = append(expected[step.From], stepAuditKey(step, "outbound"))
		}
		if _, ok := r.endpoints[step.To]; ok {
			expected[step.To] = append(expected[step.To], stepAuditKey(step, "inbound"))
		}
	}

	var problems []string
	for name, ep := range r.endpoints {
		msgs := ep.MessageLog()
		if msgs == nil {
			continue // mock endpoints don't track messages
		}
		if extra, missing := auditLog(msgs, expected[name]); len(extra)+len(missing) > 0 {
			problems = append(problems, fmt.Sprintf("%s: unexpected %v, missing %v", name, extra, missing))
		}
	}

	if len(problems) > 0 {
		return fmt.Errorf("audit failed:\n  %s", strings.Join(problems, "\n  "))
	}
	return nil
}

// auditKey is what the audit matches a logged message to a step by.
type auditKey struct {
	direction string
	method    string // a request's
	status    int    // a response's
}

func stepAuditKey(step types.Step, direction string) auditKey {
	if step.Type == types.StepTypeResponse {
		return auditKey{direction: direction, status: step.StatusCode}
	}
	return auditKey{direction: direction, method: step.Method}
}

func (k auditKey) String() string {
	if k.method != "" {
		return k.direction + " " + k.method
	}
	return k.direction + " " + strconv.Itoa(k.status)
}

// auditLog matches msgs to exp in order, each step accounting for one
// message of its kind, and names the messages left over and the steps left
// unmatched. Retransmissions and auto-answered refreshes need no step, nor
// does a 100 Trying to an INVITE: an INVITE transaction sends one by itself
// when its 2xx is slow (RFC 3261 §17.2.1). Those 100s take the scripted
// 100s first, so a 100 to another request cannot use one up.
func auditLog(msgs []endpoint.LoggedMessage, exp []auditKey) (extra, missing []string) {
	left := map[auditKey]int{}
	for _, k := range exp {
		left[k]++
	}
	trying := auditKey{direction: "inbound", status: 100}
	key := func(m endpoint.LoggedMessage) auditKey { return auditKey{m.Direction, m.Method, m.Status} }
	inviteTrying := func(m endpoint.LoggedMessage) bool {
		return key(m) == trying && strings.HasSuffix(m.CSeq, " INVITE") && !m.Retransmit && !m.Auto
	}
	for _, m := range msgs {
		if inviteTrying(m) && left[trying] > 0 {
			left[trying]--
		}
	}
	for _, m := range msgs {
		k := key(m)
		switch {
		case m.Retransmit || m.Auto || inviteTrying(m):
		case left[k] > 0:
			left[k]--
		case m.CSeq != "":
			extra = append(extra, k.String()+" (CSeq "+m.CSeq+")")
		default:
			extra = append(extra, k.String())
		}
	}
	for _, k := range exp {
		if left[k] > 0 {
			left[k]--
			missing = append(missing, k.String())
		}
	}
	return extra, missing
}

// executeStep dispatches a step to the appropriate executor based on its type.
func (r *Runner) executeStep(ctx context.Context, step types.Step) report.StepResult {
	start := time.Now()

	switch step.Type {
	case types.StepTypeSend:
		return r.executeSend(ctx, step, start)
	case types.StepTypeResponse:
		return r.executeResponse(ctx, step, start)
	case types.StepTypeMedia:
		return r.executeMedia(ctx, step, start)
	default:
		return stepFail(step, start, fmt.Errorf("unknown step type: %d", step.Type))
	}
}

// executeSend sends a SIP request from the originating endpoint.
// If the sender is not in the endpoint map (e.g. it is a DUT), it falls
// through to executeExpect on the receiver instead. When neither endpoint is
// controlled, the step belongs to a different role and is skipped.
func (r *Runner) executeSend(ctx context.Context, step types.Step, start time.Time) report.StepResult {
	label := stepLabel(step)

	ep, ok := r.endpoints[step.From]
	if !ok {
		// Sender is not controlled. If neither end is controlled AND this is a
		// role-scoped benchmark runner, the step belongs to a different role
		// (the far leg from the UAC runner's view, or the near leg from the
		// UAS responder's) — skip it, mirroring executeResponse's foreign no-op.
		// In a full run skipForeignSteps is false, so a both-uncontrolled step
		// falls through to executeExpect and surfaces as a failure (an omitted
		// endpoint or scenario error) instead of silently passing.
		if _, rok := r.endpoints[step.To]; !rok && r.skipForeignSteps {
			return report.StepResult{
				Index:    step.Index,
				Label:    label,
				Passed:   true,
				Skipped:  true,
				Duration: time.Since(start),
			}
		}
		// Sender is a DUT (receiver controlled) — expect the message to arrive
		// at the receiver; or a both-uncontrolled step in a full run, which
		// executeExpect will fail on since there is no controlled receiver.
		return r.executeExpect(ctx, step, stepTimeout(step), start)
	}

	// A controlled receiver keeps the sender's OPTIONS for its step, not
	// for @options.answer; the request takes the claim as it arrives.
	release := func() {}
	if recv, ok := r.endpoints[step.To]; ok && isOptions(step) && !step.Retransmit {
		release = recv.ClaimOptions(ep.SentBy())
	}
	if err := ep.Send(ctx, step); err != nil {
		release()
		return stepFail(step, start, fmt.Errorf("send failed: %w", err))
	}
	// A controlled receiver handles an ACK on its own goroutine: the step
	// ends once it has, so the next step finds its answer applied.
	if recv, ok := r.endpoints[step.To]; ok && strings.EqualFold(step.Method, "ACK") && !step.Retransmit {
		waitCtx, cancel := context.WithDeadline(ctx, start.Add(stepTimeout(step)))
		defer cancel()
		if err := recv.AwaitAck(waitCtx, ep.LastRequestCopy(true)); err != nil {
			return stepFail(step, start, fmt.Errorf("%s: %w", step.To, err))
		}
	}
	return stepPass(step, start)
}

// executeResponse handles a SIP response step. If the sender is a controlled
// endpoint, it sends the response first, then expects it at the receiver.
// If the sender is a DUT, it just expects the response at the receiver.
func (r *Runner) executeResponse(ctx context.Context, step types.Step, start time.Time) report.StepResult {
	label := stepLabel(step)

	// If the sender is controlled, send the response from that endpoint.
	if sender, ok := r.endpoints[step.From]; ok {
		if err := sender.Send(ctx, step); err != nil {
			return stepFail(step, start, fmt.Errorf("send response failed: %w", err))
		}
	}

	// If the receiver is not controlled (e.g. a DUT passthrough), the response
	// was sent (when the sender is controlled) and will propagate through the
	// DUT. Nothing to expect here. When neither end is controlled the step is
	// foreign to this role in a shared-endpoint benchmark; mark it Skipped so
	// its assertions are not evaluated against a message this role never saw.
	if _, ok := r.endpoints[step.To]; !ok {
		_, senderControlled := r.endpoints[step.From]
		// sipgo's transaction layer writes a controlled UAS's 200 to a
		// CANCEL, so the sender has nothing to assert on.
		if senderControlled && !r.otherRole(step.To) && step.StatusCode == 200 &&
			strings.EqualFold(step.ExpectedCSeqMethod, "CANCEL") && len(step.Assertions) > 0 {
			return stepFail(step, start, fmt.Errorf("%s: the 200 to a CANCEL is sent by the transaction layer; its assertions cannot be checked on the sender, assert where it is received", label))
		}
		// Sender controlled → historical DUT-passthrough no-op (Skipped=false).
		// Neither end controlled → foreign to this role: skip (suppress its
		// assertions) only for a role-scoped benchmark runner; a full run keeps
		// Skipped=false so any assertions evaluate and surface the gap.
		return report.StepResult{
			Index:    step.Index,
			Label:    label,
			Passed:   true,
			Skipped:  !senderControlled && r.skipForeignSteps,
			Duration: time.Since(start),
		}
	}

	return r.executeExpect(ctx, step, stepTimeout(step), start)
}

// isOptions reports an OPTIONS request step.
func isOptions(step types.Step) bool {
	return step.Type == types.StepTypeSend && strings.EqualFold(step.Method, "OPTIONS")
}

// executeExpect waits for a response on the receiver endpoint and validates
// that the status code matches the expected value.
func (r *Runner) executeExpect(ctx context.Context, step types.Step, timeout time.Duration, start time.Time) report.StepResult {
	receiver, ok := r.endpoints[step.To]
	if !ok {
		return stepFail(step, start, fmt.Errorf("receiver endpoint %q not found", step.To))
	}

	if isOptions(step) && !step.Retransmit {
		defer receiver.ClaimOptions("")()
	}
	got, err := receiver.Expect(ctx, step, timeout)
	if err != nil {
		return stepFail(step, start, err)
	}

	// Validate status code for response steps.
	if step.StatusCode != 0 && got.StatusCode != step.StatusCode {
		return stepFail(step, start, fmt.Errorf("expected status %d, got %d", step.StatusCode, got.StatusCode))
	}
	return stepPass(step, start)
}

// echoRTP reads e's RTP until ctx ends, writing it back when echo is set.
// RTP arms when the ACK lands, so e may start unarmed. Reads time out every
// so often, so it sees ctx end. The caller opens e's receive window.
func echoRTP(ctx context.Context, e endpoint.Endpoint, echo bool) {
	buf := make([]byte, media.RTPBufSize)
	var pkt rtp.Packet
	for ctx.Err() == nil {
		reader := e.RtpReader()
		if reader == nil {
			select {
			case <-ctx.Done():
			case <-time.After(mediaArmPoll):
			}
			continue
		}
		pkt.Payload = pkt.Payload[:0]
		if _, err := reader.Reader().ReadRTP(buf, &pkt); err != nil {
			if ctx.Err() == nil && errors.Is(err, os.ErrDeadlineExceeded) {
				continue
			}
			return
		}
		if echo {
			_ = e.RtpWriter().Writer().WriteRTP(&pkt)
		}
	}
}

const allowedLoss = 5

func checkSentAndReceived(readStats *media.RTPReadStats, writeStats *media.RTPWriteStats) bool {
	return readStats.PacketsCount+allowedLoss >= writeStats.PacketsCount
}

// waitUasEchoResponse returns once e has read back as many packets as it
// wrote, allowedLoss aside. The RTP counters have no signal, so it samples
// them every echoPoll; a ctx that ends first reports the counts.
func waitUasEchoResponse(ctx context.Context, e endpoint.Endpoint) error {
	ticker := time.NewTicker(echoPoll)
	defer ticker.Stop()
	for {
		readStats := e.RTPSession().ReadStats()
		writeStats := e.RTPSession().WriteStats()
		equals := checkSentAndReceived(&readStats, &writeStats)
		if ctx.Err() != nil {
			if !equals {
				return fmt.Errorf("[echo-test] Packets mismatch. Sent: %d, received: %d", writeStats.PacketsCount, readStats.PacketsCount)
			}
			return errors.New("[echo-test]: parent context was canceled")
		}
		if equals {
			return nil
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
}

// mediaOp is one media step in flight: its echo readers, its recorders and
// the files they write.
type mediaOp struct {
	r    *Runner
	step types.Step
	mc   *types.MediaConfig
	// echoReaders are the endpoints echo mode reads; a second reader would
	// steal their packets.
	echoReaders map[string]bool
	echoModeEP  endpoint.Endpoint
	recordings  []recordJob
}

// recordJob is one recorder of a media step.
type recordJob struct {
	ep   endpoint.Endpoint
	name string
	file string
	// verify compares the recording with reference; otherwise it only
	// drives RTP reads.
	verify    bool
	reference string
}

// playJob is one playback of a media step.
type playJob struct {
	ep   endpoint.Endpoint
	file string
	name string
}

// verifyJob compares a recording with the reference its peer played.
type verifyJob struct {
	name, recorded, reference string
}

// executeMedia triggers playback and/or recording on the appropriate
// endpoints, then optionally compares the recorded audio against the
// reference file using normalized cross-correlation.
func (r *Runner) executeMedia(ctx context.Context, step types.Step, start time.Time) report.StepResult {
	sr := report.StepResult{Index: step.Index, Label: stepLabel(step), IsMedia: true}

	if step.Media == nil {
		sr.Passed = true
		sr.Duration = time.Since(start)
		return sr
	}
	m := &mediaOp{r: r, step: step, mc: step.Media, echoReaders: map[string]bool{}}
	fail := func(err error) report.StepResult {
		sr.Error = err
		sr.Duration = time.Since(start)
		return sr
	}

	if err := m.awaitMedia(ctx); err != nil {
		return fail(err)
	}
	if m.mc.EchoMode {
		// The readers end with the step.
		defer m.startEcho(ctx)()
	}
	if err := m.planRecordings(); err != nil {
		return fail(err)
	}
	// Every exit discards: a successful run has already stopped, scored and
	// removed its recordings, so the discard is then a no-op.
	defer m.discardRecordings()
	if err := m.startRecordings(ctx); err != nil {
		return fail(err)
	}
	end, err := m.playAll(ctx)
	if err != nil {
		return fail(err)
	}

	// DTMF goes out after the audio, per participant, so the digits land on
	// the same stream the far end is already receiving.
	for name, digits := range m.mc.DTMF {
		ep, ok := r.endpoints[name]
		if !ok {
			continue
		}
		if err := ep.SendDTMF(ctx, digits); err != nil {
			return fail(fmt.Errorf("dtmf on %q: %w", name, err))
		}
	}
	if len(m.mc.DTMF) > 0 {
		r.awaitDTMF(ctx, step, m.mc, time.Until(start.Add(stepTimeout(step))))
		end = time.Now()
	}

	// The gaps close after the tail, so the pump has read what the senders
	// wrote late after a stall.
	m.drain(ctx)
	r.mediaEnd = end
	r.takeGaps(step, end)
	// Before the recordings are verified, which takes as long as they are:
	// a frames window keeps apart only the packets of the last few seconds.
	r.takeFrames(step)

	score, err := m.stopAndVerify()
	sr.AudioScore = score
	if err != nil {
		return fail(err)
	}

	sr.Passed = true
	sr.Duration = time.Since(start)
	return sr
}

// awaitMedia waits for media on every controlled endpoint of the step. A
// WebRTC endpoint arms RTP after the ACK, once ICE and the DTLS-SRTP
// handshake settle, and echo readers, players, recorders and the assertion
// snapshot must not touch it before; a plain RTP endpoint returns at once.
// Bounded by the step timeout so a peer that never handshakes fails here
// with the reason. RTP-reading assertions may resolve to endpoints beyond
// From and To (an unscoped `both`); their recorders need them ready too.
func (m *mediaOp) awaitMedia(ctx context.Context) error {
	awaited := []string{m.step.From, m.step.To}
	for _, ma := range m.mc.Assertions {
		if readsRTP(ma) {
			for _, name := range m.r.assertionTargets(m.step, ma) {
				if !slices.Contains(awaited, name) {
					awaited = append(awaited, name)
				}
			}
		}
	}
	waitCtx, cancelWait := context.WithTimeout(ctx, stepTimeout(m.step))
	defer cancelWait()
	for _, name := range awaited {
		ep, ok := m.r.endpoints[name]
		if !ok {
			continue
		}
		if err := ep.AwaitMedia(waitCtx); err != nil {
			return fmt.Errorf("media on %q: %w", name, err)
		}
		// The participant's first-200 ms window starts once its own media is
		// ready, before playback: an ICE leg can take longer than the window
		// to connect, and a slow leg does not move another's. Only the step's
		// own collectors: a step with no assertions installs none.
		if c, ok := m.r.lastMediaCollectors[name]; ok && len(m.mc.Assertions) > 0 {
			c.StartWindow()
		}
	}
	return nil
}

// drain lets the far end's last packets land before a step's recorders and
// collectors stop. A step that judges its media collects for mediaTail
// more: RTCP, comfort noise and late RTP have no end signal. A recording to
// verify waits verifyTail, since its last play reaches the recorder as late
// as the path and the far end's buffering hold it. A step that judges
// nothing stops at once, and a cancelled run stops waiting.
func (m *mediaOp) drain(ctx context.Context) {
	t := time.NewTimer(m.tail())
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}

// tail is how long drain waits: verifyTail with a recording to verify,
// mediaTail for other judged media, nothing otherwise. Diagnostic media (a
// benchmark's sample) keeps mediaTail, so a verify adds no call latency.
func (m *mediaOp) tail() time.Duration {
	switch {
	case m.verifies() && !m.r.mediaDiagnostic:
		return verifyTail
	case m.judges():
		return mediaTail
	}
	return 0
}

// judges reports a step that judges its media: media assertions, or a
// recording to verify.
func (m *mediaOp) judges() bool {
	return len(m.mc.Assertions) > 0 || m.verifies()
}

// verifies reports a step with a recording to verify.
func (m *mediaOp) verifies() bool {
	return slices.ContainsFunc(m.recordings, func(rj recordJob) bool { return rj.verify })
}

// startEcho starts the echo readers: step.To echoes what it receives and
// step.From reads. The returned func ends them.
func (m *mediaOp) startEcho(ctx context.Context) (stop func()) {
	echoCtx, cancelEcho := context.WithCancel(ctx)
	var echoes sync.WaitGroup
	for name, echo := range map[string]bool{m.step.From: false, m.step.To: true} {
		ep, ok := m.r.endpoints[name]
		if !ok {
			continue
		}
		if !echo {
			m.echoModeEP = ep
		}
		m.echoReaders[name] = true
		// Opened here, not in the reader, so playback never starts first.
		release := ep.ReceiveRTP()
		echoes.Go(func() {
			defer release()
			echoRTP(echoCtx, ep, echo)
		})
	}
	return func() {
		cancelEcho()
		echoes.Wait()
	}
}

// planRecordings validates the @media.play participants and builds the
// recorders. For verify, the compared side(s): step.To is the primary,
// compared with the legacy single PlayFile; verify=both records both sides
// so each endpoint actively reads its RTP socket, as the observer only fires
// through the read path. Then a discard recorder on every participant whose
// assertions read RTP, or nothing reads it and the collector sees nothing.
// Validation comes first so the error path starts no recorder.
func (m *mediaOp) planRecordings() error {
	for name := range m.mc.PlayFiles {
		if _, ok := m.r.endpoints[name]; !ok && !m.r.otherRole(name) {
			return fmt.Errorf("playback: unknown participant %q in @media.play", name)
		}
	}
	step, mc := m.step, m.mc
	for _, side := range mediapkg.VerifySides(step) {
		if ep, ok := m.r.endpoints[side.Name]; ok {
			m.recordings = append(m.recordings, recordJob{ep: ep, name: side.Name, verify: true, reference: mediapkg.Reference(mc, side)})
		}
	}
	for _, ma := range mc.Assertions {
		if !readsRTP(ma) {
			continue
		}
		for _, name := range m.r.assertionTargets(step, ma) {
			ep, ok := m.r.endpoints[name]
			if !ok || m.echoReaders[name] {
				continue
			}
			if !slices.ContainsFunc(m.recordings, func(rj recordJob) bool { return rj.name == name }) {
				m.recordings = append(m.recordings, recordJob{ep: ep, name: name})
			}
		}
	}
	return nil
}

// startRecordings starts every recorder before playback so each captures
// every packet. An endpoint arms its RTP session when the ACK lands, in its
// receive handler, concurrently with the runner moving on to this step, so a
// media step right after an ACK step races that handler: the first attempt
// retries briefly instead of demanding the endpoint already be armed.
func (m *mediaOp) startRecordings(ctx context.Context) error {
	for i := range m.recordings {
		rj := &m.recordings[i]
		f, err := os.CreateTemp("", fmt.Sprintf("sipmaid-recording-%d-%s-*.wav", m.step.Index, rj.name))
		if err != nil {
			return fmt.Errorf("start recording on %q: %w", rj.name, err)
		}
		rj.file = f.Name()
		_ = f.Close()
		err = rj.ep.RecordAudio(ctx, rj.file)
		if errors.Is(err, endpoint.ErrRTPNotInitialized) {
			err = retryUntil(ctx, mediaArmTimeout, mediaArmPoll, isRTPNotReady, func() error {
				return rj.ep.RecordAudio(ctx, rj.file)
			})
		}
		if err != nil {
			return fmt.Errorf("start recording on %q: %w", rj.name, err)
		}
	}
	return nil
}

// discardRecordings stops every recorder started for this step and removes
// its file, so a failed step leaves no open WAVs behind.
func (m *mediaOp) discardRecordings() {
	for _, rj := range m.recordings {
		if rj.file == "" {
			continue
		}
		if recPath, err := rj.ep.StopRecording(); err == nil && recPath != "" {
			_ = os.Remove(recPath)
		}
		_ = os.Remove(rj.file)
	}
}

// playAll plays the step's files in parallel: PlayFile (`@media.play
// <file>`) from step.From, or any controlled endpoint without one, and
// PlayFiles (`@media.play <participant>=<file>`) on each named endpoint;
// both fire when both are set. Each PlayAudio blocks for its file's
// duration, so running them sequentially would serialize directions; the
// first error cancels the rest. With no play the step waits out its
// duration (recording only). It returns when the media ended: the play
// window's deadline when it cut the plays, so a stall is not silence.
func (m *mediaOp) playAll(ctx context.Context) (time.Time, error) {
	step, mc := m.step, m.mc
	var plays []playJob
	if mc.PlayFile != "" {
		playEP, ok := m.r.endpoints[step.From]
		if !ok && !m.r.otherRole(step.From) {
			for _, ep := range m.r.endpoints {
				playEP = ep
				break
			}
		}
		if playEP != nil {
			plays = append(plays, playJob{ep: playEP, file: mc.PlayFile, name: step.From})
		}
	}
	for participantName, file := range mc.PlayFiles {
		// planRecordings validated the names: a missing one is another role's.
		if ep, ok := m.r.endpoints[participantName]; ok {
			plays = append(plays, playJob{ep: ep, file: file, name: participantName})
		}
	}

	if len(plays) == 0 {
		if mc.Duration > 0 {
			select {
			case <-time.After(mc.Duration):
			case <-ctx.Done():
			}
		}
		return time.Now(), nil
	}
	mediaCtx := ctx
	if mc.Duration > 0 {
		var cancel context.CancelFunc
		mediaCtx, cancel = context.WithTimeout(ctx, mediaWindow(mc.Duration))
		defer cancel()
	}
	playCtx, cancelPlays := context.WithCancel(mediaCtx)
	defer cancelPlays()
	var wg sync.WaitGroup
	errCh := make(chan error, len(plays))
	for _, p := range plays {
		wg.Go(func() { m.play(playCtx, p, cancelPlays, errCh) })
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			return time.Time{}, err
		}
	}
	end := time.Now()
	if deadline, ok := mediaCtx.Deadline(); ok && deadline.Before(end) {
		end = deadline
	}
	return end, nil
}

// play runs one playback job as one endpoint playback; an error goes to errCh
// and cancels the sibling plays.
func (m *mediaOp) play(playCtx context.Context, p playJob, cancelPlays context.CancelFunc, errCh chan<- error) {
	playback := playbackOf(m.mc)
	playback.Hold = slices.Contains(m.mc.Hold, p.name)
	err := p.ep.PlayAudio(playCtx, p.file, playback)
	// A playback-only endpoint arms RTP when the ACK lands and gets no readiness
	// wait: retry readiness errors only, before anything was sent.
	if errors.Is(err, endpoint.ErrRTPNotInitialized) && playCtx.Err() == nil {
		err = retryUntil(playCtx, mediaArmTimeout, mediaArmPoll, isRTPNotReady, func() error {
			return p.ep.PlayAudio(playCtx, p.file, playback)
		})
	}
	// After cancellation an error is noise, except a readiness error that never
	// cleared: that step played nothing.
	if err != nil && (playCtx.Err() == nil || errors.Is(err, endpoint.ErrRTPNotInitialized)) {
		errCh <- fmt.Errorf("playback on %q: %w", p.name, err)
		cancelPlays()
		return
	}

	// echo mode check is disabled for repeated plays
	if m.echoModeEP != nil && m.mc.EchoMode && m.mc.PlayCount <= 1 {
		if err := waitUasEchoResponse(playCtx, m.echoModeEP); err != nil {
			errCh <- fmt.Errorf("[echo-test] error %q: %w", p.name, err)
		}
	}
}

// stopAndVerify stops the recorders and compares each verified recording
// with its reference (media.Reference). An Opus reference compares
// through the WAV beside it (tone-1khz.opus → tone-1khz.wav), as Opus is not
// decoded here; a verified recording with no reference, or on a leg that
// negotiated Opus (the recorder decodes G.711 only), fails. Every recording
// is scored and every file removed before judging, so a failing first
// comparison leaves nothing behind. It returns the lowest score.
func (m *mediaOp) stopAndVerify() (float64, error) {
	mc := m.mc
	var verifies []verifyJob
	var verifyErr error
	for _, rj := range m.recordings {
		recPath, err := rj.ep.StopRecording()
		if err != nil {
			return 0, fmt.Errorf("stop recording on %q: %w", rj.name, err)
		}
		if recPath == "" {
			continue
		}
		if !rj.verify {
			_ = os.Remove(recPath)
			continue
		}
		reference, err := comparable(rj)
		if err != nil {
			_ = os.Remove(recPath)
			if verifyErr == nil {
				verifyErr = err
			}
			continue
		}
		verifies = append(verifies, verifyJob{name: rj.name, recorded: recPath, reference: reference})
	}

	threshold := verifyMinOf(mc)
	playback := playbackOf(mc)
	if mc.Duration > 0 {
		playback.Window = mediaWindow(mc.Duration)
	}
	var score float64
	for _, vj := range verifies {
		s, err := audio.CompareWAVFiles(vj.reference, vj.recorded, playback)
		switch {
		case verifyErr != nil:
		case err != nil:
			verifyErr = fmt.Errorf("audio comparison on %q: %w", vj.name, err)
		case s < threshold:
			verifyErr = fmt.Errorf("audio match on %q %.2f below threshold %.2f (reference %s)", vj.name, s, threshold, vj.reference)
		}
		if err == nil && (score == 0 || s < score) {
			score = s
		}
	}
	for _, vj := range verifies {
		_ = os.Remove(vj.recorded)
	}
	return score, verifyErr
}

// comparable is the G.711 WAV rj's recording compares with, or why there
// is none.
func comparable(rj recordJob) (string, error) {
	reference := rj.reference
	if reference == "" {
		return "", fmt.Errorf("verify %q: nothing to compare with: no participant plays it a file; name what it hears with @media.expect %s=<file>", rj.name, rj.name)
	}
	if strings.HasSuffix(strings.ToLower(reference), ".opus") {
		reference = reference[:len(reference)-len(".opus")] + ".wav"
		if _, err := os.Stat(reference); err != nil {
			return "", fmt.Errorf("verify %q: %s has no WAV beside it to compare with", rj.name, rj.reference)
		}
	}
	if codec := rj.ep.NegotiatedCodec(); !decodable(codec) {
		return "", fmt.Errorf("verify %q: the leg negotiated %s, and the recorder decodes G.711 and G.722 only", rj.name, codec)
	}
	return reference, nil
}

// bothTargets resolves "both" on a media step into controlled endpoint
// names: the step's From and To when a Note scoped them, else the active
// dialog's participants, else nothing. Collectors and recordings use this
// as is, so an unscoped step with no dialog attaches nothing and its checks
// fail visibly instead of quietly reading every endpoint. DUT participants
// are never targets. The dialog's participants come from a map and are
// sorted, so cross-leg labels do not flip between runs.
func (r *Runner) bothTargets(step types.Step) []string {
	targets := []string{step.From, step.To}
	if step.From == "" || step.To == "" {
		targets = nil
		if participants, ok := r.dialogParticipants[r.dm.ActiveName()]; ok && len(participants) > 0 {
			for name := range participants {
				targets = append(targets, name)
			}
			slices.Sort(targets)
		}
	}
	var out []string
	for _, p := range targets {
		if _, ok := r.endpoints[p]; ok {
			out = append(out, p)
		}
	}
	return out
}

// propertyTargets is bothTargets for property assertions and the DTMF wait:
// a property reads endpoint state, which costs nothing, so an unscoped step
// with no dialog covers every controlled endpoint rather than passing over
// none. A step a Note scoped stays scoped, even to no controlled endpoint.
func (r *Runner) propertyTargets(step types.Step) []string {
	out := r.bothTargets(step)
	if len(out) > 0 || (step.From != "" && step.To != "") {
		return out
	}
	out = make([]string, 0, len(r.endpoints))
	for name := range r.endpoints {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

// evaluateMediaProperty checks a participant's endpoint for SDP/media state
// and returns the assertion result. When participant is "both", it evaluates
// the property against both endpoints in the media step and fails if either fails.
func (r *Runner) evaluateMediaProperty(participant, key, expected string, step types.Step) assertpkg.Result {
	rule := types.AssertRule{
		Domain:   types.AssertMedia,
		Subject:  key,
		Operator: types.AssertEquals,
		Value:    expected,
	}

	if key == "onset" {
		return r.evaluateOnset(participant, expected, step)
	}
	if participant == "both" {
		targets := r.propertyTargets(step)
		if len(targets) == 0 {
			return assertpkg.Result{Rule: rule, Passed: false, Error: `no controlled participants for "both": scope the step with a Note or precede it with a dialog`}
		}
		for _, p := range targets {
			ar := r.evaluateMediaPropertyForEndpoint(p, key, expected)
			if !ar.Passed {
				ar.Rule = rule
				return ar
			}
		}
		return assertpkg.Result{Rule: rule, Passed: true, Actual: "all participants checked"}
	}

	ar := r.evaluateMediaPropertyForEndpoint(participant, key, expected)
	ar.Rule = rule
	return ar
}

// evaluateOnset checks onset for participant (or both legs): each leg's
// first heard sound against the other leg's first sent.
func (r *Runner) evaluateOnset(participant, bound string, step types.Step) assertpkg.Result {
	legs := []string{participant}
	if participant == "both" {
		legs = []string{step.From, step.To}
	}
	var res assertpkg.Result
	for _, leg := range legs {
		peer := step.From
		if leg == step.From {
			peer = step.To
		}
		if res = mediapkg.EvaluateOnset(bound, r.getCollectorStats(leg), r.getCollectorStats(peer)); !res.Passed {
			res.Error = leg + ": " + res.Error
			return res
		}
	}
	return res
}

// evaluateMediaPropertyForEndpoint checks a single endpoint's SDP/media state.
func (r *Runner) evaluateMediaPropertyForEndpoint(participant, key, expected string) assertpkg.Result {
	rule := types.AssertRule{Domain: types.AssertMedia, Subject: key, Operator: types.AssertEquals, Value: expected}
	switch key {
	case "rtp_continuous":
		return mediapkg.EvaluateContinuity(expected, r.contWindow[participant])
	case "rtp_max_gap":
		return mediapkg.EvaluateMaxGap(expected, r.gapWindow[participant])
	case "level_steady":
		return mediapkg.EvaluateLevelSteady(expected, r.getCollectorStats(participant))
	}

	ep, ok := r.endpoints[participant]
	if !ok {
		return assertpkg.Result{Rule: rule, Passed: false, Error: fmt.Sprintf("participant %q not found", participant)}
	}

	// Prefer the negotiated SDP (set during INVITE/200 OK exchange) over
	// LastReceivedBody which may be an ACK with no body.
	// Normalized to the SDP part up front: a multipart body would
	// otherwise be line-scanned across MIME boundaries.
	body := ep.RemoteNegotiatedSDP()
	if body == nil {
		body = sipmime.SDPFromBody(headerValue(ep.LastReceivedHeaders(), "Content-Type"), ep.LastReceivedBody())
	}
	if body == nil {
		body = sipmime.SDPFromBody(headerValue(ep.LastSentHeaders(), "Content-Type"), ep.LastSentBody())
	}

	switch key {
	case "rtp_codec":
		recv, sent := rtpCodecTables(ep, expected)
		return mediapkg.EvaluateRTPCodec(expected, r.getCollectorStats(participant), recv, sent)
	case "srtp":
		switch expected {
		case "sdes":
			sdpRule := types.AssertRule{Domain: types.AssertSDP, Subject: "crypto", Operator: types.AssertPresent}
			return assertpkg.EvaluateSDP(sdpRule, body)
		case "dtls":
			// Endpoint state, not SDP: a fingerprint in the answer says
			// nothing about whether the handshake keyed SRTP.
			st := ep.WebRTCState()
			switch {
			case st.Err != nil:
				return assertpkg.Result{Rule: rule, Passed: false, Actual: "error", Error: st.Err.Error()}
			case !st.DTLSDone:
				return assertpkg.Result{Rule: rule, Passed: false, Actual: "handshake not completed (ICE " + st.ICE + ")", Error: "DTLS-SRTP handshake did not complete"}
			}
			return assertpkg.Result{Rule: rule, Passed: true, Actual: "dtls"}
		}
		return assertpkg.Result{Rule: rule, Passed: false, Error: fmt.Sprintf("unknown srtp value %q (sdes, dtls)", expected)}
	case "dtmf":
		return mediapkg.EvaluateDTMFDigits(r.getCollectorStats(participant), expected)
	case "ice":
		st := ep.WebRTCState()
		if expected != "connected" {
			return assertpkg.Result{Rule: rule, Passed: false, Error: fmt.Sprintf("unknown ice value %q (connected)", expected)}
		}
		switch {
		case st.Err != nil:
			return assertpkg.Result{Rule: rule, Passed: false, Actual: st.ICE, Error: st.Err.Error()}
		case !st.Connected:
			return assertpkg.Result{Rule: rule, Passed: false, Actual: st.ICE, Error: "ICE did not connect"}
		}
		return assertpkg.Result{Rule: rule, Passed: true, Actual: st.ICE}
	case "crypto":
		sdpRule := types.AssertRule{Domain: types.AssertSDP, Subject: "crypto", Operator: types.AssertEquals, Value: expected}
		return assertpkg.EvaluateSDP(sdpRule, body)
	case "rtp":
		if expected == "plain" {
			sdpRule := types.AssertRule{Domain: types.AssertSDP, Subject: "crypto", Operator: types.AssertAbsent}
			return assertpkg.EvaluateSDP(sdpRule, body)
		}
		return assertpkg.Result{Rule: rule, Passed: true, Actual: expected}
	case "codec":
		sdpRule := types.AssertRule{Domain: types.AssertSDP, Subject: "codec", Operator: types.AssertContains, Value: expected}
		return assertpkg.EvaluateSDP(sdpRule, body)
	default:
		return assertpkg.Result{Rule: rule, Passed: false, Error: fmt.Sprintf("unknown media property %q", key)}
	}
}

// cleanupDialogs ends the calls left without a final response
// (endUnanswered), then sends a best-effort BYE on dialogs in an
// established, BYE-able phase (Answered/Held/Updating) and waits for
// their finals, byeFinalCeiling at most. See cleanupEligible for the
// exact set and why Answering / Ending / terminal / pre-establishment
// phases are excluded.
//
// The BYE is built with step.From = sender endpoint name and
// step.To = ds.PeerName (captured at the originating INVITE).
// Endpoints without a captured peer (UAS-only legs) are skipped —
// BYE from one side is sufficient to terminate the dialog.
func (r *Runner) cleanupDialogs() {
	cleanupCtx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()

	r.endUnanswered(cleanupCtx)

	var byes []sentBye
	for name, ep := range r.endpoints {
		dm := ep.DialogManager()
		if dm == nil {
			continue
		}
		// Every dialog, not just the active one: a consultative
		// transfer has several. One with an open refer subscription
		// waits, bounded, for its NOTIFY-terminated before the BYE.
		for _, ds := range dm.AllDialogs() {
			if !cleanupEligible(ds) {
				continue
			}
			if ds.HasOpenSubscription("refer") {
				waitForSubscriptionTermination(cleanupCtx, ds, "refer", referNotifyWait)
			}
			peerName := ds.Identity().PeerName
			if peerName == "" {
				continue
			}
			// step.Dialog scopes matchMsg response routing so the
			// 200 to this BYE lands on this dialog and not a sibling.
			ep.SetDialog(ds.Name)
			byeStep := types.Step{
				Method: "BYE",
				Type:   types.StepTypeSend,
				From:   name,
				To:     peerName,
				Dialog: ds.Name,
			}
			if ep.Send(cleanupCtx, byeStep) == nil {
				byes = append(byes, sentBye{ep: ep, req: ep.LastRequestCopy(true)})
			}
		}
	}
	// Each BYE's final response lands before the endpoints stop.
	finals, cancelFinals := context.WithTimeout(cleanupCtx, byeFinalCeiling)
	defer cancelFinals()
	for _, b := range byes {
		_ = b.ep.AwaitFinal(finals, b.req)
	}
}

// endUnanswered ends the calls a scenario left without a final response,
// as when it fails during early media. Left alone, the far end keeps the
// call until its own timeout and then sends its CANCEL or final response to
// these ports, into whichever scenario binds them next. The callee answers
// 480 first, which through a DUT ends both legs; the caller CANCELs only
// what that 480 did not end. Each wait is byeFinalCeiling at most.
func (r *Runner) endUnanswered(ctx context.Context) {
	type pending struct {
		name string
		ep   endpoint.Endpoint
		ds   *dialog.State
	}
	var callers []pending
	rejected := false
	for name, ep := range r.endpoints {
		dm := ep.DialogManager()
		if dm == nil {
			continue
		}
		for _, ds := range dm.AllDialogs() {
			switch {
			case ds.CurrentRole() == dialog.RoleUAS && ds.CurrentPhase() == dialog.PhaseRinging:
				ep.SetDialog(ds.Name)
				step := types.Step{Type: types.StepTypeResponse, From: name, StatusCode: 480,
					ExpectedCSeqMethod: "INVITE", Dialog: ds.Name}
				if ep.Send(ctx, step) == nil {
					rejected = true
				}
			case ds.CurrentRole() == dialog.RoleUAC && ds.Identity().PeerName != "" && callerPending(ds.CurrentPhase()):
				callers = append(callers, pending{name, ep, ds})
			}
		}
	}
	settled := func(ds *dialog.State) bool {
		p := ds.CurrentPhase()
		return !callerPending(p) && p != dialog.PhaseCancelling
	}
	wait := func() {
		finals, cancel := context.WithTimeout(ctx, byeFinalCeiling)
		defer cancel()
		for _, c := range callers {
			_ = c.ds.WaitForCondition(finals, func() bool { return settled(c.ds) })
		}
	}
	if len(callers) == 0 {
		return
	}
	if rejected {
		wait()
	}
	cancelled := false
	for _, c := range callers {
		if settled(c.ds) {
			continue
		}
		c.ep.SetDialog(c.ds.Name)
		step := types.Step{Type: types.StepTypeSend, Method: "CANCEL", From: c.name, To: c.ds.Identity().PeerName, Dialog: c.ds.Name}
		if c.ep.Send(ctx, step) == nil {
			cancelled = true
		}
	}
	if cancelled {
		wait()
	}
}

// callerPending reports whether a caller's INVITE has no final response yet.
func callerPending(p dialog.Phase) bool {
	switch p {
	case dialog.PhaseDialing, dialog.PhaseTrying, dialog.PhaseRinging, dialog.PhaseEarly:
		return true
	}
	return false
}

// sentBye is a cleanup BYE whose final response cleanup waits for.
type sentBye struct {
	ep  endpoint.Endpoint
	req endpoint.RequestCopy
}

// waitForSubscriptionTermination waits for ds's subscription to the event
// package to terminate, for at most ceiling within ctx.
func waitForSubscriptionTermination(ctx context.Context, ds *dialog.State, event string, ceiling time.Duration) {
	if ds == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, ceiling)
	defer cancel()
	_ = ds.WaitForCondition(ctx, func() bool { return !ds.HasOpenSubscription(event) })
}

// cleanupEligible reports whether a dialog needs a cleanup BYE.
//
// PhaseAnswering is intentionally excluded: the ACK hasn't completed
// yet (RFC 3261 §13.2.2.4 — UAC must ACK before sending in-dialog
// requests; UAS must observe ACK before considering the dialog
// confirmed). A cleanup BYE before ACK is not the right recovery
// path; the cleanup pass would need to be role-aware to first ACK
// then BYE.
//
// PhaseEnding is also excluded: a BYE is already in flight there;
// sending another from cleanup is a protocol error.
func cleanupEligible(ds *dialog.State) bool {
	switch ds.CurrentPhase() {
	case dialog.PhaseAnswered,
		dialog.PhaseHeld,
		dialog.PhaseUpdating:
		return true
	default:
		return false
	}
}

// resolveStep resolves {dialog.*} and variable patterns in step headers,
// body, structured body content, and assertion values.
func (r *Runner) resolveStep(step types.Step) types.Step {
	resolved := step

	// Assertion values go through variables only — never resolveDialogRefs.
	// Assertion regexes legitimately contain brace quantifiers like {2,}, and
	// resolveDialogRefs logs "warning: unresolved variable {2,}" for each one.
	// Variables.Resolve is whitelist-based (it substitutes only keys present in
	// the map), so a quantifier passes through untouched.
	if r.vars != nil && len(step.Assertions) > 0 {
		rules := make([]types.AssertRule, len(step.Assertions))
		copy(rules, step.Assertions)
		for i := range rules {
			rules[i].Value = r.vars.Resolve(rules[i].Value)
		}
		resolved.Assertions = rules
	}

	dm := r.dialogsOf(step.From)
	if dm == nil {
		return resolved
	}
	if len(step.Headers) > 0 {
		resolved.Headers = make(map[string]string, len(step.Headers))
		for k, v := range step.Headers {
			resolved.Headers[k] = r.resolveDialogRefs(dm, v)
		}
	}
	if step.StructuredBody != nil && (step.StructuredBody.Content != "" || len(step.StructuredBody.Parts) > 0) {
		sb := *step.StructuredBody
		sb.Content = r.resolveDialogRefs(dm, sb.Content)
		if len(sb.Parts) > 0 {
			parts := make([]types.BodyPart, len(sb.Parts))
			for i, p := range sb.Parts {
				p.Content = r.resolveDialogRefs(dm, p.Content)
				p.CID = r.resolveDialogRefs(dm, p.CID)
				p.File = r.resolveDialogRefs(dm, p.File)
				p.ContentType = r.resolveDialogRefs(dm, p.ContentType)
				p.Disposition = r.resolveDialogRefs(dm, p.Disposition)
				parts[i] = p
			}
			sb.Parts = parts
		}
		resolved.StructuredBody = &sb
	}
	return resolved
}

// dialogsOf is the dialog manager a step's {dialog.name.field} references
// resolve against: the sending participant's, which holds its dialogs'
// Call-IDs and tags, else the runner's, which tracks the names only.
func (r *Runner) dialogsOf(participant string) *dialog.Manager {
	if ep, ok := r.endpoints[participant]; ok {
		if dm := ep.DialogManager(); dm != nil {
			return dm
		}
	}
	return r.dm
}

// resolveDialogRefs replaces {var} and {dialog.name.field} patterns in a
// string: the setup variables first, then the dialog fields from dm. A
// reference neither resolves is logged, except a {msg.…} one, which resolves
// per message.
func (r *Runner) resolveDialogRefs(dm *dialog.Manager, s string) string {
	if r.vars != nil {
		s = r.vars.Resolve(s)
	}
	return variables.Substitute(s, func(name string) (string, bool) {
		switch {
		case strings.HasPrefix(name, "dialog."):
			return dm.Resolve(name), true
		case !strings.HasPrefix(name, "msg."):
			log.Printf("warning: unresolved variable {%s}", name)
		}
		return "", false
	})
}

// decodable reports a codec the WAV recorder and the collector decode:
// G.711, and G.722, which the call decodes once per stream. Unknown ("")
// counts as G.711, since every pre-existing scenario negotiates it.
func decodable(codec string) bool {
	switch strings.ToUpper(codec) {
	case "", "PCMU", "PCMA", "G722":
		return true
	}
	return false
}

// headerValue reads a header from a possibly-nil header map.
func headerValue(headers map[string]string, name string) string {
	v, _ := assertpkg.HeaderValue(headers, name)
	return v
}

// sdpKey names a direction on a dialog: what From sends To.
type sdpKey struct{ dialog, from, to string }

// sdpBody is a message's body with the Content-Type to read it by.
type sdpBody struct {
	contentType string
	body        []byte
}

// sdpKeyOf keys step's direction on the active dialog. Steps before any
// @dialog run in the implicit "default", the dialog `@dialog default` names.
func (r *Runner) sdpKeyOf(step types.Step) sdpKey {
	return sdpKey{dialog: cmp.Or(r.dm.ActiveName(), "default"), from: step.From, to: step.To}
}

// rememberSDP keeps the SDP a message step carried, by direction and
// dialog. A message without a body leaves the last one in place, as does an
// error response: the session stays as it was (RFC 3261 §14.1).
func (r *Runner) rememberSDP(step types.Step) {
	if step.StatusCode >= 300 {
		return
	}
	headers, body := r.getAssertionContext(step)
	ct := headerValue(headers, "Content-Type")
	if sipmime.SDPFromBody(ct, body) == nil {
		return
	}
	r.lastSDP[r.sdpKeyOf(step)] = sdpBody{contentType: ct, body: slices.Clone(body)}
}

// getAssertionContext returns the headers and body to evaluate assertions
// against for a given step: a controlled receiver's last received message,
// else the controlled sender's last sent one. A request between two
// controlled endpoints is never consumed by the receiver, so it reads the
// sender's.
func (r *Runner) getAssertionContext(step types.Step) (map[string]string, []byte) {
	if from, ok := r.endpoints[step.From]; ok && step.Type == types.StepTypeSend {
		if _, ok := r.endpoints[step.To]; ok {
			return from.LastSentHeaders(), from.LastSentBody()
		}
	}
	if ep, ok := r.endpoints[step.To]; ok {
		return ep.LastReceivedHeaders(), ep.LastReceivedBody()
	}
	// If sender is controlled and receiver is DUT, use sender's last sent message.
	if ep, ok := r.endpoints[step.From]; ok {
		return ep.LastSentHeaders(), ep.LastSentBody()
	}
	return nil, nil
}

// getTransportContext returns the TLS context for a step from the same side
// getAssertionContext reads.
func (r *Runner) getTransportContext(step types.Step) endpoint.TransportContext {
	if from, ok := r.endpoints[step.From]; ok && step.Type == types.StepTypeSend {
		if _, ok := r.endpoints[step.To]; ok {
			return from.LastSentTransport()
		}
	}
	if ep, ok := r.endpoints[step.To]; ok {
		return ep.LastReceivedTransport()
	}
	if ep, ok := r.endpoints[step.From]; ok {
		return ep.LastSentTransport()
	}
	return endpoint.TransportContext{}
}

// applyCSeqPairing maintains the per-dialog request stack and stamps
// ExpectedCSeqMethod on response steps. Called during Run before
// executeStep so the stamped value travels with the resolved step
// into Expect/matchMsg. Behavior:
//
//   - INVITE/BYE/OPTIONS/etc. (StepTypeSend, non-ACK): push onto the
//     stack keyed on (active dialog, From, To).
//   - ACK (StepTypeSend): retires an INVITE whose final was already
//     paired; with none, pops an INVITE from the same stack. No
//     stamping needed on the ACK step.
//   - Response (StepTypeResponse): peek the REVERSE-direction stack
//     (active dialog, To, From). If non-empty, stamp the top method.
//     Final responses (≥200) pop after stamping; provisionals (1xx)
//     leave the request in place so the subsequent final pairs too.
//
// Scenarios that produce an orphan response (no prior request on the
// stack) leave step.ExpectedCSeqMethod = "" — validation is skipped
// for that step rather than failing loudly. This is the explicit v1
// limitation called out in the plan; the next iteration can promote
// it to a warning if scenarios benefit.
func (r *Runner) applyCSeqPairing(step *types.Step) {
	dlg := r.dm.ActiveName()
	switch step.Type {
	case types.StepTypeSend:
		if strings.EqualFold(step.Method, "ACK") {
			// ACK retires its corresponding INVITE. Only pop if
			// the top of the stack actually IS an INVITE — a stray
			// or test-malformed ACK must not poison the pairing
			// of an unrelated pending request (e.g. a BYE that
			// hasn't been answered yet).
			key := cseqKey{dialog: dlg, from: step.From, to: step.To}
			if r.finalsAwaitingAck[key] > 0 {
				r.finalsAwaitingAck[key]--
				return
			}
			r.cseqPopIfInvite(key)
			return
		}
		key := cseqKey{dialog: dlg, from: step.From, to: step.To}
		scope := requestScope{receiver: step.To, dialog: dlg, method: strings.ToUpper(step.Method)}
		r.requestsTo[scope]++
		r.cseqPending[key] = append(r.cseqPending[key], pendingRequest{method: step.Method, ordinal: r.requestsTo[scope]})
	case types.StepTypeResponse:
		key := cseqKey{dialog: dlg, from: step.To, to: step.From} // reverse
		stack := r.cseqPending[key]
		// A 487 answers the INVITE a CANCEL targeted (RFC 3261 §9.2). The
		// CANCEL's own 200 is often unscripted (a controlled UAS's
		// transaction layer sends it), so retire the CANCEL here.
		if n := len(stack); step.StatusCode == 487 && n >= 2 &&
			strings.EqualFold(stack[n-1].method, "CANCEL") && strings.EqualFold(stack[n-2].method, "INVITE") {
			stack = stack[:n-1]
			r.cseqPending[key] = stack
		}
		if len(stack) == 0 {
			return
		}
		top := stack[len(stack)-1]
		step.ExpectedCSeqMethod = top.method
		step.ExpectedRequestOrdinal = top.ordinal
		step.ExpectedRequestsSent = r.requestsTo[requestScope{receiver: step.From, dialog: dlg, method: strings.ToUpper(top.method)}]
		if step.StatusCode >= 200 {
			r.cseqPending[key] = stack[:len(stack)-1]
			if strings.EqualFold(step.ExpectedCSeqMethod, "INVITE") {
				r.finalsAwaitingAck[key]++
			}
		}
		// Stamp the dialog onto the resolved step so the wire-side
		// Call-ID scoping in Diago.matchMsg kicks in even for
		// manually-constructed TestDefinition values whose response
		// steps don't carry Dialog explicitly. The parser already
		// stamps step.Dialog on inherited Mermaid steps; this
		// closes the manual-construction parity gap.
		if step.Dialog == "" && dlg != "" {
			step.Dialog = dlg
		}
	}
}

// cseqPopIfInvite pops the top of the stack only when it is "INVITE".
// Used for ACK steps: ACK retires its corresponding INVITE, but a
// stray ACK must not retire an unrelated pending request such as a
// BYE awaiting its response. Safe on empty stacks.
func (r *Runner) cseqPopIfInvite(key cseqKey) {
	stack := r.cseqPending[key]
	if len(stack) == 0 {
		return
	}
	if !strings.EqualFold(stack[len(stack)-1].method, "INVITE") {
		return
	}
	r.cseqPending[key] = stack[:len(stack)-1]
}

// pendingRequest is an unanswered request step: its method and its
// ordinal among same-method requests to its receiver on its dialog.
type pendingRequest struct {
	method  string
	ordinal int
}

// requestScope keys requestsTo: ordinals count per receiver, dialog and
// method.
type requestScope struct {
	receiver, dialog, method string
}

// getSTIRResult returns the STIR/SHAKEN verification result for the
// endpoint that ran the inbound INVITE verification associated with
// this step. RFC 8224 Identity headers ride only on INVITE, so the
// only step types that can legitimately surface a STIR result are:
//
//   - INVITE request step (UAC->>UAS: INVITE) -> result on step.To (UAS).
//   - Response step whose CSeq method is INVITE -> result on step.From
//     (UAS, the responder that verified the earlier INVITE).
//
// For response steps we read the receiver's CSeq header per RFC 3261
// §8.1.1.5 — CSeq is mandatory on every SIP message and contains the
// method of the request being responded to ("1 INVITE", "2 BYE"). A
// response whose CSeq method is BYE/OPTIONS/etc. returns nil even if
// the endpoint still holds a STIR result from the earlier INVITE.
//
// Non-INVITE request steps (BYE/OPTIONS/etc.) also return nil — no
// STIR context is associated with them.
//
// No fall-through to the other endpoint: a UAC that received an
// unrelated INVITE earlier in the run might still carry a stale
// LastReceivedSTIR, and falling back to it would leak the wrong
// verification context.
func (r *Runner) getSTIRResult(step types.Step) *types.STIRResult {
	var target string
	switch {
	case step.Type == types.StepTypeResponse:
		// Use the CSeq header to figure out which request this
		// response is acknowledging — RFC 3261 §17.1.3 / §8.1.1.5.
		// Prefer the controlled receiver's LastReceivedHeaders; if
		// the receiver is a DUT (uncontrolled, not in r.endpoints),
		// fall back to the sender's LastSentHeaders — same fallback
		// pattern as getAssertionContext above.
		cseqHeader := ""
		if recv, ok := r.endpoints[step.To]; ok {
			cseqHeader = headerValue(recv.LastReceivedHeaders(), "CSeq")
		} else if sender, ok := r.endpoints[step.From]; ok {
			cseqHeader = headerValue(sender.LastSentHeaders(), "CSeq")
		}
		if assertpkg.CSeqMethod(cseqHeader) != "INVITE" {
			return nil
		}
		target = step.From
	case step.Type == types.StepTypeSend && strings.EqualFold(step.Method, "INVITE"):
		target = step.To
	default:
		// Non-INVITE request or media step: no STIR context.
		return nil
	}
	if ep, ok := r.endpoints[target]; ok {
		return ep.LastReceivedSTIR()
	}
	return nil
}

// stepTimeout returns the step's configured timeout, or the default of 5s.
func stepTimeout(step types.Step) time.Duration {
	if step.Timeout > 0 {
		return step.Timeout
	}
	return defaultStepTimeout
}

// stepLabel returns a human-readable label for a step, e.g. "UAC -> UAS: INVITE".
// For media steps it uses the step's Label field (e.g. "RTP Media").
func stepLabel(step types.Step) string {
	if step.Type == types.StepTypeMedia && step.Label != "" {
		return step.Label
	}
	method := step.Method
	if step.StatusCode != 0 {
		method = fmt.Sprintf("%d %s", step.StatusCode, step.Method)
	}
	label := fmt.Sprintf("%s -> %s: %s", step.From, step.To, method)
	if step.Retransmit {
		label += " (retransmit)"
	}
	return label
}

// getCollectorStats returns the Stats snapshot for the named participant from
// the most recently created set of media collectors. If no collector exists for
// the participant, an empty Stats with the participant name is returned.
//
// The snapshot gains the RTCP-mux markers of the endpoint's sticky
// Local/RemoteNegotiatedSDP, which the wire-level Collector never sees;
// the sticky bodies survive the ACK that follows the O/A exchange.
func (r *Runner) getCollectorStats(participant string) mediapkg.Stats {
	var stats mediapkg.Stats
	if r.lastMediaCollectors != nil {
		if c, ok := r.lastMediaCollectors[participant]; ok {
			// The types the call settled on, a delayed offer's with its ACK.
			if ep, ok := r.endpoints[participant]; ok {
				setPayloadTypes(c, ep)
			}
			stats = c.Stats()
		}
	}
	if stats.Participant == "" {
		stats.Participant = participant
	}
	if ep, ok := r.endpoints[participant]; ok {
		// The audio section's: a=rtcp-mux under video does not mux audio.
		stats.LocalSDPRTCPMux = sdp.Has(ep.LocalNegotiatedSDP(), "a=rtcp-mux")
		stats.RemoteSDPRTCPMux = sdp.Has(ep.RemoteNegotiatedSDP(), "a=rtcp-mux")
		stats.OpaqueCodec = !decodable(ep.NegotiatedCodec())
		stats.RTCPOnRTPPort = ep.RTCPOnRTPPort()
	}
	stats.SRTP = r.srtpWindow[participant]
	stats.Continuity = r.contWindow[participant]
	stats.Frames = r.framesWindow[participant]
	stats.Sources = r.sources[participant]
	return stats
}

// cnTypes are the payload types ep committed for CN.
func cnTypes(ep endpoint.Endpoint) []uint8 {
	var pts []uint8
	for _, c := range ep.CommittedCodecs() {
		if strings.EqualFold(c.Name, "CN") {
			pts = append(pts, c.PayloadType)
		}
	}
	return pts
}

// setPayloadTypes gives c the CN, non-audio and audio payload types ep negotiated.
func setPayloadTypes(c *mediapkg.Collector, ep endpoint.Endpoint) {
	c.SetCNTypes(cnTypes(ep)...)
	c.SetNonAudioTypes(nonAudioTypes(ep)...)
	c.SetAudioTypes(audioTypes(ep)...)
}

// audioTypes are the audio payload types ep negotiated: neither CN,
// telephone-event nor bundled video; nil before a committed session.
func audioTypes(ep endpoint.Endpoint) []uint8 {
	codecs := ep.CommittedCodecs()
	if codecs == nil {
		return nil
	}
	skip := nonAudioTypes(ep)
	pts := []uint8{}
	for _, c := range codecs {
		if !slices.Contains(skip, c.PayloadType) {
			pts = append(pts, c.PayloadType)
		}
	}
	return pts
}

// nonAudioTypes are the payload types ep negotiated that are not audio:
// CN, telephone-event and bundled video; nil before a committed session.
func nonAudioTypes(ep endpoint.Endpoint) []uint8 {
	codecs := ep.CommittedCodecs()
	if codecs == nil {
		return nil
	}
	return mediapkg.TableFromCodecs("", codecs, mediapkg.BundledFormats(ep.LocalNegotiatedSDP())).Skip
}

// takeContinuity takes, for each participant the step asserts it on, the
// rtp_continuous window (the RTP received since its previous take) and the
// ssrc_constant snapshot (every SSRC the call received so far), and the
// frames_in_order window when the step failed before takeFrames ran.
func (r *Runner) takeContinuity(step types.Step) {
	if !r.framesTaken {
		r.takeFrames(step)
	}
	for _, name := range r.trackedTargets(step, "rtp_continuous") {
		if r.contWindow == nil {
			r.contWindow = map[string]*mediapkg.ContinuityWindow{}
		}
		var w *mediapkg.ContinuityWindow
		if ep, ok := r.endpoints[name]; ok {
			if got, tracked := ep.TakeContinuity(); tracked {
				w = &got
			}
		}
		r.contWindow[name] = w
	}
	for _, name := range r.trackedTargets(step, "ssrc_constant") {
		if r.sources == nil {
			r.sources = map[string][]mediapkg.SSRCCount{}
		}
		var got []mediapkg.SSRCCount
		if ep, ok := r.endpoints[name]; ok {
			if sources, tracked := ep.SSRCSources(); tracked {
				got = append([]mediapkg.SSRCCount{}, sources...)
			}
		}
		r.sources[name] = got
	}
}

// takeFrames takes, for each participant the step asserts it on, the
// frames_in_order window up to the step's media end: right after the drain,
// or, for a step that failed before its media ended, at takeContinuity.
func (r *Runner) takeFrames(step types.Step) {
	r.framesTaken = true
	for _, name := range r.trackedTargets(step, "frames_in_order") {
		if r.framesWindow == nil {
			r.framesWindow = map[string]*mediapkg.FramesWindow{}
		}
		var w *mediapkg.FramesWindow
		if ep, ok := r.endpoints[name]; ok {
			if got, tracked := ep.TakeFrames(r.framesEnd()); tracked {
				w = &got
			}
		}
		r.framesWindow[name] = w
	}
}

// framesEnd is where a frames_in_order window ends: the step's media end, or
// now when its media did not end.
func (r *Runner) framesEnd() time.Time {
	if r.mediaEnd.IsZero() {
		return time.Now()
	}
	return r.mediaEnd
}

// markGaps opens the rtp_max_gap window of each participant the step asserts
// it on, at the step's start. Its previous window is dropped: a step that
// fails before its media ends leaves none to judge.
func (r *Runner) markGaps(step types.Step) {
	if r.gapWindow == nil {
		r.gapWindow = map[string]*mediapkg.GapWindow{}
	}
	for _, name := range r.trackedTargets(step, "rtp_max_gap") {
		r.gapWindow[name] = nil
		if ep, ok := r.endpoints[name]; ok {
			ep.MarkGap()
		}
	}
}

// takeGaps closes those windows at end, when the step's media ended.
func (r *Runner) takeGaps(step types.Step, end time.Time) {
	if r.gapWindow == nil {
		r.gapWindow = map[string]*mediapkg.GapWindow{}
	}
	for _, name := range r.trackedTargets(step, "rtp_max_gap") {
		if ep, ok := r.endpoints[name]; ok {
			if got, tracked := ep.TakeGap(end); tracked {
				r.gapWindow[name] = &got
			}
		}
	}
}

// trackedTargets is each participant the step asserts key on, once.
func (r *Runner) trackedTargets(step types.Step, key string) []string {
	var out []string
	for _, ma := range step.Media.Assertions {
		var targets []string
		_, prop := ma.Properties[key]
		switch {
		case !prop && !slices.Contains(ma.Checks, key):
			continue
		case ma.Participant != "both":
			targets = []string{ma.Participant}
		case prop:
			targets = r.propertyTargets(step)
		default:
			targets = r.bothTargets(step)
		}
		for _, name := range targets {
			if !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
	}
	return out
}

func (r *Runner) srtpCounts(participant string) mediapkg.SRTPCounts {
	if ep, ok := r.endpoints[participant]; ok {
		return ep.SRTPCounts()
	}
	return mediapkg.SRTPCounts{}
}

// playGap separates repeated plays (@media.playCount). A var for tests.
var playGap = time.Second

// countOf is @media.playCount as an int; past MaxInt32 the window ends it anyway.
func countOf(mc *types.MediaConfig) int {
	return int(min(mc.PlayCount, math.MaxInt32))
}

// gapOf is the step's @media.playGap, else playGap.
func gapOf(mc *types.MediaConfig) time.Duration {
	if d, ok := mc.PlayGapDuration(); ok {
		return d
	}
	return playGap
}

// playbackOf is how a media step plays its files.
func playbackOf(mc *types.MediaConfig) audio.Playback {
	burst, _ := mc.PlayBurstFrames()
	late, _ := mc.PlayLateEvery()
	return audio.Playback{Count: countOf(mc), Gap: gapOf(mc), Burst: burst, Late: late}
}

// defaultVerifyMin is the audio cross-correlation a verify must reach
// without @media.verifyMin.
const defaultVerifyMin = 0.7

// verifyMinOf is the step's @media.verifyMin, else defaultVerifyMin.
func verifyMinOf(mc *types.MediaConfig) float64 {
	if s, ok := mc.VerifyMinScore(); ok {
		return s
	}
	return defaultVerifyMin
}

// mediaWindow is a media step's duration plus slack for the first packet.
func mediaWindow(d time.Duration) time.Duration { return d + 500*time.Millisecond }

// dtmfSettle bounds how long a step waits for asserted digits after sending
// them. A relay that regenerates RFC 4733 events paces them itself (FreeSWITCH
// sends each digit over about a quarter second), so the far end is still
// receiving after the sender is done.
const dtmfSettle = 5 * time.Second

// awaitDTMF waits until every `dtmf=` assertion on the step sees its digits,
// or dtmfSettle passes, within what remains of the step's timeout. The
// assertions themselves run afterwards as usual and decide the outcome; this
// only keeps the recordings open long enough for them to be fair, so the
// wait's own result is not an error.
func (r *Runner) awaitDTMF(ctx context.Context, step types.Step, mc *types.MediaConfig, remaining time.Duration) {
	type want struct{ participant, digits string }
	var wants []want
	for _, ma := range mc.Assertions {
		digits, ok := ma.Properties["dtmf"]
		if !ok || digits == "" {
			continue
		}
		targets := []string{ma.Participant}
		if ma.Participant == "both" {
			targets = r.propertyTargets(step)
		}
		for _, name := range targets {
			wants = append(wants, want{name, digits})
		}
	}
	wait := min(dtmfSettle, remaining)
	if len(wants) == 0 || wait <= 0 {
		return
	}
	_ = retryUntil(ctx, wait, 100*time.Millisecond, func(error) bool { return true }, func() error {
		for _, w := range wants {
			if !mediapkg.EvaluateDTMFDigits(r.getCollectorStats(w.participant), w.digits).Passed {
				return fmt.Errorf("dtmf on %q not yet complete", w.participant)
			}
		}
		return nil
	})
}

// assertionTargets resolves a media assertion's participants for collector
// and reader setup, as its evaluation will.
func (r *Runner) assertionTargets(step types.Step, ma types.MediaAssertRule) []string {
	if _, onset := ma.Properties["onset"]; onset {
		return []string{step.From, step.To} // a leg's onset reads the peer's sending too
	}
	switch {
	case ma.Participant == "both" && rtpProperty(ma):
		return r.propertyTargets(step)
	case ma.Participant == "both":
		return r.bothTargets(step)
	case ma.Participant != "":
		return []string{ma.Participant}
	}
	return nil
}

// roleMedia is step's media without the assertions another role judges:
// one on its participant, or a `both` on its leg. Plays are filtered where
// they start, as another role's file is this role's verify reference.
func (r *Runner) roleMedia(step types.Step) *types.MediaConfig {
	others := func(ma types.MediaAssertRule) bool {
		if ma.Participant == "both" {
			_, from := r.endpoints[step.From]
			_, to := r.endpoints[step.To]
			return !from && !to && (r.otherRole(step.From) || r.otherRole(step.To))
		}
		return r.otherRole(ma.Participant)
	}
	mc := step.Media
	if !slices.ContainsFunc(mc.Assertions, others) {
		return mc
	}
	cp := *mc
	cp.Assertions = slices.DeleteFunc(slices.Clone(mc.Assertions), others)
	return &cp
}

// assertJudge is the participant whose side judges rule: the receiver,
// except identity on a response, read from the verifier of the INVITE it
// answers, the response's sender.
func assertJudge(step types.Step, rule types.AssertRule) string {
	if rule.Domain == types.AssertIdentity && step.Type == types.StepTypeResponse {
		return step.From
	}
	return step.To
}

// stepOwner is the participant that runs a step's actions: its sender when
// controlled, else its receiver; for a media step with neither, the first
// controlled participant.
func (r *Runner) stepOwner(step types.Step) string {
	controlled := func(name string) bool {
		i := slices.IndexFunc(r.td.Participants, func(p types.Participant) bool { return p.Name == name })
		return i >= 0 && r.td.Participants[i].IsControlled()
	}
	if controlled(step.From) {
		return step.From
	}
	if controlled(step.To) {
		return step.To
	}
	for _, p := range r.td.Participants {
		if p.IsControlled() {
			return p.Name
		}
	}
	return ""
}

// otherRole reports whether a role-scoped runner leaves name to another
// role: a participant with an endpoint, not this runner's. A DUT is no
// role's.
func (r *Runner) otherRole(name string) bool {
	if !r.skipForeignSteps {
		return false
	}
	if _, ok := r.endpoints[name]; ok {
		return false
	}
	i := slices.IndexFunc(r.td.Participants, func(p types.Participant) bool { return p.Name == name })
	return i >= 0 && r.td.Participants[i].Type != types.ParticipantTypeDUT
}

// rtpCodecTables maps codec for rtp_codec, receive and send: from the
// committed session where the endpoint has one (diago uses the same payload
// types both ways), else from its last SDP each way.
func rtpCodecTables(ep endpoint.Endpoint, codec string) (recv, sent mediapkg.PayloadTable) {
	if codecs := ep.CommittedCodecs(); codecs != nil {
		t := mediapkg.TableFromCodecs(codec, codecs, mediapkg.BundledFormats(ep.LocalNegotiatedSDP()))
		return t, t
	}
	return mediapkg.TableFromSDP(codec, ep.LocalNegotiatedSDP()), mediapkg.TableFromSDP(codec, ep.RemoteNegotiatedSDP())
}

// rtpProperty reports a property judged from received RTP.
func rtpProperty(ma types.MediaAssertRule) bool {
	_, dtmf := ma.Properties["dtmf"]
	_, rtpCodec := ma.Properties["rtp_codec"]
	_, onset := ma.Properties["onset"]
	_, level := ma.Properties["level_steady"]
	return dtmf || rtpCodec || onset || level
}

// readsRTP reports an assertion judged from received RTP. It needs a
// reader: diago reads RTP only for a consumer.
func readsRTP(ma types.MediaAssertRule) bool {
	return rtpProperty(ma) || slices.ContainsFunc(ma.Checks, mediapkg.ReadsRTP)
}

// mediaParticipants returns the distinct participant names that need collectors
// for the media assertions on the given step.
func (r *Runner) mediaParticipants(step types.Step) []string {
	seen := make(map[string]bool)
	if step.Media != nil {
		for _, ma := range step.Media.Assertions {
			if len(ma.Checks) == 0 && !readsRTP(ma) {
				continue // no checks and no property that reads RTP
			}
			for _, name := range r.assertionTargets(step, ma) {
				seen[name] = true
			}
		}
	}
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	return out
}

// Media steps can be reached before the peer's receive handler has armed
// its RTP session (it arms on ACK receipt, concurrently with the runner
// advancing). These bound the retry window for that arming.
const (
	mediaArmTimeout = 2 * time.Second
	mediaArmPoll    = 10 * time.Millisecond
)

// retryUntil calls fn until it returns nil, returns an error retryable
// reports as permanent, the context is done, or the timeout elapses,
// waiting poll between attempts. It returns fn's last error so the caller
// reports the real cause rather than "timed out".
//
// The retryable predicate matters as much as the timeout: an endpoint can
// clear its readiness error and then fail permanently (a missing or
// corrupt WAV). Continuing to retry that would burn the window and let the
// call site's cancellation guard suppress a real failure.
func retryUntil(ctx context.Context, timeout, poll time.Duration, retryable func(error) bool, fn func() error) error {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(poll)
	defer ticker.Stop()

	var lastErr error
	for {
		select {
		case <-ctx.Done():
			if lastErr != nil {
				return lastErr
			}
			return ctx.Err()
		case <-deadline.C:
			return lastErr
		case <-ticker.C:
			if lastErr = fn(); lastErr == nil {
				return nil
			}
			if retryable != nil && !retryable(lastErr) {
				return lastErr
			}
		}
	}
}

// isRTPNotReady reports whether err is the endpoint's readiness condition,
// the only error worth retrying while media arms.
func isRTPNotReady(err error) bool {
	return errors.Is(err, endpoint.ErrRTPNotInitialized)
}

// callIDs lists the Call-ID of every dialog a controlled participant
// signaled on, by participant then dialog name; a dialog that never left
// its initial phase never went on the wire (a challenged INVITE returns to
// it, having been sent), and a fork group is listed once, under its
// parent's name.
func (r *Runner) callIDs() []report.CallID {
	var out []report.CallID
	for _, name := range slices.Sorted(maps.Keys(r.endpoints)) {
		dm := r.endpoints[name].DialogManager()
		if dm == nil {
			continue
		}
		visible := dm.Visible()
		for _, dialogName := range slices.Sorted(maps.Keys(visible)) {
			ds := visible[dialogName]
			if id := ds.Identity().CallID; id != "" && len(ds.History()) > 1 {
				out = append(out, report.CallID{Participant: name, Dialog: dialogName, CallID: id})
			}
		}
	}
	return out
}

// autoAnswered lists the session refreshes and the OPTIONS each participant
// answered without a step, each in time order.
func (r *Runner) autoAnswered() (refreshes, options []report.AutoAnswer) {
	for name, ep := range r.endpoints {
		for _, a := range ep.AutoAnswered() {
			ra := report.AutoAnswer{Participant: name, Method: a.Method, CSeq: a.CSeq, At: a.At, Status: a.Status, Err: a.Err}
			if a.Method == "OPTIONS" {
				options = append(options, ra)
			} else {
				refreshes = append(refreshes, ra)
			}
		}
	}
	byTime := func(a, b report.AutoAnswer) int { return a.At.Compare(b.At) }
	slices.SortFunc(refreshes, byTime)
	slices.SortFunc(options, byTime)
	return refreshes, options
}
