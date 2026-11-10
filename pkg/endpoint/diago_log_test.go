package endpoint

import (
	"bytes"
	"fmt"
	"log"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/emiago/diago/media"
	"github.com/stretchr/testify/require"
)

//nolint:paralleltest // swaps the default logger
func TestQuietPT(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	for _, tc := range []struct {
		name string
		log  func(*slog.Logger)
		want string
	}{
		{name: "unsupported payload type", log: func(l *slog.Logger) { l.Warn(unsupportedPT, "pt", uint8(13)) }},
		{name: "unsupported payload type with attrs", log: func(l *slog.Logger) { l.With("call", "a").Warn(unsupportedPT, "pt", uint8(8)) }},
		{name: "other message", log: func(l *slog.Logger) { l.Warn("Growing Decrypted RTP buffer", "diff", 4) }, want: "Growing"},
		{name: "other message with attrs", log: func(l *slog.Logger) { l.With("call", "a").Warn("RTP Source lock") }, want: "call=a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			buf.Reset()
			tc.log(media.DefaultLogger())
			if tc.want == "" {
				require.Empty(t, buf.String())
				return
			}
			require.True(t, strings.Contains(buf.String(), tc.want), buf.String())
		})
	}
}

// A logger set before sipmaid's init, by the embedder or another package,
// is wrapped, not replaced.
func TestQuietenKeepsSetLogger(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	l := quieten(slog.New(slog.NewTextHandler(&buf, nil)).With("app", "x"))
	l.Warn(unsupportedPT, "pt", uint8(13))
	require.Empty(t, buf.String())
	l.Warn("RTP Source lock")
	require.Contains(t, buf.String(), "app=x")
}

// RTP on a type outside the codecs is reported, except the call's
// negotiated CN.
//
//nolint:paralleltest // swaps the default logger
func TestReportUnknownPT(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	cn := []byte("v=0\r\nm=audio 4000 RTP/AVP 0 118\r\na=rtpmap:118 CN/8000\r\n")
	plain := []byte("v=0\r\nm=audio 4000 RTP/AVP 0\r\n")
	for _, tc := range []struct {
		name              string
		active, committed []byte
		pt                uint8
		report            bool
	}{
		{name: "negotiated dynamic CN", active: cn, committed: cn, pt: 118},
		{name: "CN this side did not offer", active: plain, committed: cn, pt: 118, report: true},
		{name: "unnegotiated static CN", active: plain, committed: plain, pt: 13, report: true},
		{name: "other type beside negotiated CN", active: cn, committed: cn, pt: 8, report: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			buf.Reset()
			d := &Diago{name: "uas"}
			c := newCall()
			c.media.do(func() { c.media.active, c.media.committed = tc.active, tc.committed })
			d.reportUnknownPT(c, tc.pt)
			require.Equal(t, tc.report, strings.Contains(buf.String(), fmt.Sprintf("payload type %d,", tc.pt)), buf.String())
		})
	}
}
