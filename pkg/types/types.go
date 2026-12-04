// Package types defines the core AST types for sipmaid test definitions.
// The Mermaid parser produces these types, and the runner consumes them.
package types

import (
	"fmt"
	"slices"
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

// DefaultTimeout is a functional test's @timeout when it sets none.
const DefaultTimeout = 30 * time.Second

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
	Benchmark     *BenchmarkConfig
	From          *GenerateConfig
	To            *GenerateConfig
	Warnings      []string
	// Unplaced are assertion annotations the parser could not place; validate
	// rejects them.
	Unplaced []string
	// Every holds the @assert.every rules.
	Every []EveryAssertion
	// Refreshes holds the @assert.refreshes rules.
	Refreshes []AssertRule
	// Options holds the @assert.options rules, Subject the participant or
	// "" for all.
	Options []AssertRule
	// OptionsAnswer is the test's @options.answer, from the first step on.
	OptionsAnswer []OptionsAnswer
	// Local names the participants this run controls (`--as`); the other
	// controlled participants run elsewhere. Empty means every controlled
	// participant.
	Local []string

	// CaptureDisabled is set when the scenario carries `%% @capture none`.
	// When false (default), the runner opens a per-endpoint pcap file
	// under the test results directory and records SIP, RTP, and RTCP
	// traffic for post-test debugging.
	CaptureDisabled bool

	// SessionRefresh is `%% @session.refresh answer`: controlled endpoints
	// answer an in-dialog session refresh (a re-INVITE repeating the
	// committed description, or a bodyless UPDATE) with a 200 OK no step
	// scripts.
	SessionRefresh string
}

// Participant represents a SIP endpoint or device under test in a scenario.
type Participant struct {
	Name string
	Bind string

	// AdvertiseSIP is the address this endpoint puts in Via, Contact, and
	// From on outbound messages, and in the sipgo client/user-agent
	// hostname. Format host[:port]; the port defaults to the Bind port.
	// Empty means advertise the Bind host, so an endpoint that is not
	// behind NAT needs no setting. Required behind 1:1 NAT (an EC2
	// Elastic IP), where the instance cannot bind its public address.
	AdvertiseSIP string

	// AdvertiseMedia is the IP this endpoint puts in the SDP c= and o=
	// lines. Empty means follow AdvertiseSIP when that is an address (an
	// endpoint NATed for signaling is NATed for media too), else the Bind
	// host. Set it to split signaling and media on purpose — a SIP-only
	// VIP fronting an endpoint that takes RTP directly, for instance.
	AdvertiseMedia string

	// Transport is one of udp (default), tcp, tls, ws, wss.
	Transport     string
	Type          ParticipantType
	Target        string
	Alias         string
	TLSInsecure   bool
	TLSServerName string

	// Origin is the HTTP Origin header on the WebSocket upgrade request, as a
	// browser sends it. Only `wss` honours it (sipgo's plain ws dial drops
	// the header when the client binds a local address).
	Origin string

	// Domain is the SIP domain (realm) this endpoint belongs to, as a
	// registering softphone sees it. On out-of-dialog requests it is the
	// R-URI, From and To host; the wire destination stays Target. Empty
	// means the advertised address, as today.
	Domain string
	// AuthUser and AuthPass answer a 401/407 digest challenge. AuthUser
	// defaults to the participant name; AuthPass empty disables the retry.
	AuthUser string
	AuthPass string

	// Media selects the media stack: "" for plain RTP (with optional SDES
	// through SRTP), "webrtc" for ICE, DTLS-SRTP and rtcp-mux as a browser
	// does it.
	Media string

	// Video is "recvonly" to offer a bundled receive-only video section
	// beside the audio, as a browser without a camera does. Requires
	// media=webrtc. No video flows; the far end is expected to decline it.
	Video string

	// RTCPMux, `rtcp_mux=true`, offers a=rtcp-mux on a plain RTP call and
	// sends RTCP on the RTP port once the peer agrees (RFC 5761).
	RTCPMux bool

	// ICE, `ice=true`, runs a full ICE agent (RFC 8445) on a plain RTP call:
	// credentials and host candidates in the SDP, RTP and RTCP on the
	// selected pair. Needs rtcp_mux=true (one component).
	ICE bool

	// CN, `cn=true`, offers RFC 3389 comfort noise (PT 13) and accepts it
	// in an answer when the offer carries it. Required by @media.send_cn.
	CN bool

	// RTCP, `rtcp=off`, sends no RTCP: a trunk that omits it (cert 11367).
	RTCP string

	// Codec restricts what this endpoint offers: "" keeps diago's default
	// list (PCMU, PCMA, telephone-event); "pcmu", "pcma", "opus" or "g722"
	// offer that codec plus telephone-event. Opus playback sends a
	// pre-encoded Ogg Opus file; what arrives as Opus is counted, not
	// decoded. G.722 is encoded from and decoded to 8 kHz.
	Codec string

	SRTP       string // "sdes" or "" (empty = no SRTP)
	SRTPCrypto string // e.g. "AES_CM_128_HMAC_SHA1_80"

	// STIR/SHAKEN identity assertion (RFC 8224 / 8225 / 8226, ATIS-1000074).
	// All fields are optional. Setting STIRCertFile + STIRKeyFile enables
	// outbound signing of INVITE Identity headers; setting STIRTrustAnchorsFile
	// enables inbound verification. The fields are file paths so test
	// scenarios stay declarative — no inline PEM in the mermaid source.
	STIRCertFile         string // path to ES256 leaf cert (PEM)
	STIRKeyFile          string // path to ECDSA P-256 private key (PEM)
	STIRCertURL          string // value put in the x5u / info= URL parameter
	STIRAttest           string // SHAKEN attestation: "A", "B", or "C"
	STIRTrustAnchorsFile string // path to trusted CA bundle (PEM) for verification

	// AdvertiseMethods is the value of the Allow header on outbound
	// INVITE / 200 OK. Empty means INVITE, ACK, BYE, CANCEL, OPTIONS,
	// REFER, NOTIFY, PRACK and UPDATE.
	AdvertiseMethods []string

	// SendCN, when true, instructs this endpoint to emit RFC 3389
	// Comfort Noise packets during silence windows: `send_cn=true` on the
	// participant, or every controlled one with `@media.send_cn true`.
	SendCN bool

	// ClockSkew is `clock_skew=` as written: how far this endpoint's send
	// clock runs from true, in ppm ("-1000ppm" sends a frame every 20.02 ms).
	// Empty sends on time.
	ClockSkew string

	// SRTPRekey is TestDefinition.MediaDefaults.SRTPRekey, copied onto
	// controlled participants.
	SRTPRekey bool

	// SupportedOptionTags is the value of the Supported header on
	// outbound INVITE / 200 OK. Empty by default: a participant advertises
	// "replaces" only when configured with it (SupportedOptionTags:
	// []string{"replaces"}), as transfer scenarios do. Reliable100rel adds "100rel" to the header.
	SupportedOptionTags []string

	// Reliable100rel enables the 100rel option tag (RFC 3262) for
	// this participant. When true:
	//   - Outbound INVITE / 200 OK advertise "100rel" in the
	//     Supported header (additive with any explicit
	//     SupportedOptionTags entries).
	//   - The UAS may upgrade specific 18x to reliable via the
	//     `%% @reliable` annotation on the response step.
	// Default false.
	Reliable100rel bool
}

// Setting is a participant attribute a setup variable may resolve.
type Setting struct {
	Name  string
	Value *string
}

// Settings lists the attributes `{var}` placeholders resolve into.
func (p *Participant) Settings() []Setting {
	return []Setting{
		{"bind", &p.Bind}, {"target", &p.Target}, {"transport", &p.Transport},
		{"advertise_sip", &p.AdvertiseSIP}, {"advertise_media", &p.AdvertiseMedia},
		{"tls_server_name", &p.TLSServerName}, {"origin", &p.Origin}, {"domain", &p.Domain},
		{"auth_user", &p.AuthUser}, {"auth_pass", &p.AuthPass},
		{"srtp", &p.SRTP}, {"srtp_crypto", &p.SRTPCrypto}, {"rtcp", &p.RTCP},
		{"media", &p.Media}, {"codec", &p.Codec}, {"video", &p.Video}, {"clock_skew", &p.ClockSkew},
		{"stir_cert", &p.STIRCertFile}, {"stir_key", &p.STIRKeyFile}, {"stir_cert_url", &p.STIRCertURL},
		{"stir_trust_anchors", &p.STIRTrustAnchorsFile}, {"stir_attest", &p.STIRAttest},
	}
}

// MaxClockSkewPPM bounds clock_skew: 5%, far beyond any real clock.
const MaxClockSkewPPM = 50000

// ClockSkewPPM parses ClockSkew, an integer followed by "ppm"; ok is false
// when it is unset, malformed or beyond MaxClockSkewPPM either way.
func (p *Participant) ClockSkewPPM() (ppm int, ok bool) {
	v, found := strings.CutSuffix(strings.TrimSpace(p.ClockSkew), "ppm")
	if !found {
		return 0, false
	}
	ppm, err := strconv.Atoi(v)
	if err != nil || ppm < -MaxClockSkewPPM || ppm > MaxClockSkewPPM {
		return 0, false
	}
	return ppm, true
}

// IsControlled returns true if this participant is managed by sipmaid
// (i.e. it is a SIP endpoint, not a DUT).
func (p *Participant) IsControlled() bool {
	return p.Type != ParticipantTypeDUT
}

// Runs reports whether this run starts participant name: a controlled
// participant that Local names, or any controlled one without Local.
func (td *TestDefinition) Runs(name string) bool {
	i := slices.IndexFunc(td.Participants, func(p Participant) bool { return p.Name == name })
	if i < 0 || !td.Participants[i].IsControlled() {
		return false
	}
	return len(td.Local) == 0 || slices.Contains(td.Local, name)
}

// Split reports whether a controlled participant runs elsewhere (`--as`).
func (td *TestDefinition) Split() bool {
	for _, p := range td.Participants {
		if p.IsControlled() && !td.Runs(p.Name) {
			return true
		}
	}
	return false
}

// MediaDefaults holds default media configuration for the test.
type MediaDefaults struct {
	Codec string

	// SendCN, when true, instructs controlled endpoints to emit RFC 3389
	// Comfort Noise (RTP payload type 13) packets during silence windows
	// — i.e. any time PlayAudio is not actively pushing audio frames.
	// Default off. Set via `%% @media.send_cn true`.
	SendCN bool

	// SRTPRekey gives every SDES offer and answer a new key, so a test can
	// exercise a DUT's re-key handling. Default off: an SDES call keeps its
	// key, as Microsoft Teams does. Set via `%% @srtp.rekey true`.
	SRTPRekey bool
}

// SetupConfig holds configuration for setup or teardown phases.
type SetupConfig struct {
	Run    string
	Params map[string]string
}

// Step represents a single action in a test scenario.
type Step struct {
	Index          int
	From           string
	To             string
	Method         string
	StatusCode     int
	Type           StepType
	Timeout        time.Duration
	Headers        map[string]string
	Media          *MediaConfig
	Dashed         bool
	Label          string
	Dialog         string
	Assertions     []AssertRule
	SDP            *SDPConfig
	StructuredBody *BodyConfig

	// ExpectedCSeqMethod is the SIP method the CSeq header on the
	// matched wire message should carry. Stamped by the runner via
	// request/response pairing (LIFO stack keyed on active dialog +
	// From/To). Empty on request steps and on response steps the
	// runner could not pair (orphan response), in which case the Diago
	// receiver does not validate the CSeq.
	ExpectedCSeqMethod string

	// ExpectedRequestOrdinal is the paired request's 1-based position among
	// that method's requests to the responder; ExpectedRequestsSent how many
	// were sent by this step. 0 when unpaired.
	ExpectedRequestOrdinal int
	ExpectedRequestsSent   int

	// Branch is the scenario's optional `@branch <label>` annotation,
	// scoping the step to one early dialog within an INVITE fork group.
	// Empty for non-forked steps. Post-step (not carry-forward): each
	// branch-scoped step carries its own `@branch` line.
	Branch string

	// Reliable marks a 1xx response step as reliable per RFC 3262.
	// When true on a UAS-sent 1xx, the sender adds RSeq + Require:100rel
	// to the response; the UAC side queues a PRACK confirmation
	// (scripted explicitly via a separate step — sipmaid does not
	// auto-PRACK so missing-PRACK timeout scenarios are testable).
	// Only meaningful on response steps with 100 ≤ StatusCode < 200.
	Reliable bool

	// AllowIllegal lets a scenario explicitly opt out of the runtime's
	// RFC-legality gates so negative tests can put
	// an illegal message on the wire and assert the peer's reject
	// response. Currently consulted by:
	//   - Outbound UPDATE pre-1xx + pre-Answered (RFC 3311 §5.1):
	//     normally returns an error; with AllowIllegal the request is
	//     sent and the EventUpdateRejected is logged for assertion.
	//   - @reliable 1xx to an INVITE that did not advertise 100rel
	//     (RFC 3262 §3): normally sent unreliable; with AllowIllegal it
	//     carries RSeq, Require: 100rel and SDP.
	// Defaults to false — the legality gates remain hard for normal
	// scenarios so authors don't silently ship illegal traffic.
	AllowIllegal bool

	// Actions run in order before the step (`@action NAME [JSON]`).
	Actions []ActionCall

	// Wait is @wait as written, waited after the actions.
	Wait string

	// OptionsAnswer is @options.answer on the step, set before its actions.
	OptionsAnswer []OptionsAnswer

	// Auto marks a response sipmaid sends without a scenario step (a
	// session refresh or OPTIONS answer). Set by the endpoint, never parsed.
	Auto bool

	// Retransmit marks the step a copy of its original (OriginalOf) on the
	// wire, not a new message (`@retransmit [delay=D]` above it);
	// RetransmitArgs is the rest as written (RetransmitDelay).
	Retransmit     bool
	RetransmitArgs string
	// RetransmitOf is the Index of the step a copy repeats, stamped by the
	// runner.
	RetransmitOf int
}

// IsProvisional returns true if this step is a provisional SIP response (1xx).
func (s *Step) IsProvisional() bool {
	return s.StatusCode >= 100 && s.StatusCode < 200
}

// IsRequest returns true if this step is a SIP request (not a response).
func (s *Step) IsRequest() bool {
	return s.Type == StepTypeSend
}

// ActionCall is one `@action`: a registered setup.Action and its raw JSON
// params, empty for none.
type ActionCall struct {
	Name   string
	Params string
}

// MediaConfig holds media-related configuration for a step.
type MediaConfig struct {
	Direction MediaDirection
	Duration  time.Duration
	// PlayFile is the default audio file played from step.From — preserved
	// for the single-arg `@media.play <file>` syntax.
	PlayFile string
	// PlayFiles maps participant name → audio file for explicit per-side
	// playback via `@media.play <participant>=<file>`. Multiple entries
	// drive bidirectional media: each side gets its own play goroutine.
	// PlayFile and PlayFiles coexist — both fire if both are set.
	PlayFiles map[string]string
	// ExpectFiles maps participant name → the audio it should hear, via
	// `@media.expect <participant>=<file>`, for a peer sipmaid does not
	// drive, such as a DUT's prompt.
	ExpectFiles map[string]string
	Verify      MediaVerify
	Assertions  []MediaAssertRule
	EchoMode    bool
	PlayCount   uint64
	// PlayGap is @media.playGap as written; empty is the default second.
	PlayGap string
	// PlayBurst is @media.playBurst as written; empty is no burst.
	PlayBurst string
	// PlayLate is @media.playLate as written; empty sends no frame late.
	PlayLate string
	// VerifyMin is @media.verifyMin as written; empty is the default 0.7.
	VerifyMin string
	// DTMF maps participant name → digits sent as RFC 4733 telephone-events
	// after that participant's playback, via `@media.dtmf <participant>=<digits>`.
	DTMF map[string]string
	// Hold names the participants whose stream runs on after this step's
	// play until their next send, via `@media.hold <participant>`.
	Hold []string
}

// --- Assertions ---

// AssertDomain identifies which part of a SIP message or media stream to assert on.
type AssertDomain string

const (
	AssertHeader   AssertDomain = "header"
	AssertAllow    AssertDomain = "allow"
	AssertSDP      AssertDomain = "sdp"
	AssertMedia    AssertDomain = "media"
	AssertTLS      AssertDomain = "tls"
	AssertICE      AssertDomain = "ice"
	AssertBody     AssertDomain = "body"
	AssertIdentity AssertDomain = "identity"
	// AssertCopies counts arrivals of the step's request or response at the
	// receiver's transport, retransmissions included (`@assert.copies N`,
	// `count N`, `range >=N` / `range LO-HI`).
	AssertCopies AssertDomain = "copies"
	// AssertRURI checks the Request-URI of the step's request
	// (`@assert.ruri OP VALUE`), with the header operators.
	AssertRURI AssertDomain = "ruri"
	// AssertReason checks the reason phrase of the step's response
	// (`@assert.reason OP VALUE`).
	AssertReason AssertDomain = "reason"
	// AssertRefreshes counts the session refreshes answered without a step
	// (`@assert.refreshes count N` or `range >=N`), once for the test.
	AssertRefreshes AssertDomain = "refreshes"
	// AssertOptions counts the OPTIONS handled by @options.answer
	// (`@assert.options [at=NAME] count N` or `range >=N`), once for the test.
	AssertOptions AssertDomain = "options"
)

// ReasonPhrase is the subject of an @assert.reason rule: the reason phrase,
// evaluated as a header of that name.
const ReasonPhrase = "Reason-Phrase"

// AssertsMedia reports a media assertion naming key as a check or a
// property in any step.
func (td *TestDefinition) AssertsMedia(key string) bool {
	for _, s := range td.Steps {
		if s.Media == nil {
			continue
		}
		for _, ma := range s.Media.Assertions {
			if _, ok := ma.Properties[key]; ok || slices.Contains(ma.Checks, key) {
				return true
			}
		}
	}
	return false
}

// TracksCopies reports a step name sends or receives as a copy
// (`@retransmit`), or receives counting copies (`@assert.copies`).
func (td *TestDefinition) TracksCopies(name string) bool {
	return slices.ContainsFunc(td.Steps, func(s Step) bool {
		return s.Retransmit && (s.From == name || s.To == name) ||
			s.To == name && slices.ContainsFunc(s.Assertions, func(a AssertRule) bool { return a.Domain == AssertCopies })
	})
}

// EveryAssertion is `@assert.every [at=PARTICIPANT] FILTER RULE`: Rule
// holds on every message a controlled participant (At, else any) received
// that matches a Filter term, and at least one matched.
type EveryAssertion struct {
	At     string
	Filter []string
	Rule   AssertRule
}

// AssertOp identifies the comparison operation for an assertion.
type AssertOp string

const (
	AssertPresent  AssertOp = "present"
	AssertAbsent   AssertOp = "absent"
	AssertMatches  AssertOp = "matches"
	AssertContains AssertOp = "contains"
	AssertEquals   AssertOp = "equals"
	AssertFormat   AssertOp = "format"
	AssertStable   AssertOp = "stable"
	AssertRange    AssertOp = "range"
	// AssertCount compares a cardinality (currently multipart body
	// part counts) against a decimal Value.
	AssertCount AssertOp = "count"
	// AssertExcludes passes when no comma-separated value of a header,
	// parameters dropped, equals Value; a missing header passes.
	AssertExcludes AssertOp = "excludes"
	// AssertSame and AssertNext judge an SDP's o= line against the SDP the
	// same sender last sent the same receiver on the dialog: the version
	// kept, or raised by one (RFC 3264 §8). Only `@assert.sdp.origin`
	// takes them, with no value.
	AssertSame AssertOp = "same"
	AssertNext AssertOp = "next"
)

// AssertRule defines a single assertion on a SIP message or media stream.
// Selector narrows to one element within a domain before Subject picks
// what to compare; domains addressing a single value leave it empty.
type AssertRule struct {
	Domain   AssertDomain
	Selector string
	Subject  string
	Operator AssertOp
	Value    string
}

// STIRResult is the outcome of verifying an inbound STIR/SHAKEN Identity
// header on a SIP INVITE (RFC 8224). Verified=false with Error set is
// the rejection case; tests can assert on Verified, Attest, or Origid.
// Lives in pkg/types so assert and endpoint can share it without
// creating an import cycle.
type STIRResult struct {
	Verified bool
	Attest   string // ATIS-1000074 attestation: "A", "B", or "C"
	Origid   string // ATIS-1000074 origid claim (UUID)
	SPC      string // the signing cert's service provider code (TNAuthList)
	OrigTN   string
	// DestTNs is the full destination list from the PASSporT dest.tn
	// claim. RFC 8225 §5.2.2 makes this an array; a single INVITE with
	// one callee still yields a one-element slice.
	DestTNs []string
	Error   error
}

// --- SDP Config ---

// SDPConfig holds explicit SDP configuration for a step.
type SDPConfig struct {
	Direction string
	Codecs    []string
	Crypto    string
	RTCPMux   *bool

	// Ptime, from `@sdp.ptime`, is the packetization the audio section
	// asks the peer for (RFC 8866 §6.4), in place of its a=ptime and
	// a=maxptime. It changes signaling only: the endpoint keeps sending at
	// its own interval, so a peer that follows the advertised value sees
	// packets of another size. 0 leaves the section's own.
	Ptime int

	// Mode selects early- or delayed-offer for the step, via
	// `@sdp.mode`. SDPModeDelayed suppresses the auto-generated session
	// description so the offer rides a later message (RFC 3261 §13.2.1,
	// RFC 6337 §2.1 pattern 2). SDPModeNone suppresses it with nothing
	// later to carry it: an ACK that leaves the 2xx's offer unanswered
	// (validation allows it on an ACK only).
	// Empty means SDPModeEarly.
	//
	// Suppression covers SDP *generation* only: an explicit body from
	// @body / @body.file / a file-backed part is still applied, and
	// OfferState follows the SDP actually on the wire.
	Mode string

	// Preview, `@sdp.preview`, puts the answer on an unreliable 18x as an
	// early-media preview (RFC 6337 §3.1.1) and arms RTP once it is sent.
	// It moves no offer/answer state; the 2xx still answers.
	Preview bool
}

// SDP offer modes for SDPConfig.Mode.
const (
	// SDPModeEarly attaches the session description to the request that
	// opens the offer/answer cycle. The default.
	SDPModeEarly = "early"
	// SDPModeDelayed sends the message without a session description.
	SDPModeDelayed = "delayed"
	// SDPModeNone sends the message without a session description and
	// arms nothing that would carry one later.
	SDPModeNone = "none"
)

// DelayedSDP reports whether the step opted into delayed-offer mode.
func (s *SDPConfig) DelayedSDP() bool {
	return s != nil && s.Mode == SDPModeDelayed
}

// SuppressSDP reports whether the step withholds the generated session
// description: delayed or none.
func (s *SDPConfig) SuppressSDP() bool {
	return s != nil && (s.Mode == SDPModeDelayed || s.Mode == SDPModeNone)
}

// --- Body Config ---

// BodyConfig holds structured body configuration for a step. Parts is
// mutually exclusive with ContentType/Content/File.
type BodyConfig struct {
	ContentType string
	Content     string
	File        string
	Parts       []BodyPart
}

// BodyPart is one part of a multipart body under construction.
// Generated marks the part filled with the endpoint's runtime SDP,
// which no file can supply. At most one per step; zero is legal.
type BodyPart struct {
	ContentType string
	File        string
	Content     string
	CID         string
	Disposition string
	Generated   bool
}

// --- Media Assertions ---

// MediaAssertRule defines an assertion on a media stream for a specific participant.
type MediaAssertRule struct {
	Participant string
	Checks      []string
	Properties  map[string]string
}

// --- Number Generation ---

// GenerateType identifies the method for generating phone numbers.
type GenerateType string

const (
	GenerateRandom GenerateType = "random"
	GenerateFile   GenerateType = "file"
)

// GenerateConfig holds number generation configuration for a test.
type GenerateConfig struct {
	Type    GenerateType
	Pattern string
	File    string
}

// --- Benchmark ---

// BenchmarkConfig holds load and benchmark configuration for a test.
type BenchmarkConfig struct {
	CPS         int
	Concurrency int
	// Calls caps the number of calls dispatched. 0 means unbounded, in which
	// case Duration gates the run. When both are set, whichever is reached
	// first stops dispatch.
	Calls         int
	Duration      time.Duration
	PassThreshold float64
	// MediaSamplePct is @media.sample: nil is the default 1%, 0 samples none.
	MediaSamplePct *float64
	// Tiers, when non-empty, runs the benchmark as a ramp: each tier is a fixed
	// load level executed in sequence (settling between), stopping at the first
	// tier that fails its threshold. Overrides the single CPS/Concurrency run.
	Tiers []RampTier
}

// RampTier is one load level in a benchmark ramp: dispatch at CPS with the
// given concurrency cap for Duration, then move to the next tier.
type RampTier struct {
	CPS         int
	Concurrency int
	Duration    time.Duration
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

// StatusReason returns the reason phrase a response label carries after its
// status code ("603 Network Blocked" gives "Network Blocked"), "" for none.
func StatusReason(label string) string {
	_, reason, _ := strings.Cut(strings.TrimSpace(label), " ")
	return strings.TrimSpace(reason)
}

// SIP transport names a participant's `transport=` may carry.
const (
	TransportUDP = "udp"
	TransportTCP = "tcp"
	TransportTLS = "tls"
	TransportWS  = "ws"
	TransportWSS = "wss"
)

// HeaderRowSep joins the rows of a repeated @header in Step.Headers, in
// the order written; a pseudo-header keeps its last value instead. A
// Mermaid line cannot contain it, so no value carries one.
const HeaderRowSep = "\n"

// IsPseudoHeader reports whether an @header name sets a field of the
// request (From user, host and display name, To user) rather than a row.
func IsPseudoHeader(name string) bool {
	switch name {
	case "From-User", "From-Host", "From-Display", "To-User":
		return true
	}
	return false
}

// QuoteDisplayName escapes a display name for the quoted-string form sipgo
// writes it in (RFC 3261 §25.1: backslash and double quote become
// quoted-pairs). Control characters other than tab cannot appear there.
func QuoteDisplayName(v string) (string, error) {
	var b strings.Builder
	for _, r := range v {
		switch {
		case r == '\\' || r == '"':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\t':
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f:
			return "", fmt.Errorf("control character %U in a display name", r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String(), nil
}

// OptionsAnswer is one `@options.answer [NAME=]VALUE`: how Participant ("" for
// every controlled one) treats an out-of-dialog OPTIONS no step claims.
type OptionsAnswer struct {
	Participant string
	Value       string // a final status code or "none"
}

// OptionsStatus is the status as set for participant name: the last entry
// naming it or every participant; false when none does.
func OptionsStatus(as []OptionsAnswer, name string) (int, bool) {
	for _, a := range slices.Backward(as) {
		if a.Participant == "" || a.Participant == name {
			return a.Status()
		}
	}
	return 0, false
}

// OptionsNone is the Status of `none`: the OPTIONS is received and not answered.
const OptionsNone = -1

// Status parses Value: the final status code, or OptionsNone.
func (a OptionsAnswer) Status() (int, bool) {
	if a.Value == "none" {
		return OptionsNone, true
	}
	code, err := strconv.Atoi(a.Value)
	return code, err == nil && code >= 200 && code <= 699
}

// RetransmitDelay parses RetransmitArgs: `delay=D`, from the original's or
// the previous copy's write, 0 when unset.
func (s Step) RetransmitDelay() (time.Duration, error) {
	var d time.Duration
	for field := range strings.FieldsSeq(s.RetransmitArgs) {
		v, ok := strings.CutPrefix(field, "delay=")
		if !ok {
			return 0, fmt.Errorf("@retransmit takes [delay=D], got %q; each copy is a line of its own", field)
		}
		var err error
		if d, err = time.ParseDuration(v); err != nil || d < 0 {
			return 0, fmt.Errorf("@retransmit delay=%s: a duration, such as 500ms", v)
		}
	}
	return d, nil
}

// OriginalOf is the index of the step whose message steps[i], a
// @retransmit copy, repeats: the nearest step above with the same sender,
// receiver, dialog and @branch, and the same method or status, that is not
// itself a copy. -1 when there is none.
func OriginalOf(steps []Step, i int) int {
	c := steps[i]
	for j := i - 1; j >= 0; j-- {
		s := steps[j]
		if !s.Retransmit && s.Type == c.Type && s.From == c.From && s.To == c.To && s.Dialog == c.Dialog &&
			s.Branch == c.Branch && strings.EqualFold(s.Method, c.Method) && s.StatusCode == c.StatusCode {
			return j
		}
	}
	return -1
}

// WaitDuration parses Wait; ok is false when unset, malformed or not above 0.
func (s Step) WaitDuration() (d time.Duration, ok bool) {
	d, err := time.ParseDuration(s.Wait)
	return d, err == nil && d > 0
}

// PlayGapDuration parses PlayGap; ok is false when unset, malformed or negative.
func (mc *MediaConfig) PlayGapDuration() (d time.Duration, ok bool) {
	if mc == nil || mc.PlayGap == "" {
		return 0, false
	}
	d, err := time.ParseDuration(mc.PlayGap)
	if err != nil || d < 0 {
		return 0, false
	}
	return d, true
}

// PlayBurstFrames parses PlayBurst; ok is false when unset, malformed or negative.
func (mc *MediaConfig) PlayBurstFrames() (n int, ok bool) {
	if mc == nil || mc.PlayBurst == "" {
		return 0, false
	}
	n, err := strconv.Atoi(mc.PlayBurst)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

// PlayLateEvery parses PlayLate; ok is false when unset, malformed, 1 or
// negative. 0 is ok and sends no frame late.
func (mc *MediaConfig) PlayLateEvery() (n int, ok bool) {
	if mc == nil || mc.PlayLate == "" {
		return 0, false
	}
	n, err := strconv.Atoi(mc.PlayLate)
	if err != nil || n < 0 || n == 1 {
		return 0, false
	}
	return n, true
}

// VerifyMinScore parses VerifyMin; ok is false when unset, malformed or
// outside (0, 1].
func (mc *MediaConfig) VerifyMinScore() (score float64, ok bool) {
	if mc == nil || mc.VerifyMin == "" {
		return 0, false
	}
	score, err := strconv.ParseFloat(mc.VerifyMin, 64)
	if err != nil || !(score > 0 && score <= 1) {
		return 0, false
	}
	return score, true
}
