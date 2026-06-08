package parser

import (
	"strings"
	"testing"
)

func TestParseMediaSendCN_DefaultDisabled(t *testing.T) {
	input := `sequenceDiagram
  %% @name no-cn
  participant UAC
  UAC->>UAS: INVITE
`
	td, err := Parse(input)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if td.MediaDefaults != nil && td.MediaDefaults.SendCN {
		t.Errorf("default must be SendCN=false; got true")
	}
}

func TestParseMediaSendCN_TrueAliases(t *testing.T) {
	for _, v := range []string{"true", "True", "TRUE", "1", "on", "yes"} {
		t.Run(v, func(t *testing.T) {
			input := `sequenceDiagram
  %% @name cn-on
  %% @media.send_cn ` + v + `
  participant UAC
  UAC->>UAS: INVITE
`
			td, err := Parse(input)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if td.MediaDefaults == nil || !td.MediaDefaults.SendCN {
				t.Errorf("@media.send_cn %q: expected SendCN=true", v)
			}
		})
	}
}

func TestParseMediaSendCN_FalseAliases(t *testing.T) {
	for _, v := range []string{"false", "False", "0", "off", "no"} {
		t.Run(v, func(t *testing.T) {
			input := `sequenceDiagram
  %% @name cn-off
  %% @media.send_cn ` + v + `
  participant UAC
  UAC->>UAS: INVITE
`
			td, err := Parse(input)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if td.MediaDefaults != nil && td.MediaDefaults.SendCN {
				t.Errorf("@media.send_cn %q: expected SendCN=false", v)
			}
		})
	}
}

func TestParseMediaSendCN_InvalidValue_Warns(t *testing.T) {
	input := `sequenceDiagram
  %% @name cn-bad
  %% @media.send_cn maybe
  participant UAC
  UAC->>UAS: INVITE
`
	td, err := Parse(input)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if td.MediaDefaults != nil && td.MediaDefaults.SendCN {
		t.Errorf("unknown @media.send_cn value should keep default (false); got true")
	}
	sawWarn := false
	for _, w := range td.Warnings {
		if strings.Contains(w, "@media.send_cn") {
			sawWarn = true
		}
	}
	if !sawWarn {
		t.Errorf("expected warning for unknown value; got %v", td.Warnings)
	}
}
