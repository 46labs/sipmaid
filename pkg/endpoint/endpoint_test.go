package endpoint

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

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
	err := applyStepPayload(step,
		func(b []byte) { resultBody = b },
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
	err := applyStepPayload(step,
		func(b []byte) { resultBody = b },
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
	step := types.Step{
		StructuredBody: &types.BodyConfig{
			Content:     "custom payload",
			ContentType: "text/plain",
		},
		SDP: &types.SDPConfig{Direction: "sendonly"},
	}

	var resultBody []byte
	var headers []string
	err := applyStepPayload(step,
		func(b []byte) { resultBody = b },
		func(name, val string) { headers = append(headers, name+": "+val) },
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(resultBody) != "custom payload" {
		t.Errorf("expected 'custom payload', got: %q", resultBody)
	}
	found := false
	for _, h := range headers {
		if h == "Content-Type: text/plain" {
			found = true
		}
	}
	if !found {
		t.Errorf("expected Content-Type: text/plain header, got: %v", headers)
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
