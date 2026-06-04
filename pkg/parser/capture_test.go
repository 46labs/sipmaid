package parser

import (
	"strings"
	"testing"
)

func TestParseCapture_DefaultEnabled(t *testing.T) {
	input := `sequenceDiagram
  %% @name capture-default
  participant UAC
  participant UAS
  UAC->>UAS: INVITE
`
	td, err := Parse(input)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if td.CaptureDisabled {
		t.Errorf("expected CaptureDisabled=false (default on); got true")
	}
}

func TestParseCapture_NoneDisables(t *testing.T) {
	input := `sequenceDiagram
  %% @name capture-off
  %% @capture none
  participant UAC
  participant UAS
  UAC->>UAS: INVITE
`
	td, err := Parse(input)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !td.CaptureDisabled {
		t.Errorf("expected CaptureDisabled=true; got false")
	}
	if len(td.Warnings) != 0 {
		t.Errorf("@capture none should not warn; got %v", td.Warnings)
	}
}

func TestParseCapture_AliasesNone(t *testing.T) {
	// "off" and "false" must behave like "none".
	for _, v := range []string{"off", "false", "NONE", "Off", "FALSE"} {
		t.Run(v, func(t *testing.T) {
			input := `sequenceDiagram
  %% @name capture-` + v + `
  %% @capture ` + v + `
  participant UAC
  UAC->>UAS: INVITE
`
			td, err := Parse(input)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if !td.CaptureDisabled {
				t.Errorf("@capture %q: expected CaptureDisabled=true", v)
			}
		})
	}
}

func TestParseCapture_AliasesOn(t *testing.T) {
	for _, v := range []string{"on", "true", "all", "ON"} {
		t.Run(v, func(t *testing.T) {
			input := `sequenceDiagram
  %% @name capture-on
  %% @capture ` + v + `
  participant UAC
  UAC->>UAS: INVITE
`
			td, err := Parse(input)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if td.CaptureDisabled {
				t.Errorf("@capture %q: expected CaptureDisabled=false", v)
			}
		})
	}
}

func TestParseCapture_UnknownValue_Warns(t *testing.T) {
	input := `sequenceDiagram
  %% @name capture-bad
  %% @capture maybe
  participant UAC
  UAC->>UAS: INVITE
`
	td, err := Parse(input)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if td.CaptureDisabled {
		t.Errorf("unknown @capture value should keep default (enabled); got disabled")
	}
	var sawWarn bool
	for _, w := range td.Warnings {
		if strings.Contains(w, "@capture") {
			sawWarn = true
		}
	}
	if !sawWarn {
		t.Errorf("expected @capture warning; got %v", td.Warnings)
	}
}
