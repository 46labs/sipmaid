package endpoint

import (
	"context"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/emiago/sipgo/sip"

	assertpkg "github.com/46labs/sipmaid/pkg/assert"
	"github.com/46labs/sipmaid/pkg/dialog"
	"github.com/46labs/sipmaid/pkg/sdp"
	"github.com/46labs/sipmaid/pkg/types"
)

// @session.refresh answer: a confirmed dialog's peer refreshing the session
// (RFC 4028) with a re-INVITE that repeats the committed description, or a
// bodyless UPDATE, is answered 200 OK without a step. The request runs the
// handler's usual offer/answer and dialog handling; it is kept from steps
// and request ordinals, and its 200 is built as a scripted one's. sipmaid
// does not support the timer extension, so the 200 carries no
// Session-Expires and the peer keeps refreshing (RFC 4028 §7.2).

// AutoAnswer is a session refresh answered without a step; Err is why its
// 200 did not go out.
type AutoAnswer struct {
	Method string
	CSeq   uint32
	At     time.Time
	Err    error
}

// RefreshReporter is implemented by endpoints that answer session refreshes.
type RefreshReporter interface {
	AutoAnswered() []AutoAnswer
}

// AnswerRefreshes turns on answering session refreshes without a step.
func (d *Diago) AnswerRefreshes(on bool) { d.refreshes.Store(on) }

// AutoAnswered lists the current call's refreshes answered without a step,
// once those in flight have their outcome.
func (d *Diago) AutoAnswered() []AutoAnswer {
	c := d.currentCall
	c.mu.Lock()
	defer c.mu.Unlock()
	for c.autoInFlight > 0 {
		c.autoDone.Wait()
	}
	return append([]AutoAnswer(nil), c.autoAnswered...)
}

// refreshCandidate is what an in-dialog request is checked against, taken
// before its own offer/answer and ownership changes, under offerMu.
type refreshCandidate struct {
	idle   bool   // confirmed, no update owner, no offer open either way
	origin string // the committed remote description's o= line
}

// refreshSnapshot reads ds and the call before the request touches them.
// Caller holds c.offerMu.
func refreshSnapshot(c *call, ds *dialog.State) refreshCandidate {
	phase := ds.CurrentPhase()
	owner, _ := ds.UpdateOwner()
	if (phase != dialog.PhaseAnswered && phase != dialog.PhaseHeld) || owner != dialog.RoleNone ||
		ds.OfferState() != dialog.OfferNone || c.offersOut != 0 {
		return refreshCandidate{}
	}
	var committed []byte
	c.media.do(func() { committed = c.media.committed })
	return refreshCandidate{idle: true, origin: originLine(committed)}
}

// refresh reports a request that only refreshes the session: an UPDATE
// with no body at all, or an SDP offer whose o= session id and version
// repeat the committed one's (RFC 3264 §8: an unchanged version is an
// unchanged description).
func (r refreshCandidate) refresh(method string, role SDPRole, bodyless bool, offer []byte) bool {
	switch {
	case !r.idle:
		return false
	case bodyless:
		return method == "UPDATE"
	}
	return role == SDPRoleOffer && r.origin != "" && originLine(offer) == r.origin
}

// originLine is the session id and version of body's o= line, "" without
// a well-formed one.
func originLine(body []byte) string {
	session, _ := sdp.Split(body)
	for _, l := range session {
		if f := strings.Fields(strings.TrimPrefix(l, "o=")); strings.HasPrefix(l, "o=") && len(f) == 6 {
			return f[1] + " " + f[2]
		}
	}
	return ""
}

// answerRefresh sends the 200 to a refresh the handler kept from steps.
func (d *Diago) answerRefresh(ctx context.Context, c *call, pt pendingTransaction, method string) {
	a := AutoAnswer{Method: method, CSeq: cseqNo(pt.req), At: time.Now()}
	step := types.Step{Type: types.StepTypeResponse, StatusCode: 200, Auto: true}
	if a.Err = d.respondTo(ctx, c, pt, step); a.Err != nil {
		log.Printf("diago %q: answer %s refresh CSeq %d: %v", d.name, method, a.CSeq, a.Err)
	}
	c.mu.Lock()
	c.autoAnswered = append(c.autoAnswered, a)
	c.autoInFlight--
	c.autoDone.Broadcast()
	c.mu.Unlock()
}

// outboundOffer counts an outbound in-dialog INVITE, UPDATE or PRACK
// transaction; the returned func ends it, once.
func (c *call) outboundOffer() func() {
	c.offerMu.Lock()
	c.offersOut++
	c.offerMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			c.offerMu.Lock()
			c.offersOut--
			c.offerMu.Unlock()
		})
	}
}

// latchSentSDP records the SDP of a response no step sent as the call's
// local description, leaving the last-sent message steps assert on.
func latchSentSDP(c *call, res *sip.Response) {
	ct, _ := assertpkg.HeaderValue(messageHeaders(res.Headers()), "Content-Type")
	if body := sdpFromBody(ct, res.Body()); len(body) > 0 {
		c.mu.Lock()
		c.localNegotiatedSDP, c.localOwner = body, inboundReq{}
		c.mu.Unlock()
	}
}

// inDialog reports req as ds's own: its Call-ID and both tags are ds's, not
// a fallback to the active dialog (a stray request is the scenario's, to
// answer 481 or not).
func inDialog(ds *dialog.State, req *sip.Request) bool {
	if ds == nil || !hasToTag(req) {
		return false
	}
	id := ds.Identity()
	toTag, _ := req.To().Params.Get("tag")
	var fromTag string
	if from := req.From(); from != nil {
		fromTag, _ = from.Params.Get("tag")
	}
	return id.CallID == msgCallID(req) && id.LocalTag == toTag && id.RemoteTag == fromTag
}
