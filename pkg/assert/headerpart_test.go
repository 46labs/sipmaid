package assert

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/types"
)

func TestParseHeaderSubject(t *testing.T) {
	for _, tt := range []struct {
		in   string
		want headerSubject
		err  bool
	}{
		{in: "Contact", want: headerSubject{name: "Contact"}},
		{in: "Contact.host", want: headerSubject{name: "Contact", part: "host"}},
		{in: "Record-Route[*].host", want: headerSubject{name: "Record-Route", sel: "*", part: "host"}},
		{in: "Contact[2]", want: headerSubject{name: "Contact", sel: "2"}},
		{in: "History-Info[*].param.index", want: headerSubject{name: "History-Info", sel: "*", part: "param.index"}},
		{in: "Contact.uriparam.transport", want: headerSubject{name: "Contact", part: "uriparam.transport"}},
		{in: "X-A.B", err: true},
		{in: "X-A.B[1]", want: headerSubject{name: "X-A.B", sel: "1"}},
		{in: "X-A.B[1].host", want: headerSubject{name: "X-A.B", sel: "1", part: "host"}},
		{in: "Contact.hostype", err: true},
		{in: "Contact.param.", err: true},
		{in: "Contact[0]", err: true},
		{in: "Contact[x]", err: true},
		{in: "Contact[1", err: true},
		{in: "Contact[1].nope", err: true},
		{in: "Contact[1]host", err: true},
		{in: "[*].host", err: true},
		{in: "Contact.param.foo=bar", err: true},
		{in: "Contact.uriparam.a b", err: true},
		{in: ".host", err: true},
		{in: "", err: true},
	} {
		got, err := parseHeaderSubject(tt.in)
		if tt.err {
			assert.Error(t, err, tt.in)
			continue
		}
		require.NoError(t, err, tt.in)
		assert.Equal(t, tt.want, got, tt.in)
	}
}

var partHeaders = map[string]string{
	"Contact":      `"SBC, One" <sip:+15551234567@sbc.example.com:5061;transport=tls>;expires=60, <sip:x@10.0.0.1>`,
	"Record-Route": "<sip:sbc.example.com;lr>, <sip:[2001:db8::1];lr>",
	"Via":          "SIP/2.0/TLS sbc.example.com:5061;branch=z9hG4bK1;received=1.2.3.4",
	"History-Info": "<sip:a@x.example.com>;index=1, <sip:b@x.example.com>;index=1.1",
	"X-Bad":        "not a uri",
	"X-Wild":       "*",
	"X-Empty-Host": "<sip:user@-bad-.example.com>",
	"X-Route.host": "literal",
	"X-Route":      "<sip:r.example.com>",
	"Via6":         "<sip:[2001:db8::1]>",
	"X-Mapped":     "<sip:[::ffff:192.0.2.1]>",
	"X-A.B":        "one",
}

func TestEvaluateHeaderParts(t *testing.T) {
	for _, tt := range []struct {
		subject string
		op      types.AssertOp
		value   string
		pass    bool
	}{
		{"Contact.host", types.AssertEquals, "sbc.example.com", true},
		{"contact.host", types.AssertEquals, "sbc.example.com", true},
		{"Contact.user", types.AssertFormat, `^\+1[0-9]{10}$`, true},
		{"Contact.port", types.AssertEquals, "5061", true},
		{"Contact.scheme", types.AssertEquals, "sip", true},
		{"Contact.display", types.AssertEquals, "SBC, One", true},
		{"Contact.param.expires", types.AssertEquals, "60", true},
		{"Contact.uriparam.transport", types.AssertEquals, "tls", true},
		{"Contact.uriparam.TRANSPORT", types.AssertEquals, "tls", true},
		{"Contact.uri", types.AssertContains, "sbc.example.com:5061", true},
		{"Contact.hosttype", types.AssertEquals, "fqdn", true},
		{"Contact[2].hosttype", types.AssertEquals, "ipv4", true},
		{"Contact[2].port", types.AssertAbsent, "", true},
		{"Contact[2].port", types.AssertPresent, "", false},
		{"Contact[2].user", types.AssertEquals, "x", true},
		{"Contact[2].display", types.AssertAbsent, "", true},
		{"Record-Route.user", types.AssertAbsent, "", true},
		{"X-Wild.host", types.AssertAbsent, "", true},
		{"X-Route.host[1]", types.AssertEquals, "literal", true},
		{"X-Route.host", types.AssertAbsent, "", false},
		{"X-Route.host", types.AssertEquals, "r.example.com", false},
		{"X-Route[1].host", types.AssertEquals, "r.example.com", true},
		{"Contact[3].host", types.AssertPresent, "", false},
		{"Contact[3].host", types.AssertAbsent, "", false},
		{"Diversion.host", types.AssertAbsent, "", true},
		{"Contact[*].hosttype", types.AssertEquals, "fqdn", false},
		{"Record-Route[*].hosttype", types.AssertEquals, "fqdn", false},
		{"Record-Route[2].hosttype", types.AssertEquals, "ipv6", true},
		{"Record-Route[1].host", types.AssertEquals, "sbc.example.com", true},
		{"Record-Route[2].host", types.AssertEquals, "2001:db8::1", true},
		{"Via6.host", types.AssertEquals, "{msg.Record-Route[2].host}", true},
		{"Diversion[*].host", types.AssertEquals, "nowhere", true},
		{"Diversion.host", types.AssertEquals, "nowhere", false},
		{"Via.host", types.AssertEquals, "sbc.example.com", true},
		{"Via.port", types.AssertEquals, "5061", true},
		{"Via.param.received", types.AssertEquals, "1.2.3.4", true},
		{"History-Info[*].param.index", types.AssertPresent, "", true},
		{"History-Info[2].param.index", types.AssertEquals, "1.1", true},
		{"Contact.param.nope", types.AssertAbsent, "", true},
		{"Contact.param.nope", types.AssertEquals, "x", false},
		{"X-Bad.host", types.AssertPresent, "", false},
		{"X-Bad[*].host", types.AssertPresent, "", false},
		{"Record-Route[2]", types.AssertEquals, "<sip:[2001:db8::1];lr>", true},
		{"X-Wild.hosttype", types.AssertEquals, "fqdn", false},
		{"X-Wild.hosttype", types.AssertAbsent, "", true},
		{"X-Wild.uri", types.AssertEquals, "*", true},
		{"X-Mapped.hosttype", types.AssertEquals, "ipv6", true},
		{"Diversion[*].host", types.AssertFormat, "[", false},
		{"Diversion[*].host", types.AssertMatches, "[", false},
		{"X-A.B[*]", types.AssertCount, "1", true},
		{"X-A.B[*]", types.AssertCount, "2", false},
		{"X-Wild.scheme", types.AssertAbsent, "", true},
		{"X-Wild.user", types.AssertAbsent, "", true},
		{"X-Empty-Host.hosttype", types.AssertEquals, "fqdn", false},
		{"Contact.hostype", types.AssertAbsent, "", false},
	} {
		value, err := ResolveMessageRefs(tt.value, partHeaders)
		require.NoError(t, err)
		rule := types.AssertRule{Domain: types.AssertHeader, Subject: tt.subject, Operator: tt.op, Value: value}
		res := EvaluateHeader(rule, partHeaders)
		assert.Equal(t, tt.pass, res.Passed, "%s %s %q: actual %q error %q", tt.subject, tt.op, tt.value, res.Actual, res.Error)
	}
}

// TestHeaderPartCount: count reads a header, not a part.
func TestHeaderPartCount(t *testing.T) {
	rule := types.AssertRule{Domain: types.AssertHeader, Subject: "Contact[*].host", Operator: types.AssertCount, Value: "2"}
	assert.False(t, Supported(rule))
	assert.Contains(t, EvaluateHeader(rule, partHeaders).Error, "unsupported operator")
}

func TestResolveMessageRefs(t *testing.T) {
	got, err := ResolveMessageRefs("{msg.Contact.host}", partHeaders)
	require.NoError(t, err)
	assert.Equal(t, "sbc.example.com", got)
	got, err = ResolveMessageRefs("x{msg.Via.port}y{msg.Record-Route[2].hosttype}", partHeaders)
	require.NoError(t, err)
	assert.Equal(t, "x5061yipv6", got)
	got, err = ResolveMessageRefs("{sbc_fqdn}", partHeaders)
	require.NoError(t, err)
	assert.Equal(t, "{sbc_fqdn}", got, "only msg. references resolve")
	for _, bad := range []string{"{msg.}", "{msg.Contact.host", "x {msg.Contact.host} {msg.", "{msg.Record-Route[*].host}", "{msg.Contact[2].port}", "{msg.X-Route.host}", "{msg.Missing.host}", "{msg.Contact[9].host}", "{msg.X-Bad.host}", "{msg.Contact[0]}"} {
		_, err := ResolveMessageRefs(bad, partHeaders)
		assert.Error(t, err, bad)
	}
}

// TestRecordRouteMatchesContact: the plan's Record-Route rule as written.
func TestRecordRouteMatchesContact(t *testing.T) {
	rule := func(headers map[string]string) Result {
		v, err := ResolveMessageRefs("{msg.Contact.host}", headers)
		require.NoError(t, err)
		return EvaluateHeader(types.AssertRule{Domain: types.AssertHeader, Subject: "Record-Route[*].host", Operator: types.AssertEquals, Value: v}, headers)
	}
	contact := "<sip:+15551234567@sbc.example.com:5061>"
	assert.True(t, rule(map[string]string{"Contact": contact}).Passed, "no Record-Route")
	assert.True(t, rule(map[string]string{"Contact": contact, "Record-Route": "<sip:sbc.example.com;lr>"}).Passed)
	assert.False(t, rule(map[string]string{"Contact": contact, "Record-Route": "<sip:sbc.example.com;lr>, <sip:10.0.0.1;lr>"}).Passed)
}

func TestRequestURIParts(t *testing.T) {
	headers := map[string]string{"Request-URI": "sip:+15551234567@sbc.example.com;user=phone"}
	for _, tt := range []struct {
		subject, value string
		pass           bool
	}{
		{"Request-URI.user", "+15551234567", true},
		{"Request-URI.uriparam.user", "phone", true},
		{"Request-URI.param.user", "phone", true},
		{"Request-URI.host", "sbc.example.com", true},
		{"Request-URI.user", "15551234567", false},
	} {
		rule := types.AssertRule{Domain: types.AssertRURI, Subject: tt.subject, Operator: types.AssertEquals, Value: tt.value}
		res := EvaluateHeader(rule, headers)
		assert.Equal(t, tt.pass, res.Passed, "%s: %s", tt.subject, res.Error)
	}
}

func TestCheckHeaderSubjectAndRefs(t *testing.T) {
	assert.NoError(t, CheckHeaderSubject(types.AssertHeader, "Record-Route[*].host"))
	assert.Error(t, CheckHeaderSubject(types.AssertHeader, "Contact[1].nope"))
	assert.Error(t, CheckHeaderSubject(types.AssertHeader, "Contact.hostype"))
	assert.NoError(t, CheckHeaderSubject(types.AssertRURI, "Request-URI.user"))
	assert.Error(t, CheckHeaderSubject(types.AssertRURI, "Request-URI.hostype"))
	assert.Error(t, CheckHeaderSubject(types.AssertRURI, "Request-URI[1]"))
	assert.NoError(t, CheckMessageRefs("{msg.Contact.host} {sbc}"))
	assert.Error(t, CheckMessageRefs("{msg.Contact[*].host}"))
	assert.Error(t, CheckMessageRefs("{msg.Contact[0]}"))
	assert.Error(t, CheckMessageRefs("{msg.}"))
	assert.Error(t, CheckMessageRefs("{msg.Contact.host"))
}

// TestIPv6HostAcrossParsers: Via and an address header name the same IPv6
// host the same way.
func TestIPv6HostAcrossParsers(t *testing.T) {
	headers := map[string]string{"Via": "SIP/2.0/UDP [2001:db8::1]:5060;branch=z9hG4bK1", "Contact": "<sip:u@[2001:db8::1]:5060>"}
	host, err := ResolveMessageRefs("{msg.Contact.host}", headers)
	require.NoError(t, err)
	res := EvaluateHeader(types.AssertRule{Domain: types.AssertHeader, Subject: "Via.host", Operator: types.AssertEquals, Value: host}, headers)
	assert.True(t, res.Passed, "Via %q vs Contact %q: %s", res.Actual, host, res.Error)
}
