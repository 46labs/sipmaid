// Package types defines the core AST types for sipmaid test definitions.
// The Mermaid parser produces these types, and the runner consumes them.
package types

import (
	"strconv"
	"strings"
	"time"
)

// StepType identifies what kind of action a step represents.
type StepType int

const (
	StepTypeSend     StepType = iota // Send a SIP request
	StepTypeResponse                 // Send/expect a SIP response
	StepTypeMedia                    // Media operation (RTP)
)

// ParticipantType identifies the role of a participant in a test.
type ParticipantType int

const (
	ParticipantTypeSIP ParticipantType = iota // A SIP endpoint controlled by sipmaid
	ParticipantTypeDUT                        // Device Under Test (not controlled)
)

// MediaDirection describes the RTP media direction.
type MediaDirection string

const (
	MediaDirectionSendRecv MediaDirection = "sendrecv"
	MediaDirectionSendOnly MediaDirection = "sendonly"
	MediaDirectionRecvOnly MediaDirection = "recvonly"
)

// MediaVerify describes which side(s) to verify media on.
type MediaVerify string

const (
	MediaVerifyNone MediaVerify = "none"
	MediaVerifyUAC  MediaVerify = "uac"
	MediaVerifyUAS  MediaVerify = "uas"
	MediaVerifyBoth MediaVerify = "both"
)

// TestDefinition is the top-level AST node representing a complete test scenario.
type TestDefinition struct {
	Name          string
	Description   string
	Tags          []string
	Timeout       time.Duration
	Participants  []Participant
	MediaDefaults *MediaDefaults
	Setup         *SetupConfig
	Teardown      *SetupConfig
	Steps         []Step
}

// Participant represents a SIP endpoint or device under test in a scenario.
type Participant struct {
	Name          string
	Bind          string
	Transport     string
	Type          ParticipantType
	Target        string
	Alias         string
	TLSInsecure   bool
	TLSServerName string
	SRTP          string // "sdes" or "" (empty = no SRTP)
	SRTPCrypto    string // e.g. "AES_CM_128_HMAC_SHA1_80"
}

// IsControlled returns true if this participant is managed by sipmaid
// (i.e. it is a SIP endpoint, not a DUT).
func (p *Participant) IsControlled() bool {
	return p.Type != ParticipantTypeDUT
}

// MediaDefaults holds default media configuration for the test.
type MediaDefaults struct {
	Codec      string
	SampleRate int
}

// SetupConfig holds configuration for setup or teardown phases.
type SetupConfig struct {
	Run    string
	Params map[string]string
}

// Step represents a single action in a test scenario.
type Step struct {
	Index      int
	From       string
	To         string
	Method     string
	StatusCode int
	Type       StepType
	Timeout    time.Duration
	Headers    map[string]string
	Body       string
	BodyType   string
	Media      *MediaConfig
	Dashed     bool
	Label      string
}

// IsProvisional returns true if this step is a provisional SIP response (1xx).
func (s *Step) IsProvisional() bool {
	return s.StatusCode >= 100 && s.StatusCode < 200
}

// IsRequest returns true if this step is a SIP request (not a response).
func (s *Step) IsRequest() bool {
	return s.Type == StepTypeSend
}

// MediaConfig holds media-related configuration for a step.
type MediaConfig struct {
	Direction MediaDirection
	Duration  time.Duration
	PlayFile  string
	Verify    MediaVerify
	Threshold float64
}

// ParseStatusCode extracts a numeric status code from a label like "200 OK".
// Returns 0 if the label does not start with a valid status code (i.e. it is a request method).
func ParseStatusCode(label string) int {
	parts := strings.SplitN(strings.TrimSpace(label), " ", 2)
	if len(parts) == 0 {
		return 0
	}
	code, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0
	}
	return code
}
