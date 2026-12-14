package endpoint

import (
	"errors"
	"testing"

	"github.com/emiago/sipgo/sip"
	"github.com/stretchr/testify/require"
)

// racingServerTx answers Respond with respondErr; Err reports before until
// Respond runs.
type racingServerTx struct {
	sip.ServerTransaction
	before, respondErr error
	responded          bool
}

func (f *racingServerTx) Err() error {
	if f.responded {
		return f.respondErr
	}
	return f.before
}

func (f *racingServerTx) Respond(*sip.Response) error {
	f.responded = true
	return f.respondErr
}

func TestRespondTx(t *testing.T) {
	t.Parallel()

	transportErr := errors.Join(errors.New("write: broken pipe"), sip.ErrTransactionTransport)
	for _, tc := range []struct {
		name       string
		transport  string
		method     sip.RequestMethod
		status     int
		before     error
		respondErr error
		want       error
	}{
		{name: "sent", method: sip.NOTIFY, status: 200},
		{name: "timer J ran first after a final", method: sip.NOTIFY, status: 200, respondErr: sip.ErrTransactionTerminated},
		{name: "timer J ran first after a failure final", method: sip.MESSAGE, status: 486, respondErr: sip.ErrTransactionTerminated},
		{name: "already terminated", method: sip.NOTIFY, status: 200, before: sip.ErrTransactionTerminated, respondErr: sip.ErrTransactionTerminated, want: sip.ErrTransactionTerminated},
		{name: "transport failure", method: sip.NOTIFY, status: 200, respondErr: transportErr, want: sip.ErrTransactionTransport},
		{name: "provisional", method: sip.NOTIFY, status: 100, respondErr: sip.ErrTransactionTerminated, want: sip.ErrTransactionTerminated},
		{name: "INVITE has no timer J", method: sip.INVITE, status: 200, respondErr: sip.ErrTransactionTerminated, want: sip.ErrTransactionTerminated},
		{name: "UDP timer J is 64*T1", transport: "UDP", method: sip.NOTIFY, status: 200, respondErr: sip.ErrTransactionTerminated, want: sip.ErrTransactionTerminated},
		{name: "TLS", transport: "TLS", method: sip.NOTIFY, status: 200, respondErr: sip.ErrTransactionTerminated},
		{name: "CANCEL while the 100 is sent", method: sip.INVITE, status: 100, respondErr: sip.ErrTransactionCanceled},
		{name: "a 180 after a CANCEL", method: sip.INVITE, status: 180, before: sip.ErrTransactionCanceled, respondErr: sip.ErrTransactionCanceled},
		{name: "the 487 to a CANCELed INVITE", method: sip.INVITE, status: 487, before: sip.ErrTransactionCanceled, respondErr: sip.ErrTransactionCanceled},
		{name: "a 200 after a CANCEL", method: sip.INVITE, status: 200, before: sip.ErrTransactionCanceled, respondErr: sip.ErrTransactionCanceled, want: sip.ErrTransactionCanceled},
		{name: "a canceled non-INVITE", method: sip.NOTIFY, status: 100, respondErr: sip.ErrTransactionCanceled, want: sip.ErrTransactionCanceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := sip.NewRequest(tc.method, sip.Uri{Host: "127.0.0.1"})
			transport := tc.transport
			if transport == "" {
				transport = "TCP"
			}
			req.SetTransport(transport)
			res := sip.NewResponseFromRequest(req, tc.status, "", nil)
			err := respondTx(&racingServerTx{before: tc.before, respondErr: tc.respondErr}, req, res)
			if tc.want == nil {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, tc.want)
		})
	}
}
