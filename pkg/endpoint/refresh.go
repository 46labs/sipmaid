package endpoint

import (
	"context"
	"log"
	"slices"
	"strconv"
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

// AutoAnswer is a session refresh or an OPTIONS answered without a step;
// Status is what went out, 0 for none, and Err why it did not.
type AutoAnswer struct {
	Method string
	CSeq   uint32
	At     time.Time
	Status int
	Err    error
}

// AnswerRefreshes turns on answering session refreshes without a step.
func (d *Diago) AnswerRefreshes(on bool) { d.refreshes.Store(on) }

// autoAnswered lists c's refreshes and OPTIONS answered without a step,
// once those in flight have their outcome.
func (d *Diago) autoAnswered(c *call) []AutoAnswer {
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
	idle      bool   // confirmed, no update owner, no offer open either way
	origin    string // the committed remote description's o= id and version
	committed []byte // the committed remote description
	noMux     bool   // rtcp_mux is off: the answer leaves an offered a=rtcp-mux out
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
	return refreshCandidate{idle: true, origin: originKey(committed), committed: committed}
}

// refresh reports a request that only refreshes the session: an UPDATE
// with no body at all, an SDP offer whose o= session id and version repeat
// the committed one's (RFC 3264 §8: an unchanged version is an unchanged
// description), or one with the same session id, a higher version and the
// same media (sameAudio) with the m= payload types in any order. The last
// is an interop rule, not RFC 3264's: a media anchor re-versions a body it
// forwards changed in form only (#65), and FreeSWITCH re-offers a refresh
// with the negotiated payload types first. A participant without rtcp_mux
// also takes an a=rtcp-mux the committed description lacks as the same
// media: its answer declines it (RFC 5761 §5.1.1), as the first answer did,
// and FreeSWITCH offers it again in a refresh after a re-INVITE it answered.
func (r refreshCandidate) refresh(method string, role SDPRole, bodyless bool, offer []byte) bool {
	switch {
	case !r.idle:
		return false
	case bodyless:
		return method == "UPDATE"
	}
	if role != SDPRoleOffer || r.origin == "" {
		return false
	}
	if originKey(offer) == r.origin {
		return true
	}
	if r.noMux && !sdp.Has(r.committed, "a=rtcp-mux") {
		offer = applySDP(offer, &types.SDPConfig{RTCPMux: new(false)})
	}
	next, ok := sdp.ParseOrigin(offer)
	was, wasOK := sdp.ParseOrigin(r.committed)
	return ok && wasOK && next.ID == was.ID && next.Version > was.Version && sameAudio(sortedFormats(offer), sortedFormats(r.committed))
}

// sortedFormats returns body with the payload types of each m= line in
// ascending order.
func sortedFormats(body []byte) []byte {
	lines := strings.SplitAfter(string(body), "\n")
	for i, l := range lines {
		if !strings.HasPrefix(l, "m=") {
			continue
		}
		end := len(strings.TrimRight(l, "\r\n"))
		f := strings.Fields(l[:end])
		if len(f) > 4 {
			slices.Sort(f[3:])
			lines[i] = strings.Join(f, " ") + l[end:]
		}
	}
	return []byte(strings.Join(lines, ""))
}

// originKey is the session id and version of body's o= line, "" without a
// well-formed one.
func originKey(body []byte) string {
	o, ok := sdp.ParseOrigin(body)
	if !ok {
		return ""
	}
	return strconv.FormatUint(o.ID, 10) + " " + strconv.FormatUint(o.Version, 10)
}

// answerRefresh sends the 200 to a refresh the handler kept from steps.
func (d *Diago) answerRefresh(ctx context.Context, c *call, pt pendingTransaction, method string) {
	a := AutoAnswer{Method: method, CSeq: cseqNo(pt.req), At: time.Now(), Status: 200}
	step := types.Step{Type: types.StepTypeResponse, StatusCode: 200, Auto: true}
	if a.Err = d.respondTo(ctx, c, pt, step); a.Err != nil {
		log.Printf("diago %q: answer %s refresh CSeq %d: %v", d.name, method, a.CSeq, a.Err)
	}
	c.recordAuto(a)
}

// recordAuto lists a, an answer counted in flight when its request was logged.
func (c *call) recordAuto(a AutoAnswer) {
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
	return id.CallID == msgCallID(req) && id.LocalTag == tagOf(req.To()) && id.RemoteTag == tagOf(req.From())
}
