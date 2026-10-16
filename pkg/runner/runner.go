// Package runner executes SIP test scenarios step by step.
// It takes a TestDefinition (from the parser) and a map of Endpoints,
// then runs each step sequentially, collecting results.
package runner

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	assertpkg "github.com/46labs/sipmaid/pkg/assert"
	"github.com/46labs/sipmaid/pkg/audio"
	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/endpoint"
	mediapkg "github.com/46labs/sipmaid/pkg/media"
	"github.com/46labs/sipmaid/pkg/sdp"
	"github.com/46labs/sipmaid/pkg/sipmime"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/46labs/sipmaid/pkg/variables"
	"github.com/emiago/diago/media"
	"github.com/pion/rtp"
)

const defaultStepTimeout = 5 * time.Second

// Result holds the outcome of a complete test run.
type Result struct {
	Name              string
	Passed            bool
	Duration          time.Duration
	Steps             []StepResult
	Assertions        []AssertResult
	Dialogs           []string          // dialog names in declaration order
	DialogTransitions map[string]string // dialog name -> "init -> dialing -> answered -> ..."
	Refreshes         []Refresh         // session refreshes answered without a step
	Error             error
}

// Refresh is a session refresh a participant answered without a step
// (@session.refresh answer).
type Refresh struct {
	Participant string
	Method      string
	CSeq        uint32
	At          time.Time
	Err         error // the 200 did not go out
}

// AssertResult pairs a step-level assertion with its dialog context.
type AssertResult struct {
	StepIndex int
	Dialog    string
	Result    assertpkg.Result
}

// StepResult holds the outcome of a single step execution.
type StepResult struct {
	Index      int
	Expected   string
	Actual     string
	Passed     bool
	Skipped    bool
	IsMedia    bool
	Duration   time.Duration
	AudioScore float64
	Dialog     string
	Error      error
}

// Runner executes a test definition against a set of endpoints.
type Runner struct {
	td                  *types.TestDefinition
	endpoints           map[string]endpoint.Endpoint
	dm                  *dialog.Manager
	vars                *variables.Variables
	dialogParticipants  map[string]map[string]bool // dialog name -> set of controlled participant names
	lastMediaCollectors map[string]*mediapkg.Collector
	// srtpWindow is each collector participant's SRTP counts over its last
	// media step.
	srtpWindow map[string]mediapkg.SRTPCounts
	// contWindow is each participant's rtp_continuous window, taken at the
	// end of a media step that asserts it.
	contWindow map[string]*mediapkg.ContinuityWindow
	// sources is each participant's ssrc_constant snapshot, taken at the
	// end of the step that asserts it; nil when its call is not tracked.
	sources map[string][]mediapkg.SSRCCount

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
}

// SkipForeignSteps marks this runner as role-scoped (see skipForeignSteps) and
// returns it for chaining. Used by the shared-endpoint benchmark, where each
// leg's runner only controls its own participant.
func (r *Runner) SkipForeignSteps() *Runner {
	r.skipForeignSteps = true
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
		cseqPending:        make(map[cseqKey][]pendingRequest),
		requestsTo:         make(map[requestScope]int),
		finalsAwaitingAck:  make(map[cseqKey]int),
	}
}

// Run executes all steps in the test definition sequentially.
// It applies the test-level timeout and skips remaining steps on failure.
func (r *Runner) Run(ctx context.Context) Result {
	start := time.Now()

	timeout := r.td.Timeout
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	result := Result{
		Name:   r.td.Name,
		Passed: true,
	}

	failed := false
	var copiesChecks []copiesCheck
	// Arrival counting costs a lock per inbound request; turn it on only
	// on receivers a copies assertion reads.
	for _, step := range r.td.Steps {
		for _, a := range step.Assertions {
			if cc, ok := r.endpoints[step.To].(endpoint.CopyCounter); ok && a.Domain == types.AssertCopies {
				cc.CountCopies()
			}
		}
	}
	for _, step := range r.td.Steps {
		if failed {
			result.Steps = append(result.Steps, StepResult{
				Index:    step.Index,
				Expected: stepLabel(step),
				Skipped:  true,
			})
			continue
		}

		// Dialog context
		if step.Dialog != "" {
			r.dm.Set(step.Dialog)
			for _, ep := range r.endpoints {
				ep.SetDialog(step.Dialog)
			}
		}

		// Resolve variables in step headers
		resolvedStep := r.resolveStep(step)

		// CSeq pairing: stamp ExpectedCSeqMethod onto response
		// steps based on the LIFO request stack for this dialog.
		// MUST run after the dialog-set block above so the active
		// dialog is current (handles inherited-dialog scenarios).
		r.applyCSeqPairing(&resolvedStep)

		// Set up media collectors BEFORE executing media steps with check assertions.
		if step.Type == types.StepTypeMedia && step.Media != nil && len(step.Media.Assertions) > 0 {
			r.lastMediaCollectors = make(map[string]*mediapkg.Collector)
			r.srtpWindow = make(map[string]mediapkg.SRTPCounts)
			participants := r.mediaParticipants(step)
			for _, name := range participants {
				c := mediapkg.New(name)
				if ep, ok := r.endpoints[name]; ok {
					c.SetCNTypes(cnTypes(ep)...)
					ep.SetRTPObserver(c)
					ep.SetRTCPHandlers(c.OnRTCPRead, c.OnRTCPWrite)
				}
				c.Start()
				r.lastMediaCollectors[name] = c
				r.srtpWindow[name] = r.srtpCounts(name)
			}
		}

		sr := r.executeStep(ctx, resolvedStep)
		if step.Type == types.StepTypeMedia && step.Media != nil {
			r.takeContinuity(step)
		}

		// Stop collectors AFTER media step execution.
		if step.Type == types.StepTypeMedia && r.lastMediaCollectors != nil {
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

		if !sr.Passed {
			failed = true
			result.Passed = false
		}

		// Evaluate assertions on this step. Skipped steps did not execute for
		// this role (foreign leg in a shared-endpoint benchmark), so there is no
		// message context to assert against — skip their assertions too.
		if len(resolvedStep.Assertions) > 0 && !sr.Skipped {
			headers, body := r.getAssertionContext(step)

			for _, rule := range resolvedStep.Assertions {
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
				case rule.Domain == types.AssertCopies:
					// Counted after the last step: a copy a DUT forwards
					// can land after the step that received the original.
					if pc, err := r.pendingCopies(step, rule); err != nil {
						ar = assertpkg.Result{Rule: rule, Error: err.Error()}
					} else {
						pc.dialog = r.dm.ActiveName()
						copiesChecks = append(copiesChecks, pc)
						continue
					}
				default:
					ar = assertpkg.Result{
						Rule:   rule,
						Passed: false,
						Error:  fmt.Sprintf("assertion domain %q is not yet implemented", rule.Domain),
					}
				}

				result.Assertions = append(result.Assertions, AssertResult{
					StepIndex: step.Index,
					Dialog:    r.dm.ActiveName(),
					Result:    ar,
				})

				if !ar.Passed {
					failed = true
					result.Passed = false
				}
			}
		}

		// Evaluate media assertions on this step.
		if step.Type == types.StepTypeMedia && step.Media != nil && len(step.Media.Assertions) > 0 {
			for _, ma := range step.Media.Assertions {
				// Property-based assertions (srtp, crypto, rtp, codec).
				for propKey, propVal := range ma.Properties {
					ar := r.evaluateMediaProperty(ma.Participant, propKey, propVal, step)
					result.Assertions = append(result.Assertions, AssertResult{
						StepIndex: step.Index,
						Dialog:    r.dm.ActiveName(),
						Result:    ar,
					})
					if !ar.Passed {
						failed = true
						result.Passed = false
					}
				}
				// Check-based assertions evaluated against collected RTP/RTCP stats.
				if len(ma.Checks) > 0 {
					// Expand "both" using the same fallback as property assertions.
					checkParticipants := []string{ma.Participant}
					if ma.Participant == "both" {
						checkParticipants = r.bothTargets(step)
					}
					for _, check := range ma.Checks {
						if mediapkg.IsCrossLegCheck(check) {
							// Cross-leg (passthrough / terminated): require exactly 2
							// participants in scope. Forking scenarios with >2 collectors
							// would need explicit leg-pairing grammar; not in cluster-5
							// scope (would surface as a separate cluster).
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
							result.Assertions = append(result.Assertions, AssertResult{
								StepIndex: step.Index,
								Dialog:    r.dm.ActiveName(),
								Result:    ar,
							})
							if !ar.Passed {
								failed = true
								result.Passed = false
							}
							continue
						}
						// Single-leg check: evaluate per participant; none fails.
						if len(checkParticipants) == 0 {
							ar := assertpkg.Result{
								Rule:  types.AssertRule{Domain: types.AssertMedia, Subject: check, Operator: types.AssertPresent},
								Error: "no controlled participant in scope: scope the media step with a Note or a @dialog",
							}
							result.Assertions = append(result.Assertions, AssertResult{StepIndex: step.Index, Dialog: r.dm.ActiveName(), Result: ar})
							failed = true
							result.Passed = false
						}
						for _, pName := range checkParticipants {
							stats := r.getCollectorStats(pName)
							ar := mediapkg.EvaluateCheck(check, stats)
							result.Assertions = append(result.Assertions, AssertResult{
								StepIndex: step.Index,
								Dialog:    r.dm.ActiveName(),
								Result:    ar,
							})
							if !ar.Passed {
								failed = true
								result.Passed = false
							}
						}
					}
				}
			}
		}
	}

	// @retransmit copies go out in the background; every one must be on
	// the wire before copies are counted and the audit runs.
	for name, ep := range r.endpoints {
		if w, ok := ep.(endpoint.RetransmitWaiter); ok {
			if err := w.AwaitRetransmits(); err != nil {
				result.Passed = false
				if result.Error == nil {
					result.Error = fmt.Errorf("%s: %w", name, err)
				}
			}
		}
	}

	// Refresh answers still in flight finish before cleanup's BYEs.
	result.Refreshes = r.refreshes()
	for _, rf := range result.Refreshes {
		if rf.Err != nil {
			result.Passed = false
			result.Error = errors.Join(result.Error, fmt.Errorf("%s: answering %s refresh CSeq %d: %w", rf.Participant, rf.Method, rf.CSeq, rf.Err))
		}
	}

	// Before cleanup: its BYEs are not the scenario's messages.
	for _, ar := range r.evaluateEvery() {
		result.Assertions = append(result.Assertions, ar)
		if !ar.Result.Passed {
			result.Passed = false
		}
	}

	// Send BYE to clean up established dialogs regardless of test result.
	// Without this, failed tests leave calls open in the SBC until timeout.
	r.cleanupDialogs(ctx)

	// Post-test audit: wait briefly for any late messages, then check each
	// endpoint's message log. Every message must be accounted for by a step.
	if result.Passed {
		time.Sleep(100 * time.Millisecond) // allow late messages to arrive
		if auditErr := r.auditMessages(); auditErr != nil {
			result.Passed = false
			result.Error = auditErr
		}
	}
	for _, pc := range copiesChecks {
		ar := pc.evaluate()
		result.Assertions = append(result.Assertions, AssertResult{StepIndex: pc.stepIndex, Dialog: pc.dialog, Result: ar})
		if !ar.Passed {
			result.Passed = false
		}
	}

	result.Dialogs = r.dm.Names()
	result.DialogTransitions = r.dm.Transitions()
	result.Duration = time.Since(start)
	return result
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
	rep, ok := ep.(endpoint.RequestURIReporter)
	if !ok {
		return assertpkg.Result{Rule: rule, Error: "endpoint cannot report a Request-URI"}
	}
	uri := rep.LastRequestURI(sent)
	headers := map[string]string{}
	if uri != "" {
		headers["Request-URI"] = uri
	}
	return assertpkg.EvaluateHeader(rule, headers)
}

// copiesCheck is an @assert.copies rule with the request it counts, taken
// when its step ran and evaluated after the last step.
type copiesCheck struct {
	stepIndex int
	dialog    string
	rule      types.AssertRule
	receiver  endpoint.CopyCounter
	key       endpoint.RequestCopy
}

// pendingCopies identifies the step's request: from the receiver's last
// received request when it expected the step, otherwise (both ends
// controlled, nothing in between) from the sender's last sent one.
func (r *Runner) pendingCopies(step types.Step, rule types.AssertRule) (copiesCheck, error) {
	recv, ok := r.endpoints[step.To].(endpoint.CopyCounter)
	if !ok {
		return copiesCheck{}, fmt.Errorf("receiver %q cannot count request copies", step.To)
	}
	key := recv.LastRequestCopy(false)
	if sender, ok := r.endpoints[step.From].(endpoint.CopyCounter); ok {
		key = sender.LastRequestCopy(true)
	}
	if key.Branch == "" || !strings.EqualFold(key.Method, step.Method) {
		return copiesCheck{}, fmt.Errorf("no %s request recorded for step %d", step.Method, step.Index)
	}
	return copiesCheck{stepIndex: step.Index, rule: rule, receiver: recv, key: key}, nil
}

func (pc copiesCheck) evaluate() assertpkg.Result {
	want, err := strconv.Atoi(pc.rule.Value)
	if err != nil {
		return assertpkg.Result{Rule: pc.rule, Error: fmt.Sprintf("copies count %q", pc.rule.Value)}
	}
	got := pc.receiver.RequestCopies(pc.key)
	ar := assertpkg.Result{Rule: pc.rule, Passed: got == want, Actual: strconv.Itoa(got)}
	if !ar.Passed {
		ar.Error = fmt.Sprintf("%s CSeq %d branch %s arrived %d times, want %d", pc.key.Method, pc.key.CSeq, pc.key.Branch, got, want)
	}
	return ar
}

// auditMessages checks that every message in each endpoint's log was
// accounted for by a test step. Returns an error describing any unexpected
// messages.
func (r *Runner) auditMessages() error {
	// Build expected message counts per endpoint from the test steps.
	// For each step, the sender logs an outbound and the receiver logs an inbound.
	expected := make(map[string]int)
	for _, step := range r.td.Steps {
		if step.Type == types.StepTypeMedia {
			continue // media steps don't produce SIP messages
		}
		if _, ok := r.endpoints[step.From]; ok {
			expected[step.From]++
		}
		if _, ok := r.endpoints[step.To]; ok {
			expected[step.To]++
		}
	}

	var problems []string
	for name, ep := range r.endpoints {
		log := ep.MessageLog()
		if log == nil {
			continue // mock endpoints don't track messages
		}
		// Retransmissions and auto-answered refreshes are not steps.
		log = slices.DeleteFunc(log, func(m endpoint.LoggedMessage) bool { return m.Retransmit || m.Auto })
		exp := expected[name]
		if len(log) != exp {
			var details []string
			for i, msg := range log {
				if i >= exp {
					desc := msg.Direction + " "
					if msg.Method != "" {
						desc += msg.Method
					} else {
						desc += fmt.Sprintf("%d", msg.Status)
					}
					if msg.CSeq != "" {
						desc += " (CSeq " + msg.CSeq + ")"
					}
					details = append(details, desc)
				}
			}
			problems = append(problems,
				fmt.Sprintf("%s: expected %d messages, got %d (unexpected: %v)",
					name, exp, len(log), details))
		}
	}

	if len(problems) > 0 {
		return fmt.Errorf("audit failed:\n  %s", strings.Join(problems, "\n  "))
	}
	return nil
}

// executeStep dispatches a step to the appropriate executor based on its type.
func (r *Runner) executeStep(ctx context.Context, step types.Step) StepResult {
	start := time.Now()

	switch step.Type {
	case types.StepTypeSend:
		return r.executeSend(ctx, step, start)
	case types.StepTypeResponse:
		return r.executeResponse(ctx, step, start)
	case types.StepTypeMedia:
		return r.executeMedia(ctx, step, start)
	default:
		return StepResult{
			Index:    step.Index,
			Expected: stepLabel(step),
			Passed:   false,
			Duration: time.Since(start),
			Error:    fmt.Errorf("unknown step type: %d", step.Type),
		}
	}
}

// executeSend sends a SIP request from the originating endpoint.
// If the sender is not in the endpoint map (e.g. it is a DUT), it falls
// through to executeExpect on the receiver instead. When neither endpoint is
// controlled, the step belongs to a different role and is skipped.
func (r *Runner) executeSend(ctx context.Context, step types.Step, start time.Time) StepResult {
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
			return StepResult{
				Index:    step.Index,
				Expected: label,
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

	if err := ep.Send(ctx, step); err != nil {
		return StepResult{
			Index:    step.Index,
			Expected: label,
			Passed:   false,
			Duration: time.Since(start),
			Error:    fmt.Errorf("send failed: %w", err),
		}
	}

	return StepResult{
		Index:    step.Index,
		Expected: label,
		Actual:   label,
		Passed:   true,
		Duration: time.Since(start),
	}
}

// executeResponse handles a SIP response step. If the sender is a controlled
// endpoint, it sends the response first, then expects it at the receiver.
// If the sender is a DUT, it just expects the response at the receiver.
func (r *Runner) executeResponse(ctx context.Context, step types.Step, start time.Time) StepResult {
	label := stepLabel(step)

	// If the sender is controlled, send the response from that endpoint.
	if sender, ok := r.endpoints[step.From]; ok {
		if err := sender.Send(ctx, step); err != nil {
			return StepResult{
				Index:    step.Index,
				Expected: label,
				Passed:   false,
				Duration: time.Since(start),
				Error:    fmt.Errorf("send response failed: %w", err),
			}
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
		if senderControlled && step.StatusCode == 200 &&
			strings.EqualFold(step.ExpectedCSeqMethod, "CANCEL") && len(step.Assertions) > 0 {
			return StepResult{
				Index:    step.Index,
				Expected: label,
				Passed:   false,
				Duration: time.Since(start),
				Error:    fmt.Errorf("%s: the 200 to a CANCEL is sent by the transaction layer; its assertions cannot be checked on the sender, assert where it is received", label),
			}
		}
		// Sender controlled → historical DUT-passthrough no-op (Skipped=false).
		// Neither end controlled → foreign to this role: skip (suppress its
		// assertions) only for a role-scoped benchmark runner; a full run keeps
		// Skipped=false so any assertions evaluate and surface the gap.
		return StepResult{
			Index:    step.Index,
			Expected: label,
			Passed:   true,
			Skipped:  !senderControlled && r.skipForeignSteps,
			Duration: time.Since(start),
		}
	}

	return r.executeExpect(ctx, step, stepTimeout(step), start)
}

// executeExpect waits for a response on the receiver endpoint and validates
// that the status code matches the expected value.
func (r *Runner) executeExpect(ctx context.Context, step types.Step, timeout time.Duration, start time.Time) StepResult {
	label := stepLabel(step)

	receiver, ok := r.endpoints[step.To]
	if !ok {
		return StepResult{
			Index:    step.Index,
			Expected: label,
			Passed:   false,
			Duration: time.Since(start),
			Error:    fmt.Errorf("receiver endpoint %q not found", step.To),
		}
	}

	got, err := receiver.Expect(ctx, step, timeout)
	if err != nil {
		return StepResult{
			Index:    step.Index,
			Expected: label,
			Passed:   false,
			Duration: time.Since(start),
			Error:    err,
		}
	}

	// Validate status code for response steps.
	if step.StatusCode != 0 && got.StatusCode != step.StatusCode {
		return StepResult{
			Index:    step.Index,
			Expected: label,
			Actual:   fmt.Sprintf("%d %s", got.StatusCode, got.Method),
			Passed:   false,
			Duration: time.Since(start),
			Error:    fmt.Errorf("expected status %d, got %d", step.StatusCode, got.StatusCode),
		}
	}

	return StepResult{
		Index:    step.Index,
		Expected: label,
		Actual:   label,
		Passed:   true,
		Duration: time.Since(start),
	}
}

// echoRTP reads e's RTP until ctx ends, writing it back when echo is set.
// RTP arms when the ACK lands, so e may start unarmed.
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

// stopEchoes expires the read deadline until the echo readers return, then
// clears it. The deadline is per connection and other readers clear it, so
// it is set repeatedly.
func stopEchoes(echoes *sync.WaitGroup, endpoints map[string]endpoint.Endpoint, readers map[string]bool) {
	done := make(chan struct{})
	go func() { echoes.Wait(); close(done) }()
	sessions := func(f func(*media.MediaSession)) {
		for name := range readers {
			if sess := endpoints[name].RTPSession(); sess != nil {
				f(sess.Sess)
			}
		}
	}
	for {
		sessions(func(s *media.MediaSession) { _ = s.StopRTP(1, 0) })
		select {
		case <-done:
			sessions(func(s *media.MediaSession) { _ = s.StartRTP(1) })
			return
		case <-time.After(mediaArmPoll):
		}
	}
}

const allowedLoss = 5

func checkSentAndReceived(readStats *media.RTPReadStats, writeStats *media.RTPWriteStats) bool {
	return readStats.PacketsCount+allowedLoss >= writeStats.PacketsCount
}

func waitUasEchoResponse(ctx context.Context, e endpoint.Endpoint) error {
	for {
		readStats := e.RTPSession().ReadStats()
		writeStats := e.RTPSession().WriteStats()

		equals := checkSentAndReceived(&readStats, &writeStats)

		if ctx.Err() != nil {
			if !equals {
				return fmt.Errorf(
					"[echo-test] Packets mismatch. Sent: %d, received: %d",
					writeStats.PacketsCount,
					readStats.PacketsCount,
				)
			}

			return fmt.Errorf("[echo-test]: parent context was canceled")
		}

		if equals {
			println("[echo-test] UAC packets sent: ", writeStats.PacketsCount)
			println("[echo-test] UAC packets received: ", readStats.PacketsCount)
			break
		}

		time.Sleep(100 * time.Millisecond)
	}

	return nil
}

// executeMedia triggers playback and/or recording on the appropriate
// endpoints, then optionally compares the recorded audio against the
// reference file using normalized cross-correlation.
func (r *Runner) executeMedia(ctx context.Context, step types.Step, start time.Time) StepResult {
	label := stepLabel(step)
	sr := StepResult{Index: step.Index, Expected: label, IsMedia: true}

	if step.Media == nil {
		sr.Passed = true
		sr.Duration = time.Since(start)
		return sr
	}

	mc := step.Media

	// A WebRTC endpoint arms RTP after the ACK, once ICE and the DTLS-SRTP
	// handshake settle. Wait on every controlled endpoint of this step
	// before echo readers, players, recorders or the assertion snapshot
	// touch it; a plain RTP endpoint returns at once. Bounded by the step
	// timeout so a peer that never handshakes fails here with the reason.
	// RTP-reading assertions may resolve to endpoints beyond From and To
	// (an unscoped `both`); their recorders need them ready too.
	awaited := []string{step.From, step.To}
	for _, ma := range mc.Assertions {
		if readsRTP(ma) {
			for _, name := range r.assertionTargets(step, ma) {
				if !slices.Contains(awaited, name) {
					awaited = append(awaited, name)
				}
			}
		}
	}
	waitCtx, cancelWait := context.WithTimeout(ctx, stepTimeout(step))
	for _, name := range awaited {
		ep, ok := r.endpoints[name]
		if !ok {
			continue
		}
		if err := ep.AwaitMedia(waitCtx); err != nil {
			cancelWait()
			sr.Error = fmt.Errorf("media on %q: %w", name, err)
			sr.Duration = time.Since(start)
			return sr
		}
	}
	cancelWait()

	// Determine endpoint for the legacy single-PlayFile play (step.From or
	// fallback to any controlled endpoint). Recording endpoints are
	// computed separately below into a `recordings` slice to support
	// verify=both bidirectional recording.
	var playEP endpoint.Endpoint
	var echoModeEP endpoint.Endpoint
	// Endpoints echo mode reads; a second reader would steal their packets.
	echoReaders := map[string]bool{}

	if mc.EchoMode {
		// The readers end with the step.
		echoCtx, cancelEcho := context.WithCancel(ctx)
		var echoes sync.WaitGroup
		defer func() {
			cancelEcho()
			stopEchoes(&echoes, r.endpoints, echoReaders)
		}()
		for name, echo := range map[string]bool{step.From: false, step.To: true} {
			ep, ok := r.endpoints[name]
			if !ok {
				continue
			}
			if !echo {
				echoModeEP = ep
			}
			echoReaders[name] = true
			echoes.Go(func() { echoRTP(echoCtx, ep, echo) })
		}
	}

	if mc.PlayFile != "" {
		if ep, ok := r.endpoints[step.From]; ok {
			playEP = ep
		} else {
			// Fall back to any controlled endpoint.
			for _, ep := range r.endpoints {
				playEP = ep
				break
			}
		}
	}

	// Validate all PlayFiles participants FIRST — before starting any
	// recorders. If we started recorders and then bailed on an unknown
	// participant, the started recorders would leak (no StopRecording
	// call). Pre-validation makes the error path side-effect-free.
	for name := range mc.PlayFiles {
		if _, ok := r.endpoints[name]; !ok {
			sr.Error = fmt.Errorf("playback: unknown participant %q in @media.play", name)
			sr.Duration = time.Since(start)
			return sr
		}
	}

	// Build the set of recording endpoints. For verify=both we record on
	// BOTH sides so each endpoint actively reads from its RTP socket —
	// the observer (set up above for `@assert.media` evaluation) only
	// fires through the read path, so without RecordAudio the receive
	// counts stay at zero even when packets arrive. The "primary"
	// recording (used for audio cross-correlation vs mc.PlayFile) is
	// step.To, preserving legacy single-recording behavior.
	type recordJob struct {
		ep        endpoint.Endpoint
		name      string
		file      string
		isPrimary bool
		// verify compares the recording; otherwise it only drives RTP reads.
		verify bool
	}
	var recordings []recordJob

	if mc.Verify != types.MediaVerifyNone && mc.Verify != "" {
		switch mc.Verify {
		case types.MediaVerifyUAC:
			if ep, ok := r.endpoints[step.From]; ok {
				recordings = append(recordings, recordJob{ep: ep, name: step.From, isPrimary: true, verify: true})
			}
		case types.MediaVerifyUAS:
			if ep, ok := r.endpoints[step.To]; ok {
				recordings = append(recordings, recordJob{ep: ep, name: step.To, isPrimary: true, verify: true})
			}
		case types.MediaVerifyBoth:
			if ep, ok := r.endpoints[step.To]; ok {
				recordings = append(recordings, recordJob{ep: ep, name: step.To, isPrimary: true, verify: true})
			}
			if ep, ok := r.endpoints[step.From]; ok {
				recordings = append(recordings, recordJob{ep: ep, name: step.From, isPrimary: false, verify: true})
			}
		}
	}

	// Start all recordings before playback so we capture every packet.
	//
	// An endpoint arms its RTP session when the ACK lands, which happens in
	// its receive handler — concurrently with the runner moving on to this
	// step. A media step placed directly after an ACK step therefore races
	// that handler and used to fail outright on the first attempt, so retry
	// briefly instead of demanding the endpoint already be armed.
	// Record (and discard) on every participant whose assertions read RTP,
	// or nothing reads it and the collector sees nothing.
	for _, ma := range mc.Assertions {
		if !readsRTP(ma) {
			continue
		}
		for _, name := range r.assertionTargets(step, ma) {
			ep, ok := r.endpoints[name]
			if !ok || echoReaders[name] {
				continue
			}
			already := false
			for _, rj := range recordings {
				if rj.name == name {
					already = true
				}
			}
			if !already {
				recordings = append(recordings, recordJob{ep: ep, name: name})
			}
		}
	}

	// discardRecordings stops every recorder started for this step and
	// removes its file. Every error return past this point goes through it,
	// or a failed step leaves open WAVs behind in /tmp.
	discardRecordings := func() {
		for _, rj := range recordings {
			if rj.file == "" {
				continue
			}
			if recPath, err := rj.ep.StopRecording(); err == nil && recPath != "" {
				_ = os.Remove(recPath)
			}
			_ = os.Remove(rj.file)
		}
	}
	// Every exit discards: a successful run has already stopped, scored and
	// removed its recordings, so the discard is then a no-op.
	defer discardRecordings()
	for i := range recordings {
		recordings[i].file = fmt.Sprintf("/tmp/sipmaid-recording-%d-%d-%s.wav",
			time.Now().UnixNano(), step.Index, recordings[i].name)
		err := recordings[i].ep.RecordAudio(ctx, recordings[i].file)
		if errors.Is(err, endpoint.ErrRTPNotInitialized) {
			err = retryUntil(ctx, mediaArmTimeout, mediaArmPoll, isRTPNotReady, func() error {
				return recordings[i].ep.RecordAudio(ctx, recordings[i].file)
			})
		}
		if err != nil {
			sr.Error = fmt.Errorf("start recording on %q: %w", recordings[i].name, err)
			sr.Duration = time.Since(start)
			return sr
		}
	}

	// Build the full set of plays for this step. PlayFile (single-arg form
	// @media.play <file>) plays on playEP (step.From). PlayFiles (two-arg
	// form @media.play <participant>=<file>) plays on each named endpoint.
	// Both fire if both are set — the user can keep the legacy PlayFile and
	// add per-participant overrides on top.
	type playJob struct {
		ep   endpoint.Endpoint
		file string
		name string
	}
	var plays []playJob
	if playEP != nil && mc.PlayFile != "" {
		plays = append(plays, playJob{ep: playEP, file: mc.PlayFile, name: step.From})
	}
	for participantName, file := range mc.PlayFiles {
		// Participants were validated above; this lookup is safe.
		ep := r.endpoints[participantName]
		plays = append(plays, playJob{ep: ep, file: file, name: participantName})
	}

	if len(plays) > 0 {
		mediaCtx := ctx
		if mc.Duration > 0 {
			var cancel context.CancelFunc
			mediaCtx, cancel = context.WithTimeout(ctx, mediaWindow(mc.Duration))
			defer cancel()
		}
		// Drive plays in parallel — each side's PlayAudio blocks for the
		// file duration; running sequentially would serialize directions
		// and break bidirectional semantics. On first error, cancel the
		// fan-out so siblings stop promptly rather than waiting out their
		// full file duration.
		playCtx, cancelPlays := context.WithCancel(mediaCtx)
		defer cancelPlays()
		var wg sync.WaitGroup
		errCh := make(chan error, len(plays))
		for _, p := range plays {
			wg.Add(1)
			go func(p playJob) {
				defer wg.Done()
				repeat := uint64(1)

				if mc.PlayCount != 0 {
					repeat = mc.PlayCount
				}

			plays:
				for i := range repeat {
					err := p.ep.PlayAudio(playCtx, p.file)
					// Same arming race as the recording start above: a
					// playback endpoint arms its RTP session in its own
					// receive handler when the ACK lands. A playback-only
					// endpoint (e.g. @media.play UAS=... with
					// @media.verify uac) is not in `recordings`, so it gets
					// no readiness wait there — retry the first attempt
					// here so a valid one-way media step does not fail on
					// timing alone. Only the first iteration can race;
					// later repeats follow a successful play.
					//
					// Readiness errors ONLY. Retrying a missing WAV or a
					// bad path cannot help, and would burn the retry window
					// before reporting the real cause.
					if i == 0 && errors.Is(err, endpoint.ErrRTPNotInitialized) && playCtx.Err() == nil {
						err = retryUntil(playCtx, mediaArmTimeout, mediaArmPoll, isRTPNotReady, func() error {
							return p.ep.PlayAudio(playCtx, p.file)
						})
					}
					// playCtx.Err() != nil normally means a sibling play
					// failed and cancelPlays fired, so this goroutine's
					// error is noise — as is the intentional mediaCtx
					// deadline when a WAV outlasts the media window. A
					// readiness error that never cleared is NOT noise: the
					// window can expire inside the retry, and swallowing it
					// there would report a step that played nothing as
					// passed. Gate on the surviving error, not on whether a
					// retry happened.
					if err != nil && (playCtx.Err() == nil || errors.Is(err, endpoint.ErrRTPNotInitialized)) {
						errCh <- fmt.Errorf("playback on %q: %w", p.name, err)
						cancelPlays()
						// One error per play job. errCh is sized
						// len(plays) and is not drained until
						// wg.Wait, so a job that reported once and
						// looped (@media.playCount > 1) would block
						// on its second send and wedge the run past
						// the test timeout. Readiness errors make
						// this reachable because they bypass the
						// cancelled-context suppression above.
						break
					}

					// echo mode check is disabled for repeated plays
					if echoModeEP != nil && mc.EchoMode && repeat == 1 {
						if err := waitUasEchoResponse(playCtx, echoModeEP); err != nil {
							errCh <- fmt.Errorf("[echo-test] error %q: %w", p.name, err)
						}
					}

					// No play starts once the window closes.
					if i+1 < repeat {
						select {
						case <-playCtx.Done():
							break plays
						case <-time.After(playGap):
						}
					}
				}

			}(p)
		}
		wg.Wait()
		close(errCh)
		for err := range errCh {
			if err != nil {
				sr.Error = err
				sr.Duration = time.Since(start)
				return sr
			}
		}
	} else if mc.Duration > 0 {
		// No playback, just wait for duration (recording only).
		select {
		case <-time.After(mc.Duration):
		case <-ctx.Done():
		}
	}

	// DTMF goes out after the audio, per participant, so the digits land on
	// the same stream the far end is already receiving.
	for name, digits := range mc.DTMF {
		ep, ok := r.endpoints[name]
		if !ok {
			continue
		}
		if err := ep.SendDTMF(ctx, digits); err != nil {
			sr.Error = fmt.Errorf("dtmf on %q: %w", name, err)
			sr.Duration = time.Since(start)
			return sr
		}
	}
	if len(mc.DTMF) > 0 {
		r.awaitDTMF(ctx, step, mc, time.Until(start.Add(stepTimeout(step))))
	}

	// Small delay for last RTP packets to arrive.
	time.Sleep(200 * time.Millisecond)

	// Stop all recordings and compare each with what the other side played:
	// the peer's `@media.play <peer>=<file>` entry, else the legacy single
	// PlayFile for the primary recording (step.To). A recording with no
	// reference, or whose reference is Opus (not decoded here), only served
	// to activate the observer-read path and is discarded.
	type verifyJob struct {
		name, recorded, reference string
	}
	var verifies []verifyJob
	for _, rj := range recordings {
		recPath, err := rj.ep.StopRecording()
		if err != nil {
			sr.Error = fmt.Errorf("stop recording on %q: %w", rj.name, err)
			sr.Duration = time.Since(start)
			return sr
		}
		if recPath == "" {
			continue
		}
		if !rj.verify {
			_ = os.Remove(recPath)
			continue
		}
		peer := step.From
		if rj.name == step.From {
			peer = step.To
		}
		reference := mc.PlayFiles[peer]
		if reference == "" && rj.isPrimary {
			reference = mc.PlayFile
		}
		// An Opus reference compares through its WAV rendition beside it
		// (tone-1khz.opus → tone-1khz.wav), since Opus is not decoded here.
		if strings.HasSuffix(strings.ToLower(reference), ".opus") {
			wav := reference[:len(reference)-len(".opus")] + ".wav"
			if _, err := os.Stat(wav); err == nil {
				reference = wav
			} else {
				reference = ""
			}
		}
		// No reference, or a leg that negotiated Opus (the recorder decodes
		// G.711 only): the recording served to activate the observer-read
		// path and is discarded.
		if reference == "" || !isG711(rj.ep.NegotiatedCodec()) {
			_ = os.Remove(recPath)
			continue
		}
		verifies = append(verifies, verifyJob{name: rj.name, recorded: recPath, reference: reference})
	}

	threshold := mc.Threshold
	if threshold == 0 {
		threshold = 0.7
	}
	playback := audio.Playback{Count: int(mc.PlayCount), Gap: playGap}
	if mc.Duration > 0 {
		playback.Window = mediaWindow(mc.Duration)
	}
	// Score every recording, then remove every file, then judge: a failing
	// first comparison must not leave the later recordings behind.
	var verifyErr error
	for _, vj := range verifies {
		score, err := audio.CompareWAVFiles(vj.reference, vj.recorded, playback)
		switch {
		case verifyErr != nil:
		case err != nil:
			verifyErr = fmt.Errorf("audio comparison on %q: %w", vj.name, err)
		case score < threshold:
			verifyErr = fmt.Errorf("audio match on %q %.2f below threshold %.2f (reference %s)", vj.name, score, threshold, vj.reference)
		}
		if err == nil && (sr.AudioScore == 0 || score < sr.AudioScore) {
			sr.AudioScore = score
		}
	}
	for _, vj := range verifies {
		_ = os.Remove(vj.recorded)
	}
	if verifyErr != nil {
		sr.Error = verifyErr
		sr.Duration = time.Since(start)
		return sr
	}

	sr.Passed = true
	sr.Actual = label
	sr.Duration = time.Since(start)
	return sr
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
			sort.Strings(targets)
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
	sort.Strings(out)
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
	if key == "rtp_continuous" {
		return mediapkg.EvaluateContinuity(expected, r.contWindow[participant])
	}

	ep, ok := r.endpoints[participant]
	if !ok {
		return assertpkg.Result{Rule: rule, Passed: false, Error: fmt.Sprintf("participant %q not found", participant)}
	}

	// Prefer the negotiated SDP (set during INVITE/200 OK exchange) over
	// LastReceivedBody which may be an ACK with no body.
	// Normalized to the SDP part up front: a multipart body would
	// otherwise be line-scanned across MIME boundaries.
	body := ep.NegotiatedSDP()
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

// cleanupDialogs sends a best-effort BYE on dialogs in an
// established, BYE-able phase (Answered/Held/Updating). See
// cleanupEligible for the exact set and why Answering / Ending /
// terminal / pre-establishment phases are excluded.
//
// The BYE is built with step.From = sender endpoint name and
// step.To = ds.PeerName (captured at the originating INVITE).
// Endpoints without a captured peer (UAS-only legs) are skipped —
// BYE from one side is sufficient to terminate the dialog.
func (r *Runner) cleanupDialogs(ctx context.Context) {
	cleanupCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	attempted := false
	for name, ep := range r.endpoints {
		dm := ep.DialogManager()
		if dm == nil {
			continue
		}
		// Cluster 3 M9: iterate ALL dialogs per endpoint (not just
		// the active one) so consultative-transfer scenarios with
		// multiple live dialogs are cleaned up correctly. Each
		// dialog with an open refer-event subscription waits a
		// bounded interval for termination before BYE so a
		// well-behaved peer's NOTIFY-terminated lands first.
		for _, ds := range dm.AllDialogs() {
			if !cleanupEligible(ds) {
				continue
			}
			if ds.HasOpenSubscription("refer") {
				waitForSubscriptionTermination(cleanupCtx, ds, "refer", 500*time.Millisecond)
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
			_ = ep.Send(cleanupCtx, byeStep)
			attempted = true
		}
	}
	if attempted {
		// Brief wait so any BYE responses can land before audit.
		time.Sleep(500 * time.Millisecond)
	}
}

// waitForSubscriptionTermination polls the dialog for termination of
// the named event-package subscription. Cluster 3 M9 (event-driven
// gating, polled implementation): the global cleanup ctx (3s default)
// caps the total wait; ceiling caps the per-dialog wait. Polls at a
// 10ms interval — short enough that NOTIFY-terminated typically
// observes within one tick, long enough not to thrash CPU.
func waitForSubscriptionTermination(ctx context.Context, ds *dialog.State, event string, ceiling time.Duration) {
	if ds == nil || !ds.HasOpenSubscription(event) {
		return
	}
	deadline := time.Now().Add(ceiling)
	for {
		if !ds.HasOpenSubscription(event) {
			return
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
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

	if r.dm == nil {
		return resolved
	}
	if len(step.Headers) > 0 {
		resolved.Headers = make(map[string]string, len(step.Headers))
		for k, v := range step.Headers {
			resolved.Headers[k] = r.resolveDialogRefs(v)
		}
	}
	if step.Body != "" {
		resolved.Body = r.resolveDialogRefs(step.Body)
	}
	if step.StructuredBody != nil && (step.StructuredBody.Content != "" || len(step.StructuredBody.Parts) > 0) {
		sb := *step.StructuredBody
		sb.Content = r.resolveDialogRefs(sb.Content)
		if len(sb.Parts) > 0 {
			parts := make([]types.BodyPart, len(sb.Parts))
			for i, p := range sb.Parts {
				p.Content = r.resolveDialogRefs(p.Content)
				p.CID = r.resolveDialogRefs(p.CID)
				p.File = r.resolveDialogRefs(p.File)
				p.ContentType = r.resolveDialogRefs(p.ContentType)
				p.Disposition = r.resolveDialogRefs(p.Disposition)
				parts[i] = p
			}
			sb.Parts = parts
		}
		resolved.StructuredBody = &sb
	}
	return resolved
}

// resolveDialogRefs replaces {var} and {dialog.name.field} patterns in a string.
func (r *Runner) resolveDialogRefs(s string) string {
	// First resolve via variables (handles {pod_ip} etc)
	if r.vars != nil {
		s = r.vars.Resolve(s)
	}
	// Then resolve {dialog.name.field} patterns
	for {
		start := strings.Index(s, "{dialog.")
		if start == -1 {
			break
		}
		end := strings.Index(s[start:], "}")
		if end == -1 {
			break
		}
		ref := s[start+1 : start+end] // "dialog.name.field"
		val := r.dm.Resolve(ref)
		s = s[:start] + val + s[start+end+1:]
	}
	// Warn on any remaining unresolved {var} patterns
	remaining := s
	for {
		idx := strings.Index(remaining, "{")
		if idx == -1 {
			break
		}
		endIdx := strings.Index(remaining[idx:], "}")
		if endIdx == -1 {
			break
		}
		ref := remaining[idx : idx+endIdx+1]
		log.Printf("warning: unresolved variable %s", ref)
		remaining = remaining[idx+endIdx+1:]
	}
	return s
}

// isG711 reports a codec the WAV recorder can decode. Unknown ("") counts
// as G.711, since every pre-existing scenario negotiates it.
func isG711(codec string) bool {
	switch strings.ToUpper(codec) {
	case "", "PCMU", "PCMA":
		return true
	}
	return false
}

// headerValue reads a header from a possibly-nil header map.
func headerValue(headers map[string]string, name string) string {
	v, _ := assertpkg.HeaderValue(headers, name)
	return v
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
// the endpoint still holds a STIR result from the earlier INVITE
// (Round 13 Finding #7).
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
		if cseqMethod(cseqHeader) != "INVITE" {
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

// cseqMethod extracts the method portion of a CSeq header value per
// RFC 3261 §20.16: "CSeq: 1 INVITE" -> "INVITE". Returns "" on a
// malformed or missing CSeq.
func cseqMethod(cseq string) string {
	cseq = strings.TrimSpace(cseq)
	if cseq == "" {
		return ""
	}
	parts := strings.Fields(cseq)
	if len(parts) < 2 {
		return ""
	}
	return strings.ToUpper(parts[len(parts)-1])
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
	if step.Retransmit > 0 {
		label += fmt.Sprintf(" (+%d retransmitted)", step.Retransmit)
	}
	return label
}

// getCollectorStats returns the Stats snapshot for the named participant from
// the most recently created set of media collectors. If no collector exists for
// the participant, an empty Stats with the participant name is returned.
//
// Cluster 5 #7 (scoped): the returned snapshot is enriched with SDP-
// derived RTCP-mux indicators read from the endpoint's sticky
// Local/RemoteNegotiatedSDP fields. The runner is the integration
// point because the Collector is wire-layer only and doesn't see the
// SDP exchange.
//
// Cluster-5 #7 followup (v0.1.24): the prior implementation read
// LastSentBody()/LastReceivedBody() — those are overwritten by the
// ACK that follows the INVITE/200/ACK cycle, causing the mux markers
// to be lost by the time media-step assertions run. The sticky
// accessors added in this fix are latched only when an SDP-bearing
// message goes through, so the O/A body survives ACK.
func (r *Runner) getCollectorStats(participant string) mediapkg.Stats {
	var stats mediapkg.Stats
	if r.lastMediaCollectors != nil {
		if c, ok := r.lastMediaCollectors[participant]; ok {
			stats = c.Stats()
		}
	}
	if stats.Participant == "" {
		stats.Participant = participant
	}
	if ep, ok := r.endpoints[participant]; ok {
		// The audio section's: a=rtcp-mux under video does not mux audio.
		local, _, _ := sdp.AudioOnly(ep.LocalNegotiatedSDP())
		remote, _, _ := sdp.AudioOnly(ep.RemoteNegotiatedSDP())
		stats.LocalSDPRTCPMux = mediapkg.HasSDPRTCPMux(local)
		stats.RemoteSDPRTCPMux = mediapkg.HasSDPRTCPMux(remote)
		stats.OpaqueCodec = !isG711(ep.NegotiatedCodec())
		if rep, ok := ep.(endpoint.RTCPMuxReporter); ok {
			stats.RTCPOnRTPPort = rep.RTCPOnRTPPort()
		}
	}
	stats.SRTP = r.srtpWindow[participant]
	stats.Continuity = r.contWindow[participant]
	stats.Sources = r.sources[participant]
	return stats
}

// cnTypes are the payload types ep committed for CN.
func cnTypes(ep endpoint.Endpoint) []uint8 {
	rep, ok := ep.(endpoint.CommittedCodecReporter)
	if !ok {
		return nil
	}
	var pts []uint8
	for _, c := range rep.CommittedCodecs() {
		if strings.EqualFold(c.Name, "CN") {
			pts = append(pts, c.PayloadType)
		}
	}
	return pts
}

// takeContinuity takes, for each participant the step asserts it on, the
// rtp_continuous window (the RTP received since its previous take) and the
// ssrc_constant snapshot (every SSRC the call received so far).
func (r *Runner) takeContinuity(step types.Step) {
	for _, name := range r.trackedTargets(step, "rtp_continuous") {
		if r.contWindow == nil {
			r.contWindow = map[string]*mediapkg.ContinuityWindow{}
		}
		var w *mediapkg.ContinuityWindow
		if rep, ok := r.endpoints[name].(endpoint.ContinuityReporter); ok {
			if got, tracked := rep.TakeContinuity(); tracked {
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
		if rep, ok := r.endpoints[name].(endpoint.SSRCReporter); ok {
			if sources, tracked := rep.SSRCSources(); tracked {
				got = append([]mediapkg.SSRCCount{}, sources...)
			}
		}
		r.sources[name] = got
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
	if rep, ok := r.endpoints[participant].(endpoint.SRTPReporter); ok {
		return rep.SRTPCounts()
	}
	return mediapkg.SRTPCounts{}
}

// playGap separates repeated plays (@media.playCount). A var for tests.
var playGap = time.Second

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

// rtpCodecTables maps codec for rtp_codec, receive and send: from the
// committed session where the endpoint reports one (diago uses the same
// payload types both ways), else from its last SDP each way.
func rtpCodecTables(ep endpoint.Endpoint, codec string) (recv, sent mediapkg.PayloadTable) {
	if rep, ok := ep.(endpoint.CommittedCodecReporter); ok {
		t := mediapkg.TableFromCodecs(codec, rep.CommittedCodecs(), mediapkg.BundledFormats(ep.LocalNegotiatedSDP()))
		return t, t
	}
	return mediapkg.TableFromSDP(codec, ep.LocalNegotiatedSDP()), mediapkg.TableFromSDP(codec, ep.RemoteNegotiatedSDP())
}

// rtpProperty reports a property judged from received RTP.
func rtpProperty(ma types.MediaAssertRule) bool {
	_, dtmf := ma.Properties["dtmf"]
	_, rtpCodec := ma.Properties["rtp_codec"]
	_, onset := ma.Properties["onset"]
	return dtmf || rtpCodec || onset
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

// refreshes lists the session refreshes each participant answered without a
// step, in time order.
func (r *Runner) refreshes() []Refresh {
	var out []Refresh
	for name, ep := range r.endpoints {
		rep, ok := ep.(endpoint.RefreshReporter)
		if !ok {
			continue
		}
		for _, a := range rep.AutoAnswered() {
			out = append(out, Refresh{Participant: name, Method: a.Method, CSeq: a.CSeq, At: a.At, Err: a.Err})
		}
	}
	slices.SortFunc(out, func(a, b Refresh) int { return a.At.Compare(b.At) })
	return out
}
