package parser

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/types"
)

// TestBooleanSpellings pins which spellings each boolean attribute accepts.
// The keys differ on purpose: widening one (rtcp_mux=yes is false today) is a
// scenario change, so a changed row here is a decision, not a cleanup.
func TestBooleanSpellings(t *testing.T) {
	const (
		// header lines a scenario carries around the attribute under test
		participantTmpl = "sequenceDiagram\n  %%%% @participant.UAC bind=127.0.0.1:15060 %s\n  participant UAC\n  participant UAS\n  UAC->>UAS: INVITE\n"
		configTmpl      = "sequenceDiagram\n  %s\n  participant UAC\n  participant UAS\n  UAC->>UAS: INVITE\n"
	)

	participant := func(key string, get func(*types.Participant) bool) func(*testing.T, string) (bool, []string) {
		return func(t *testing.T, v string) (bool, []string) {
			td, err := Parse(fmt.Sprintf(participantTmpl, key+"="+v))
			require.NoError(t, err)
			uac := findParticipant(td, "UAC")
			require.NotNil(t, uac)
			assert.False(t, get(findParticipant(td, "UAS")), "UAS never carries the attribute")
			return get(uac), td.Warnings
		}
	}
	config := func(key string, get func(*types.TestDefinition) bool) func(*testing.T, string) (bool, []string) {
		return func(t *testing.T, v string) (bool, []string) {
			td, err := Parse(fmt.Sprintf(configTmpl, strings.TrimSpace("%% @"+key+" "+v)))
			require.NoError(t, err)
			return get(td), td.Warnings
		}
	}
	// step runs one step line below the annotation (pre) or above it (post).
	step := func(pre bool, key, stepLine string, get func(*types.Step) bool) func(*testing.T, string) (bool, []string) {
		return func(t *testing.T, v string) (bool, []string) {
			ann := strings.TrimSpace("%% @" + key + " " + v)
			body := ann + "\n  " + stepLine
			if !pre {
				body = stepLine + "\n  " + ann
			}
			td, err := Parse("sequenceDiagram\n  participant UAC\n  participant UAS\n  UAC->>UAS: INVITE\n  " + body + "\n")
			require.NoError(t, err)
			return get(&td.Steps[len(td.Steps)-1]), td.Warnings
		}
	}
	echo := func(t *testing.T, v string) (bool, []string) {
		td, err := Parse("sequenceDiagram\n  participant UAC\n  participant UAS\n  UAC->>UAS: INVITE\n  %% @media.echoMode " + v + "\n  Note over UAC,UAS: RTP\n")
		require.NoError(t, err)
		last := td.Steps[len(td.Steps)-1]
		require.NotNil(t, last.Media)
		return last.Media.EchoMode, td.Warnings
	}

	// A row's accept and reject lists are spellings; warn lists the rejected
	// spellings that also append a warning.
	for _, tc := range []struct {
		name   string
		read   func(*testing.T, string) (bool, []string)
		accept []string
		reject []string
		warn   []string
	}{
		{
			name:   "participant tls_insecure",
			read:   participant("tls_insecure", func(p *types.Participant) bool { return p.TLSInsecure }),
			accept: []string{"true", "TRUE", "True"},
			reject: []string{"1", "yes", "on", "false", "0", "t", ""},
		},
		{
			name:   "participant rtcp_mux",
			read:   participant("rtcp_mux", func(p *types.Participant) bool { return p.RTCPMux }),
			accept: []string{"true", "TRUE", "True", "1"},
			reject: []string{"yes", "on", "false", "0", "t", ""},
		},
		{
			name:   "participant cn",
			read:   participant("cn", func(p *types.Participant) bool { return p.CN }),
			accept: []string{"true", "TRUE", "True", "1"},
			reject: []string{"yes", "on", "false", "0", "t", ""},
		},
		{
			name:   "participant reliable100rel",
			read:   participant("reliable100rel", func(p *types.Participant) bool { return p.Reliable100rel }),
			accept: []string{"true", "TRUE", "True", "1"},
			reject: []string{"yes", "on", "false", "0", "t", ""},
		},
		{
			name:   "participant reliable_100rel",
			read:   participant("reliable_100rel", func(p *types.Participant) bool { return p.Reliable100rel }),
			accept: []string{"true", "TRUE", "True", "1"},
			reject: []string{"yes", "on", "false", "0", "t", ""},
		},
		{
			name:   "@media.send_cn",
			read:   config("media.send_cn", func(td *types.TestDefinition) bool { return td.MediaDefaults != nil && td.MediaDefaults.SendCN }),
			accept: []string{"true", "TRUE", "True", "1", "on", "ON", "yes", "Yes"},
			reject: []string{"false", "FALSE", "0", "off", "no", "", "maybe", "t", "y"},
			warn:   []string{"maybe", "t", "y"},
		},
		{
			name:   "@srtp.rekey",
			read:   config("srtp.rekey", func(td *types.TestDefinition) bool { return td.MediaDefaults != nil && td.MediaDefaults.SRTPRekey }),
			accept: []string{"true", "TRUE", "True", "1", "on", "ON", "yes", "Yes"},
			reject: []string{"false", "FALSE", "0", "off", "no", "", "maybe", "t", "y"},
			warn:   []string{"maybe", "t", "y"},
		},
		{
			// @capture reads as "recording on", so the accepted set is the
			// spellings that leave capture enabled and the true value is
			// CaptureDisabled.
			name:   "@capture disables",
			read:   config("capture", func(td *types.TestDefinition) bool { return td.CaptureDisabled }),
			accept: []string{"none", "NONE", "off", "Off", "false", "FALSE"},
			reject: []string{"on", "true", "all", "", "1", "0", "no", "maybe"},
			warn:   []string{"1", "0", "no", "maybe"},
		},
		{
			name:   "@sdp.preview",
			read:   step(true, "sdp.preview", "UAS-->>UAC: 183 Session Progress", func(s *types.Step) bool { return s.SDP != nil && s.SDP.Preview }),
			accept: []string{"", "true", "TRUE", "1", " true"},
			reject: []string{"false", "0", "yes", "on", "t"},
		},
		{
			name:   "@reliable",
			read:   step(false, "reliable", "UAS-->>UAC: 180 Ringing", func(s *types.Step) bool { return s.Reliable }),
			accept: []string{"", "true", "TRUE", "1"},
			reject: []string{"false", "0", "yes", "on", "t"},
		},
		{
			name:   "@allow_illegal",
			read:   step(false, "allow_illegal", "UAC->>UAS: UPDATE", func(s *types.Step) bool { return s.AllowIllegal }),
			accept: []string{"", "true", "TRUE", "1"},
			reject: []string{"false", "0", "yes", "on", "t"},
		},
		{
			// Inverted: anything but false turns it on, an unset value included.
			name: "@sdp.rtcp-mux",
			read: step(true, "sdp.rtcp-mux", "UAS-->>UAC: 200 OK", func(s *types.Step) bool {
				return s.SDP != nil && s.SDP.RTCPMux != nil && *s.SDP.RTCPMux
			}),
			accept: []string{"", "true", "TRUE", "1", "yes", "on", "0", "no", "maybe"},
			reject: []string{"false", "FALSE", "False", " false"},
		},
		{
			name:   "@media.echoMode",
			read:   echo,
			accept: []string{"true", "TRUE", "True", "t", "T", "1"},
			reject: []string{"false", "FALSE", "False", "f", "F", "0", "yes", "on", "no", "", "maybe"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, v := range tc.accept {
				t.Run("accepts "+v, func(t *testing.T) {
					got, _ := tc.read(t, v)
					assert.True(t, got)
				})
			}
			for _, v := range tc.reject {
				t.Run("rejects "+v, func(t *testing.T) {
					got, warnings := tc.read(t, v)
					assert.False(t, got)
					if slices.Contains(tc.warn, v) {
						assert.NotEmpty(t, warnings, "a warning names the unrecognized value")
					} else {
						assert.Empty(t, warnings)
					}
				})
			}
		})
	}
}
