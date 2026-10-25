package endpoint

import (
	"context"
	"log/slog"

	"github.com/emiago/diago/media"
)

// unsupportedPT is diago's warning for a packet on a new SSRC whose payload
// type is not among the session's codecs (media/rtp_session.go ReadRTP).
const unsupportedPT = "Received RTP with unsupported payload_type"

// diago logs that warning per packet and without the call, and comfort
// noise commonly rides its own SSRC (RFC 3389), so a CN stream floods it.
// The receive pump reports each such payload type once per call instead,
// leaving out the call's negotiated CN (rtpPath.unknownPT).
func init() { media.SetDefaultLogger(quieten(media.DefaultLogger())) }

// quieten wraps l, diago's current logger, in quietPT. Unset, diago falls
// back to slog's default, which quietPT then follows.
// A logger set after init replaces this one, and the warning with it.
func quieten(l *slog.Logger) *slog.Logger {
	if l == slog.Default() {
		return slog.New(quietPT{})
	}
	return slog.New(quietPT{l.Handler()})
}

// quietPT drops diago's unsupported payload type warning and hands
// everything else to inner, or to slog's default handler when inner is nil,
// so an embedder's slog.SetDefault still applies.
type quietPT struct{ inner slog.Handler }

func (q quietPT) handler() slog.Handler {
	if q.inner != nil {
		return q.inner
	}
	return slog.Default().Handler()
}

func (q quietPT) Enabled(ctx context.Context, l slog.Level) bool {
	return q.handler().Enabled(ctx, l)
}

func (q quietPT) Handle(ctx context.Context, r slog.Record) error {
	if r.Message == unsupportedPT {
		return nil
	}
	return q.handler().Handle(ctx, r)
}

func (q quietPT) WithAttrs(as []slog.Attr) slog.Handler {
	return quietPT{q.handler().WithAttrs(as)}
}

func (q quietPT) WithGroup(name string) slog.Handler {
	return quietPT{q.handler().WithGroup(name)}
}
