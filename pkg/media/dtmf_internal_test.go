package media

import "testing"

// parseDTMFEvents is an internal helper; its nil guard isn't reachable
// via OnRTPRead (the caller dereferences pkt.SSRC before calling
// parseDTMFEvents), but the guard hardens any future caller against a
// nil pointer dereference. Cover it explicitly so coverage reflects
// the defensive surface.
func TestParseDTMFEvents_NilPacket_ReturnsNil(t *testing.T) {
	t.Parallel()
	got := parseDTMFEvents(nil)
	if got != nil {
		t.Errorf("parseDTMFEvents(nil) = %v, want nil", got)
	}
}
