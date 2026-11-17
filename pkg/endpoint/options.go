package endpoint

import (
	"context"
	"log"
	"net"
	"slices"
	"strconv"
	"time"

	"github.com/emiago/sipgo/sip"

	"github.com/46labs/sipmaid/pkg/types"
)

// @options.answer: an out-of-dialog OPTIONS (no To tag) that no step claimed
// is answered here with the participant's status, or received and left
// unanswered with none. It and its reply are logged Auto and Probe: no step
// sees them, the audit skips them, and they are no activity for its quiet
// wait. @assert.every still reads the request.

// AnswerOptions sets how the endpoint treats an unclaimed out-of-dialog
// OPTIONS: 0 goes to the scenario, types.OptionsNone receives it, any other
// is the status it is answered with.
func (s *Session) AnswerOptions(status int) { s.d.optionsAnswer.Store(int32(status)) } //nolint:gosec // a SIP status

// optionsClaim keeps an OPTIONS for a step: one whose Via chain has sentBy,
// or any when "".
type optionsClaim struct{ sentBy string }

// ClaimOptions keeps the next OPTIONS the endpoint receives from sentBy
// (another endpoint's SentBy, "" for any sender) for the scenario; release
// gives the claim back if none took it.
func (s *Session) ClaimOptions(sentBy string) (release func()) {
	d, claim := s.d, &optionsClaim{sentBy: sentBy}
	d.optionsMu.Lock()
	d.optionsClaims = append(d.optionsClaims, claim)
	d.optionsMu.Unlock()
	return func() {
		d.optionsMu.Lock()
		d.optionsClaims = slices.DeleteFunc(d.optionsClaims, func(c *optionsClaim) bool { return c == claim })
		d.optionsMu.Unlock()
	}
}

// SentBy is the sent-by of the Via this endpoint puts on its requests.
func (s *Session) SentBy() string {
	return net.JoinHostPort(s.d.advHost, strconv.Itoa(s.d.advPort))
}

// autoOptions reports the status an inbound OPTIONS is answered with
// (types.OptionsNone for none), false when it is the scenario's: in dialog,
// claimed, or with @options.answer off. Every OPTIONS takes the oldest claim
// it matches, so a step's in-dialog one does not leave its claim to a later
// probe.
func (d *Diago) autoOptions(req *sip.Request) (int, bool) {
	if req.Method != sip.OPTIONS {
		return 0, false
	}
	sentBys := viaSentBys(req)
	d.optionsMu.Lock()
	i := slices.IndexFunc(d.optionsClaims, func(c *optionsClaim) bool { return c.sentBy == "" || slices.Contains(sentBys, c.sentBy) })
	claimed := i >= 0
	if claimed {
		d.optionsClaims = slices.Delete(d.optionsClaims, i, i+1)
	}
	d.optionsMu.Unlock()
	status := int(d.optionsAnswer.Load())
	return status, !claimed && status != 0 && !hasToTag(req)
}

// answerOptions answers req, or with none holds its transaction unanswered
// until the endpoint stops, so a retransmission is not a second OPTIONS.
func (d *Diago) answerOptions(ctx context.Context, c *call, req *sip.Request, tx sip.ServerTransaction, status int) {
	entry := d.inboundLog(req)
	entry.Auto, entry.Probe = true, true
	c.mu.Lock()
	c.logMessage(entry)
	c.autoInFlight++
	c.mu.Unlock()
	a := AutoAnswer{Method: string(req.Method), CSeq: cseqNo(req), At: time.Now()}
	if status != types.OptionsNone {
		a.Status = status
		step := types.Step{Type: types.StepTypeResponse, StatusCode: status, Auto: true}
		if a.Err = d.respondTo(ctx, c, pendingTransaction{tx: tx, req: req}, step); a.Err != nil {
			log.Printf("diago %q: answer OPTIONS CSeq %d: %v", d.name, a.CSeq, a.Err)
		}
	}
	c.recordAuto(a)
	if status == types.OptionsNone {
		select {
		case <-tx.Done():
		case <-ctx.Done():
		}
	}
}

// viaSentBys is every sent-by in req's Via chain.
func viaSentBys(req *sip.Request) []string {
	parser := sip.HeadersParser(sip.DefaultHeadersParser())
	var out []string
	for _, h := range req.GetHeaders("Via") {
		hops, err := parser.ParseHeader(nil, []byte("Via: "+h.Value()))
		if err != nil {
			continue
		}
		for _, hop := range hops {
			if v, ok := hop.(*sip.ViaHeader); ok {
				out = append(out, net.JoinHostPort(v.Host, strconv.Itoa(v.Port)))
			}
		}
	}
	return out
}
