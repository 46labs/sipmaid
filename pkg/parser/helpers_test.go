package parser

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestParseTags(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want []string
	}{
		{"", nil},
		{" , ", nil},
		{"smoke", []string{"smoke"}},
		{"smoke, dut ,,media", []string{"smoke", "dut", "media"}},
	} {
		assert.Equal(t, tc.want, ParseTags(tc.in), "%q", tc.in)
	}
}

func TestSplitAttr(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want attribute
		ok   bool
	}{
		{" @name hello world ", attribute{key: "name", value: "hello world"}, true},
		{"@timeout", attribute{key: "timeout"}, true},
		{"@assert.sdp.direction equals sendrecv", attribute{key: "assert.sdp.direction", value: "equals sendrecv"}, true},
		{"plain text", attribute{}, false},
		{"", attribute{}, false},
	} {
		got, ok := splitAttr(tc.in)
		assert.Equal(t, tc.ok, ok, "%q", tc.in)
		assert.Equal(t, tc.want, got, "%q", tc.in)
	}
	a, ok := parseAttribute("%% @tags smoke, dut")
	assert.True(t, ok)
	assert.Equal(t, attribute{key: "tags", value: "smoke, dut"}, a)
	a, ok = parseNoteAttribute("Note over UAC,UAS: @media sendrecv 2s")
	assert.True(t, ok)
	assert.Equal(t, attribute{key: "media", value: "sendrecv 2s"}, a)
	_, ok = parseNoteAttribute("Note over UAC,UAS: Early media")
	assert.False(t, ok)
}

func TestBoolHelpers(t *testing.T) {
	for _, tc := range []struct {
		in     string
		on, ok bool
	}{
		{"true", true, true}, {"1", true, true}, {"ON", true, true}, {" yes ", true, true},
		{"false", false, true}, {"0", false, true}, {"off", false, true}, {"no", false, true}, {"", false, true},
		{"maybe", false, false}, {"2", false, false},
	} {
		on, ok := lenientBool(tc.in)
		assert.Equal(t, tc.on, on, "%q", tc.in)
		assert.Equal(t, tc.ok, ok, "%q", tc.in)
	}
	for in, want := range map[string]bool{"true": true, "TRUE": true, "1": true, "yes": false, "on": false, "": false, "0": false} {
		assert.Equal(t, want, strictBool(in), "%q", in)
	}
}
