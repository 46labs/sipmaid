package endpoint

import (
	"context"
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
