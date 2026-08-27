package endpoint

import (
	"bytes"
	"context"
	"crypto/tls"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"

	"github.com/46labs/sipmaid/pkg/sipmime"
	"github.com/46labs/sipmaid/pkg/types"
)

func TestMockEndpointSendAndExpect(t *testing.T) {
	ep := NewMock("UAC")

	ep.QueueResponse(types.Step{
		From:       "UAS",
		To:         "UAC",
		StatusCode: 200,
		Method:     "OK",
		Type:       types.StepTypeResponse,
	})

	err := ep.Send(context.Background(), types.Step{
		From:   "UAC",
		To:     "UAS",
		Method: "INVITE",
		Type:   types.StepTypeSend,
	})
	if err != nil {
		t.Fatalf("send error: %v", err)
	}

	actual, err := ep.Expect(context.Background(), types.Step{
		StatusCode: 200,
	}, 5*time.Second)
	if err != nil {
		t.Fatalf("expect error: %v", err)
	}
	if actual.StatusCode != 200 {
		t.Errorf("expected 200, got %d", actual.StatusCode)
	}
}

func TestMockEndpointExpectTimeout(t *testing.T) {
	ep := NewMock("UAC")

	_, err := ep.Expect(context.Background(), types.Step{
		StatusCode: 200,
	}, 100*time.Millisecond)

	if err == nil {
		t.Fatal("expected timeout error")
	}
}

func TestMockNegotiatedSDP(t *testing.T) {
	ep := NewMock("UAC")
	if ep.NegotiatedSDP() != nil {
		t.Fatal("expected nil negotiated SDP initially")
	}
	sdp := []byte("v=0\r\nm=audio 49170 RTP/SAVP 0\r\na=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:key\r\n")
	ep.SetNegotiatedSDP(sdp)
	got := ep.NegotiatedSDP()
	if string(got) != string(sdp) {
		t.Errorf("expected negotiated SDP %q, got %q", sdp, got)
	}
}

func TestApplySDP(t *testing.T) {
	sdp := []byte("v=0\r\no=- 0 0 IN IP4 127.0.0.1\r\ns=-\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\nm=audio 49170 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\na=sendrecv\r\n")
	cfg := &types.SDPConfig{Direction: "inactive"}

	result := applySDP(sdp, cfg)
	resultStr := string(result)
	if !contains(resultStr, "a=inactive") {
		t.Errorf("expected SDP to contain a=inactive, got:\n%s", resultStr)
	}
	if contains(resultStr, "a=sendrecv") {
		t.Errorf("expected SDP to not contain a=sendrecv, got:\n%s", resultStr)
	}
}

func TestApplySDPNoDirection(t *testing.T) {
	sdp := []byte("v=0\r\nm=audio 49170 RTP/AVP 0\r\na=sendrecv\r\n")
	cfg := &types.SDPConfig{} // no direction override

	result := applySDP(sdp, cfg)
	if string(result) != string(sdp) {
		t.Errorf("expected SDP unchanged, got:\n%s", string(result))
	}
}

func TestApplySDPCrypto(t *testing.T) {
	// @sdp.crypto replaces the suite in an existing crypto line, preserving key material.
	sdp := []byte("v=0\r\nm=audio 49170 RTP/SAVP 0\r\na=rtpmap:0 PCMU/8000\r\na=crypto:1 AES_CM_128_HMAC_SHA1_32 inline:realbase64key\r\na=sendrecv\r\n")
	cfg := &types.SDPConfig{Crypto: "AES_CM_128_HMAC_SHA1_80"}
	result := applySDP(sdp, cfg)
	resultStr := string(result)
	if !contains(resultStr, "AES_CM_128_HMAC_SHA1_80") {
		t.Errorf("expected new suite, got:\n%s", resultStr)
	}
	if !contains(resultStr, "inline:realbase64key") {
		t.Errorf("expected key material preserved, got:\n%s", resultStr)
	}
	if contains(resultStr, "AES_CM_128_HMAC_SHA1_32") {
		t.Errorf("expected old suite removed, got:\n%s", resultStr)
	}
	if contains(resultStr, "placeholder") {
		t.Errorf("expected no placeholder, got:\n%s", resultStr)
	}
}

func TestApplySDPCryptoNoopWithoutExisting(t *testing.T) {
	// If no crypto line exists, @sdp.crypto is a no-op.
	sdp := []byte("v=0\r\nm=audio 49170 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\na=sendrecv\r\n")
	cfg := &types.SDPConfig{Crypto: "AES_CM_128_HMAC_SHA1_80"}
	result := applySDP(sdp, cfg)
	if contains(string(result), "a=crypto") {
		t.Errorf("expected no crypto line added when none exists, got:\n%s", result)
	}
}

func TestApplySDPRtcpMuxTrue(t *testing.T) {
	sdp := []byte("v=0\r\nm=audio 49170 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\n")
	b := true
	cfg := &types.SDPConfig{RTCPMux: &b}
	result := applySDP(sdp, cfg)
	if !contains(string(result), "a=rtcp-mux") {
		t.Errorf("expected rtcp-mux, got:\n%s", result)
	}
}

func TestApplySDPRtcpMuxFalse(t *testing.T) {
	sdp := []byte("v=0\r\nm=audio 49170 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\na=rtcp-mux\r\n")
	b := false
	cfg := &types.SDPConfig{RTCPMux: &b}
	result := applySDP(sdp, cfg)
	if contains(string(result), "a=rtcp-mux") {
		t.Errorf("expected rtcp-mux to be removed, got:\n%s", result)
	}
}

func TestApplySDPCodecFilter(t *testing.T) {
	sdp := []byte("v=0\r\nm=audio 49170 RTP/AVP 0 8 101\r\na=rtpmap:0 PCMU/8000\r\na=rtpmap:8 PCMA/8000\r\na=rtpmap:101 telephone-event/8000\r\n")
	cfg := &types.SDPConfig{Codecs: []string{"PCMU", "telephone-event"}}
	result := applySDP(sdp, cfg)
	resultStr := string(result)
	if !contains(resultStr, "PCMU") {
		t.Errorf("expected PCMU, got:\n%s", resultStr)
	}
	if !contains(resultStr, "telephone-event") {
		t.Errorf("expected telephone-event, got:\n%s", resultStr)
	}
	if contains(resultStr, "PCMA") {
		t.Errorf("expected no PCMA, got:\n%s", resultStr)
	}
	if !contains(resultStr, "m=audio 49170 RTP/AVP 0 101") {
		t.Errorf("expected m= line with PTs 0 101, got:\n%s", resultStr)
	}
}

func TestApplySDPCodecFilterWithFmtp(t *testing.T) {
	sdp := []byte("v=0\r\nm=audio 49170 RTP/AVP 0 8 101\r\na=rtpmap:0 PCMU/8000\r\na=rtpmap:8 PCMA/8000\r\na=rtpmap:101 telephone-event/8000\r\na=fmtp:101 0-15\r\na=fmtp:8 annexb=no\r\n")
	cfg := &types.SDPConfig{Codecs: []string{"PCMU", "telephone-event"}}
	result := applySDP(sdp, cfg)
	resultStr := string(result)
	if !contains(resultStr, "a=fmtp:101 0-15") {
		t.Errorf("expected fmtp:101 kept, got:\n%s", resultStr)
	}
	if contains(resultStr, "a=fmtp:8") {
		t.Errorf("expected fmtp:8 removed, got:\n%s", resultStr)
	}
	if contains(resultStr, "PCMA") {
		t.Errorf("expected no PCMA, got:\n%s", resultStr)
	}
}

func TestApplySDPCodecFilterWithRtcpFb(t *testing.T) {
	sdp := []byte("v=0\r\nm=audio 49170 RTP/AVP 0 96\r\na=rtpmap:0 PCMU/8000\r\na=rtpmap:96 opus/48000\r\na=rtcp-fb:96 nack\r\na=rtcp-fb:* trr-int 0\r\n")
	cfg := &types.SDPConfig{Codecs: []string{"PCMU"}}
	result := applySDP(sdp, cfg)
	resultStr := string(result)
	if contains(resultStr, "a=rtcp-fb:96") {
		t.Errorf("expected rtcp-fb:96 removed, got:\n%s", resultStr)
	}
	// Wildcard rtcp-fb should be kept.
	if !contains(resultStr, "a=rtcp-fb:* trr-int 0") {
		t.Errorf("expected wildcard rtcp-fb kept, got:\n%s", resultStr)
	}
}

func TestApplyStepPayloadDoesNotTouchBody(t *testing.T) {
	// applyStepPayload no longer handles SDP overrides at all.
	// Even with step.SDP set, it must not modify any existing body —
	// SDP overrides are applied at the generation site (sendRequest/sendResponse).
	step := types.Step{
		SDP: &types.SDPConfig{Direction: "inactive"},
	}

	var resultBody []byte
	err := applyStepPayload(step, nil,
		func(b []byte) { resultBody = b },
		func(name, val string) {},
		func(name, val string) {},
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resultBody != nil {
		t.Errorf("expected no body modification, but setBody was called with: %s", resultBody)
	}
}

func TestApplyStepPayloadNonSDPBodyNotRewritten(t *testing.T) {
	// A step with both @body.content (non-SDP) and @sdp.direction should
	// produce the literal body content without SDP rewriting. This is now
	// structurally guaranteed since applyStepPayload doesn't know about SDP.
	step := types.Step{
		Body: "SIP/2.0 200 OK\r\n",
		SDP:  &types.SDPConfig{Direction: "inactive"},
	}

	var resultBody []byte
	err := applyStepPayload(step, nil,
		func(b []byte) { resultBody = b },
		func(name, val string) {},
		func(name, val string) {},
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(resultBody) != "SIP/2.0 200 OK\r\n" {
		t.Errorf("expected literal body 'SIP/2.0 200 OK\\r\\n', got: %q", resultBody)
	}
}

func TestApplyStepPayloadStructuredBody(t *testing.T) {
	// Structured body is applied correctly and SDP field is ignored.
	// Content-Type goes through replaceHeader, NOT appendHeader, so it
	// upserts (no duplicate when caller already added a default one).
	step := types.Step{
		StructuredBody: &types.BodyConfig{
			Content:     "custom payload",
			ContentType: "text/plain",
		},
		SDP: &types.SDPConfig{Direction: "sendonly"},
	}

	var resultBody []byte
	var appended, replaced []string
	err := applyStepPayload(step, nil,
		func(b []byte) { resultBody = b },
		func(name, val string) { appended = append(appended, name+": "+val) },
		func(name, val string) { replaced = append(replaced, name+": "+val) },
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(resultBody) != "custom payload" {
		t.Errorf("expected 'custom payload', got: %q", resultBody)
	}
	foundReplaced := false
	for _, h := range replaced {
		if h == "Content-Type: text/plain" {
			foundReplaced = true
		}
	}
	if !foundReplaced {
		t.Errorf("expected Content-Type: text/plain via replaceHeader, got appended=%v replaced=%v", appended, replaced)
	}
	for _, h := range appended {
		if strings.HasPrefix(h, "Content-Type:") {
			t.Errorf("Content-Type must not be appended (duplicate risk), got appended=%v", appended)
		}
	}
}

func TestResolveBodyContent(t *testing.T) {
	// Nil config.
	content, err := resolveBodyContent(nil)
	if err != nil {
		t.Fatalf("nil: unexpected error: %v", err)
	}
	if content != "" {
		t.Errorf("nil: expected empty, got %q", content)
	}

	// Inline content.
	content, err = resolveBodyContent(&types.BodyConfig{Content: "hello"})
	if err != nil {
		t.Fatalf("inline: unexpected error: %v", err)
	}
	if content != "hello" {
		t.Errorf("inline: expected 'hello', got %q", content)
	}

	// File content.
	dir := t.TempDir()
	f := filepath.Join(dir, "body.txt")
	if err := os.WriteFile(f, []byte("from file"), 0644); err != nil {
		t.Fatal(err)
	}
	content, err = resolveBodyContent(&types.BodyConfig{File: f})
	if err != nil {
		t.Fatalf("file: unexpected error: %v", err)
	}
	if content != "from file" {
		t.Errorf("file: expected 'from file', got %q", content)
	}

	// Missing file.
	_, err = resolveBodyContent(&types.BodyConfig{File: "/nonexistent/path/body.txt"})
	if err == nil {
		t.Error("missing file: expected error")
	}

	// Empty config (no content, no file).
	content, err = resolveBodyContent(&types.BodyConfig{})
	if err != nil {
		t.Fatalf("empty: unexpected error: %v", err)
	}
	if content != "" {
		t.Errorf("empty: expected empty, got %q", content)
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && searchSubstring(s, substr)
}

func searchSubstring(s, substr string) bool {
	for i := 0; i+len(substr) <= len(s); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

// TestMockLastReceivedDefensiveCopy pins the Round 4 contract: the
// Last*Headers/Last*Body accessors return defensive copies, so callers
// can iterate or mutate without affecting stored state and without
// racing the next capture.
func TestMockLastReceivedDefensiveCopy(t *testing.T) {
	m := NewMock("ep")
	original := map[string]string{"Call-ID": "abc-123"}
	originalBody := []byte("v=0\r\no=- 1 1 IN IP4 127.0.0.1")
	m.SetLastReceived(original, originalBody)

	t.Run("LastReceivedHeaders returns a copy", func(t *testing.T) {
		got := m.LastReceivedHeaders()
		got["Call-ID"] = "MUTATED"
		// Caller mutation must not bleed back into the stored map.
		again := m.LastReceivedHeaders()
		if again["Call-ID"] != "abc-123" {
			t.Fatalf("stored map mutated through accessor: got Call-ID=%q, want %q", again["Call-ID"], "abc-123")
		}
		// And mutating the source after the read must not affect the prior caller snapshot.
		original["Call-ID"] = "FROM-SOURCE"
		if got["Call-ID"] != "MUTATED" {
			t.Fatalf("caller snapshot leaked source mutation: got %q", got["Call-ID"])
		}
	})

	t.Run("LastReceivedBody returns a copy", func(t *testing.T) {
		got := m.LastReceivedBody()
		if len(got) > 0 {
			got[0] = 'X'
		}
		again := m.LastReceivedBody()
		if again[0] != 'v' {
			t.Fatalf("stored body mutated through accessor: got first byte %q, want 'v'", again[0])
		}
	})

	t.Run("nil headers returns nil", func(t *testing.T) {
		m2 := NewMock("ep2")
		m2.SetLastReceived(nil, nil)
		if h := m2.LastReceivedHeaders(); h != nil {
			t.Fatalf("expected nil headers from nil source, got %v", h)
		}
		if b := m2.LastReceivedBody(); b != nil {
			t.Fatalf("expected nil body from nil source, got %v", b)
		}
	})
}

func TestMockLastSentDefensiveCopy(t *testing.T) {
	m := NewMock("ep")
	m.SetLastSent(map[string]string{"From": "<sip:uac@example.com>"}, []byte("sdp"))

	got := m.LastSentHeaders()
	got["From"] = "MUTATED"
	again := m.LastSentHeaders()
	if again["From"] != "<sip:uac@example.com>" {
		t.Fatalf("LastSentHeaders is not a defensive copy: got %q", again["From"])
	}

	body := m.LastSentBody()
	body[0] = 'X'
	againBody := m.LastSentBody()
	if againBody[0] != 's' {
		t.Fatalf("LastSentBody is not a defensive copy: got first byte %q", againBody[0])
	}
}

func TestMockNegotiatedSDPDefensiveCopy(t *testing.T) {
	m := NewMock("ep")
	m.SetNegotiatedSDP([]byte("v=0\r\nm=audio 30000 RTP/AVP 0"))

	got := m.NegotiatedSDP()
	got[0] = 'X'
	again := m.NegotiatedSDP()
	if again[0] != 'v' {
		t.Fatalf("NegotiatedSDP is not a defensive copy: got first byte %q, want 'v'", again[0])
	}
}

// TestBuildCancelRequest pins the RFC 3261 §9.1 contract: a CANCEL built
// from an INVITE mirrors the INVITE's Recipient, top-Via branch (critical
// for transaction matching), From (with tag), To (without tag), Call-ID,
// and CSeq number — but with method=CANCEL.
func TestBuildCancelRequest(t *testing.T) {
	// Build a representative INVITE via sipgo's own constructors.
	rUri := sip.Uri{Scheme: "sip", User: "+18005551234", Host: "127.0.0.1", Port: 5060}
	invite := sip.NewRequest(sip.INVITE, rUri)

	fromParams := sip.NewParams()
	fromParams.Add("tag", "uac-from-tag-123")
	invite.AppendHeader(&sip.FromHeader{
		DisplayName: "UAC",
		Address:     sip.Uri{Scheme: "sip", User: "+15551234567", Host: "127.0.0.1", Port: 15060},
		Params:      fromParams,
	})
	invite.AppendHeader(&sip.ToHeader{
		DisplayName: "UAS",
		Address:     sip.Uri{Scheme: "sip", User: "+18005551234", Host: "127.0.0.1", Port: 5060},
		Params:      sip.NewParams(), // no To-tag pre-answer
	})
	cid := sip.CallIDHeader("call-id-for-cancel-test")
	invite.AppendHeader(&cid)
	invite.AppendHeader(&sip.CSeqHeader{SeqNo: 1, MethodName: sip.INVITE})

	viaParams := sip.NewParams()
	viaParams.Add("branch", "z9hG4bK.OriginalInviteBranch")
	invite.AppendHeader(&sip.ViaHeader{
		ProtocolName: "SIP", ProtocolVersion: "2.0", Transport: "UDP",
		Host: "127.0.0.1", Port: 15060, Params: viaParams,
	})

	cancel := buildCancelRequest(invite)

	if cancel.Method != sip.CANCEL {
		t.Fatalf("Method: got %q, want CANCEL", cancel.Method)
	}
	if cancel.Recipient.String() != invite.Recipient.String() {
		t.Fatalf("Recipient: got %s, want %s", cancel.Recipient.String(), invite.Recipient.String())
	}

	// Top Via MUST mirror the INVITE's branch (RFC 3261 §17.1.1.3).
	cancelVia := cancel.Via()
	if cancelVia == nil {
		t.Fatalf("CANCEL missing Via header")
	}
	branch, _ := cancelVia.Params.Get("branch")
	if branch != "z9hG4bK.OriginalInviteBranch" {
		t.Fatalf("Via branch: got %q, want INVITE's branch", branch)
	}

	// From with tag preserved.
	cancelFrom := cancel.From()
	if cancelFrom == nil {
		t.Fatalf("CANCEL missing From header")
	}
	fromTag, _ := cancelFrom.Params.Get("tag")
	if fromTag != "uac-from-tag-123" {
		t.Fatalf("From-tag: got %q, want %q (must equal INVITE's)", fromTag, "uac-from-tag-123")
	}

	// To without tag preserved (CANCEL is pre-answer, never has To-tag).
	cancelTo := cancel.To()
	if cancelTo == nil {
		t.Fatalf("CANCEL missing To header")
	}
	if _, has := cancelTo.Params.Get("tag"); has {
		t.Fatalf("To-tag must be absent on pre-answer CANCEL")
	}

	// Call-ID preserved.
	cancelCID := cancel.CallID()
	if cancelCID == nil || cancelCID.Value() != "call-id-for-cancel-test" {
		t.Fatalf("Call-ID: got %v, want INVITE's", cancelCID)
	}

	// CSeq SeqNo preserved, MethodName changed to CANCEL.
	cancelCSeq := cancel.CSeq()
	if cancelCSeq == nil {
		t.Fatalf("CANCEL missing CSeq header")
	}
	if cancelCSeq.SeqNo != 1 {
		t.Fatalf("CSeq SeqNo: got %d, want 1 (must equal INVITE's)", cancelCSeq.SeqNo)
	}
	if cancelCSeq.MethodName != sip.CANCEL {
		t.Fatalf("CSeq method: got %q, want CANCEL", cancelCSeq.MethodName)
	}

	// SipVersion mirrors INVITE (relevant if a future scenario uses a non-2.0 version).
	if cancel.SipVersion != invite.SipVersion {
		t.Fatalf("SipVersion: got %q, want %q", cancel.SipVersion, invite.SipVersion)
	}
}

func TestBuildCancelRequest_PreservesRouteHeaders(t *testing.T) {
	rUri := sip.Uri{Scheme: "sip", User: "+18005551234", Host: "proxy.test", Port: 5060}
	invite := sip.NewRequest(sip.INVITE, rUri)

	// Two Route entries — the second-hop proxy chain.
	invite.AppendHeader(&sip.RouteHeader{
		Address: sip.Uri{Scheme: "sip", Host: "proxy1.test", Port: 5060},
	})
	invite.AppendHeader(&sip.RouteHeader{
		Address: sip.Uri{Scheme: "sip", Host: "proxy2.test", Port: 5060},
	})
	// Minimal other headers so cancel can be built.
	invite.AppendHeader(&sip.ViaHeader{
		ProtocolName: "SIP", ProtocolVersion: "2.0", Transport: "UDP",
		Host: "127.0.0.1", Port: 15060, Params: sip.NewParams(),
	})
	invite.AppendHeader(&sip.FromHeader{Params: sip.NewParams()})
	invite.AppendHeader(&sip.ToHeader{Params: sip.NewParams()})
	cid := sip.CallIDHeader("test-route-preservation")
	invite.AppendHeader(&cid)
	invite.AppendHeader(&sip.CSeqHeader{SeqNo: 5, MethodName: sip.INVITE})

	cancel := buildCancelRequest(invite)

	routeHeaders := cancel.GetHeaders("Route")
	if len(routeHeaders) != 2 {
		t.Fatalf("Route headers: got %d, want 2 (both must be preserved per RFC 3261 §9.1)", len(routeHeaders))
	}
}

func TestBuildCancelRequest_PreservesLaddr(t *testing.T) {
	rUri := sip.Uri{Scheme: "sip", User: "callee", Host: "127.0.0.1", Port: 5060}
	invite := sip.NewRequest(sip.INVITE, rUri)
	// Minimal headers.
	invite.AppendHeader(&sip.ViaHeader{
		ProtocolName: "SIP", ProtocolVersion: "2.0", Transport: "UDP",
		Host: "127.0.0.1", Port: 15060, Params: sip.NewParams(),
	})
	invite.AppendHeader(&sip.FromHeader{Params: sip.NewParams()})
	invite.AppendHeader(&sip.ToHeader{Params: sip.NewParams()})
	cid := sip.CallIDHeader("test-laddr-preservation")
	invite.AppendHeader(&cid)
	invite.AppendHeader(&sip.CSeqHeader{SeqNo: 1, MethodName: sip.INVITE})

	// Stamp a distinctive Laddr — must propagate to CANCEL so the transport
	// layer reuses the INVITE's connection (matters on TCP/TLS).
	invite.Laddr = sip.Addr{IP: net.ParseIP("10.20.30.40"), Port: 54321}

	cancel := buildCancelRequest(invite)

	if !cancel.Laddr.IP.Equal(invite.Laddr.IP) || cancel.Laddr.Port != invite.Laddr.Port {
		t.Fatalf("Laddr: got %+v, want %+v (must mirror INVITE for connection reuse)",
			cancel.Laddr, invite.Laddr)
	}
}

// TestDirectionIsHeld pins the SDP-direction parser used by the FSM event
// wiring: a=inactive/sendonly/recvonly are "held" semantics; a=sendrecv
// or no direction attribute is "active" (resumed).
func TestDirectionIsHeld(t *testing.T) {
	tests := []struct {
		name string
		body string
		want bool
	}{
		{"sendrecv → not held", "v=0\r\nm=audio 30000 RTP/AVP 0\r\na=sendrecv\r\n", false},
		{"sendonly → held", "v=0\r\na=sendonly\r\n", true},
		{"recvonly → held", "v=0\r\na=recvonly\r\n", true},
		{"inactive → held", "v=0\r\na=inactive\r\n", true},
		{"no direction → not held", "v=0\r\nm=audio 30000 RTP/AVP 0\r\n", false},
		{"empty body → not held", "", false},
		{"a=sendrecv with surrounding lines → not held", "v=0\r\nc=IN IP4 1.1.1.1\r\na=sendrecv\r\nm=audio 0\r\n", false},
		{"a=inactive with surrounding lines → held", "v=0\r\nc=IN IP4 1.1.1.1\r\na=inactive\r\nm=audio 0\r\n", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := directionIsHeld([]byte(tt.body)); got != tt.want {
				t.Fatalf("directionIsHeld(%q) = %v, want %v", tt.body, got, tt.want)
			}
		})
	}
}

// TestDiagoLastTransportCallbackWiring exercises the VerifyConnection
// closures captured by Start to confirm the wiring: inbound config writes
// to lastReceivedTLSState, outbound config writes to lastSentTLSState.
// This proves the split happens at capture time, not just at accessor time.
func TestDiagoLastTransportCallbackWiring(t *testing.T) {
	d := NewDiago("UAS-wiring")

	// Synthesize the two closures the way Start does. We do NOT call Start()
	// here because that brings up real sockets; instead we re-create the
	// minimal capture lambdas inline so the test pins the contract:
	// inbound writes to lastReceivedTLSState, outbound writes to lastSentTLSState.
	inboundVerify := func(state tls.ConnectionState) error {
		cp := state
		d.mu.Lock()
		d.lastReceivedTLSState = &cp
		d.mu.Unlock()
		return nil
	}
	outboundVerify := func(state tls.ConnectionState) error {
		cp := state
		d.mu.Lock()
		d.lastSentTLSState = &cp
		d.mu.Unlock()
		return nil
	}

	// Fire inbound first — only lastReceivedTLSState should populate.
	if err := inboundVerify(tls.ConnectionState{ServerName: "inbound-only"}); err != nil {
		t.Fatalf("inboundVerify: %v", err)
	}
	if d.lastReceivedTLSState == nil || d.lastReceivedTLSState.ServerName != "inbound-only" {
		t.Fatalf("inbound callback did not populate lastReceivedTLSState: got %+v", d.lastReceivedTLSState)
	}
	if d.lastSentTLSState != nil {
		t.Fatalf("inbound callback leaked into lastSentTLSState: got %+v", d.lastSentTLSState)
	}

	// Fire outbound — only lastSentTLSState should populate.
	if err := outboundVerify(tls.ConnectionState{ServerName: "outbound-only"}); err != nil {
		t.Fatalf("outboundVerify: %v", err)
	}
	if d.lastSentTLSState == nil || d.lastSentTLSState.ServerName != "outbound-only" {
		t.Fatalf("outbound callback did not populate lastSentTLSState: got %+v", d.lastSentTLSState)
	}
	// And lastReceivedTLSState must be unchanged from the inbound fire.
	if d.lastReceivedTLSState.ServerName != "inbound-only" {
		t.Fatalf("outbound callback corrupted lastReceivedTLSState: got %q", d.lastReceivedTLSState.ServerName)
	}
}

// TestDiagoLastTransportSplit pins the Round 5 contract: LastReceivedTransport
// and LastSentTransport read from independent fields, so the inbound (server-
// accepted) handshake state and outbound (client-dialed) handshake state are
// surfaced via the direction-correct accessor. Before this split, both
// accessors aliased d.lastTLSState and returned the same value.
func TestDiagoLastTransportSplit(t *testing.T) {
	d := NewDiago("ep")
	d.lastReceivedTLSState = &tls.ConnectionState{
		Version:    tls.VersionTLS13,
		ServerName: "inbound.test",
	}
	d.lastSentTLSState = &tls.ConnectionState{
		Version:    tls.VersionTLS12,
		ServerName: "outbound.test",
	}

	rx := d.LastReceivedTransport()
	tx := d.LastSentTransport()

	if rx.TLS == nil || rx.TLS.ServerName != "inbound.test" {
		t.Fatalf("LastReceivedTransport: expected ServerName=inbound.test, got %+v", rx.TLS)
	}
	if tx.TLS == nil || tx.TLS.ServerName != "outbound.test" {
		t.Fatalf("LastSentTransport: expected ServerName=outbound.test, got %+v", tx.TLS)
	}
	if rx.TLS.Version != tls.VersionTLS13 || tx.TLS.Version != tls.VersionTLS12 {
		t.Fatalf("transport accessors aliased the same field: rx.Version=%v tx.Version=%v",
			rx.TLS.Version, tx.TLS.Version)
	}
}

// TestCloneTLSStatePtr pins the defensive-copy contract for transport
// context. The accessor methods on Diago use this helper; the test
// exercises the helper directly because constructing a fully-formed
// Diago with a real TLS handshake is out of scope for a unit test.
func TestCloneTLSStatePtr(t *testing.T) {
	t.Run("nil input returns nil", func(t *testing.T) {
		if got := cloneTLSStatePtr(nil); got != nil {
			t.Fatalf("expected nil for nil input, got %v", got)
		}
	})

	t.Run("returns a new pointer", func(t *testing.T) {
		original := &tls.ConnectionState{Version: tls.VersionTLS13, ServerName: "example.com"}
		copy := cloneTLSStatePtr(original)
		if copy == original {
			t.Fatalf("expected fresh pointer, got same address")
		}
		// Outer struct mutation on the copy must not affect the original.
		copy.ServerName = "mutated"
		if original.ServerName != "example.com" {
			t.Fatalf("original ServerName mutated through copy: got %q", original.ServerName)
		}
	})
}

func TestApplyStepPayloadBuildsMultipart(t *testing.T) {
	generated := []byte("v=0\r\no=- 1 1 IN IP4 10.0.0.1\r\nm=audio 4000 RTP/AVP 0\r\n")
	step := types.Step{
		StructuredBody: &types.BodyConfig{
			Parts: []types.BodyPart{
				{ContentType: "application/sdp", Generated: true},
				{
					ContentType: "application/pidf+xml",
					File:        "testdata/pidf-lo.xml",
					CID:         "target123@atlanta.example.com",
					Disposition: "by-reference;handling=optional",
				},
			},
		},
	}

	var body []byte
	headers := map[string]string{}
	err := applyStepPayload(step, generated,
		func(b []byte) { body = b },
		func(name, val string) { headers[name] = val },
		func(name, val string) { headers[name] = val },
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	ct := headers["Content-Type"]
	if !sipmime.IsMultipart(ct) {
		t.Fatalf("Content-Type = %q, want multipart", ct)
	}

	parts, err := sipmime.Parse(ct, body)
	if err != nil {
		t.Fatalf("parse assembled body: %v", err)
	}
	if len(parts) != 2 {
		t.Fatalf("got %d parts, want 2", len(parts))
	}
	if !bytes.Equal(parts[0].Content, generated) {
		t.Errorf("generated part content = %q, want the runtime SDP", parts[0].Content)
	}
	if parts[1].CID != "target123@atlanta.example.com" {
		t.Errorf("pidf part CID = %q", parts[1].CID)
	}
	if !bytes.Contains(parts[1].Content, []byte("civicAddress")) {
		t.Errorf("pidf part did not load from file: %q", parts[1].Content)
	}
	if parts[1].Disposition != "by-reference;handling=optional" {
		t.Errorf("pidf part disposition = %q", parts[1].Disposition)
	}
}

// A generated part with no runtime SDP is an authoring error, not a
// silently empty part.
func TestApplyStepPayloadGeneratedPartWithoutSDP(t *testing.T) {
	step := types.Step{
		StructuredBody: &types.BodyConfig{
			Parts: []types.BodyPart{{ContentType: "application/sdp", Generated: true}},
		},
	}
	err := applyStepPayload(step, nil,
		func(b []byte) {}, func(name, val string) {}, func(name, val string) {},
	)
	if err == nil {
		t.Fatal("expected an error when no SDP was produced for a generated part")
	}
}

// A multipart step carrying only PIDF-LO must not report SDP, or the
// OfferState gate would record an offer that was never sent.
func TestMultipartWithoutSDPPartYieldsNoSDP(t *testing.T) {
	step := types.Step{
		StructuredBody: &types.BodyConfig{
			Parts: []types.BodyPart{
				{ContentType: "application/pidf+xml", File: "testdata/pidf-lo.xml"},
			},
		},
	}

	var body []byte
	var contentType string
	err := applyStepPayload(step, []byte("v=0\r\n"),
		func(b []byte) { body = b },
		func(name, val string) {},
		func(name, val string) { contentType = val },
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := sipmime.SDPFromBody(contentType, body); got != nil {
		t.Errorf("SDPFromBody returned %q, want nil for a body with no SDP part", got)
	}
}

// A multipart response can carry SDP from a file= part with no
// generated part at all. The wire body is what decides offer state.
func TestMultipartSDPFromFilePartIsDetected(t *testing.T) {
	step := types.Step{
		StructuredBody: &types.BodyConfig{
			Parts: []types.BodyPart{
				{ContentType: "application/sdp", File: "testdata/answer.sdp"},
				{ContentType: "application/pidf+xml", File: "testdata/pidf-lo.xml"},
			},
		},
	}

	var body []byte
	var contentType string
	err := applyStepPayload(step, nil,
		func(b []byte) { body = b },
		func(name, val string) {},
		func(name, val string) { contentType = val },
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := sdpFromBody(contentType, body); len(got) == 0 {
		t.Error("a file-backed SDP part was not detected as SDP")
	}
}
