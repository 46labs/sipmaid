package endpoint

import (
	"slices"
	"strings"
	"testing"

	"github.com/emiago/sipgo/sip"

	"github.com/46labs/sipmaid/pkg/stirshaken"
)

// makeINVITE builds a minimal *sip.Request with From-user and To-user
// set; that is all bindPASSporTToRequest inspects.
func makeINVITE(fromUser, toUser string) *sip.Request {
	req := sip.NewRequest(sip.INVITE, sip.Uri{Scheme: "sip", User: toUser, Host: "example.test"})
	req.AppendHeader(&sip.FromHeader{Address: sip.Uri{Scheme: "sip", User: fromUser, Host: "example.test"}})
	req.AppendHeader(&sip.ToHeader{Address: sip.Uri{Scheme: "sip", User: toUser, Host: "example.test"}})
	return req
}

// TestBindPASSporTToRequest covers the RFC 8224 §6.4.1 binding contract:
// a PASSporT whose orig/dest does not match the INVITE's From/To must
// be rejected even if the signature and cert chain are valid.
func TestBindPASSporTToRequest(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		passport  stirshaken.PASSporT
		fromUser  string
		toUser    string
		wantError bool
		errSubstr string
	}{
		{
			name: "exact match passes",
			passport: stirshaken.PASSporT{
				Orig: stirshaken.OrigIdentity{TN: "+15551234567"},
				Dest: stirshaken.DestIdentity{TN: []string{"+18005551234"}},
			},
			fromUser:  "+15551234567",
			toUser:    "+18005551234",
			wantError: false,
		},
		{
			name: "all-digit user gets normalized with leading +",
			passport: stirshaken.PASSporT{
				Orig: stirshaken.OrigIdentity{TN: "+15551234567"},
				Dest: stirshaken.DestIdentity{TN: []string{"+18005551234"}},
			},
			fromUser:  "15551234567", // no "+", made E.164 by e164
			toUser:    "18005551234",
			wantError: false,
		},
		{
			name: "claims in canonical form bind (RFC 8224 §8.3)",
			passport: stirshaken.PASSporT{
				Orig: stirshaken.OrigIdentity{TN: "15551234567"},
				Dest: stirshaken.DestIdentity{TN: []string{"18005551234"}},
			},
			fromUser:  "+15551234567",
			toUser:    "18005551234",
			wantError: false,
		},
		{
			name: "a non-leading + in a claim is not removed — REJECT",
			passport: stirshaken.PASSporT{
				Orig: stirshaken.OrigIdentity{TN: "1+5551234567"},
				Dest: stirshaken.DestIdentity{TN: []string{"18005551234"}},
			},
			fromUser:  "15551234567",
			toUser:    "18005551234",
			wantError: true,
			errSubstr: "orig.tn",
		},
		{
			name: "dest array containing the To-user passes",
			passport: stirshaken.PASSporT{
				Orig: stirshaken.OrigIdentity{TN: "+15551234567"},
				Dest: stirshaken.DestIdentity{TN: []string{"+12025550000", "+18005551234", "+13105550000"}},
			},
			fromUser:  "+15551234567",
			toUser:    "+18005551234",
			wantError: false,
		},
		{
			name: "orig TN does not match From — REJECT (replay defense)",
			passport: stirshaken.PASSporT{
				Orig: stirshaken.OrigIdentity{TN: "+19998887777"}, // attacker
				Dest: stirshaken.DestIdentity{TN: []string{"+18005551234"}},
			},
			fromUser:  "+15551234567",
			toUser:    "+18005551234",
			wantError: true,
			errSubstr: "orig.tn",
		},
		{
			name: "dest TN array does not contain To — REJECT (replay defense)",
			passport: stirshaken.PASSporT{
				Orig: stirshaken.OrigIdentity{TN: "+15551234567"},
				Dest: stirshaken.DestIdentity{TN: []string{"+12025550000"}}, // someone else
			},
			fromUser:  "+15551234567",
			toUser:    "+18005551234",
			wantError: true,
			errSubstr: "dest.tn",
		},
		{
			name: "non-E.164 From user (alice) — REJECT under strict policy",
			passport: stirshaken.PASSporT{
				Orig: stirshaken.OrigIdentity{TN: "alice"}, // not E.164
				Dest: stirshaken.DestIdentity{TN: []string{"+18005551234"}},
			},
			fromUser:  "alice",
			toUser:    "+18005551234",
			wantError: true,
			errSubstr: "From user",
		},
		{
			name: "non-E.164 To user (bob) — REJECT under strict policy",
			passport: stirshaken.PASSporT{
				Orig: stirshaken.OrigIdentity{TN: "+15551234567"},
				Dest: stirshaken.DestIdentity{TN: []string{"bob"}},
			},
			fromUser:  "+15551234567",
			toUser:    "bob",
			wantError: true,
			errSubstr: "To user",
		},
		{
			name: "non-E.164 orig.tn (e.g. attacker putting 'alice' in PASSporT) — REJECT",
			passport: stirshaken.PASSporT{
				Orig: stirshaken.OrigIdentity{TN: "not-a-number"},
				Dest: stirshaken.DestIdentity{TN: []string{"+18005551234"}},
			},
			fromUser:  "+15551234567",
			toUser:    "+18005551234",
			wantError: true,
			errSubstr: "orig.tn",
		},
		{
			name: "empty From user — REJECT (empty E.164 isn't valid)",
			passport: stirshaken.PASSporT{
				Orig: stirshaken.OrigIdentity{TN: ""},
				Dest: stirshaken.DestIdentity{TN: []string{"+18005551234"}},
			},
			fromUser:  "",
			toUser:    "+18005551234",
			wantError: true,
			errSubstr: "From user",
		},
		{
			name: "empty PASSporT orig.tn — REJECT",
			passport: stirshaken.PASSporT{
				Orig: stirshaken.OrigIdentity{TN: ""},
				Dest: stirshaken.DestIdentity{TN: []string{"+18005551234"}},
			},
			fromUser:  "+15551234567",
			toUser:    "+18005551234",
			wantError: true,
			errSubstr: "orig.tn",
		},
		{
			name: "empty PASSporT dest.tn array — REJECT",
			passport: stirshaken.PASSporT{
				Orig: stirshaken.OrigIdentity{TN: "+15551234567"},
				Dest: stirshaken.DestIdentity{TN: []string{}},
			},
			fromUser:  "+15551234567",
			toUser:    "+18005551234",
			wantError: true,
			errSubstr: "dest.tn",
		},
		{
			name: "non-E.164 entry inside dest.tn array — REJECT",
			passport: stirshaken.PASSporT{
				Orig: stirshaken.OrigIdentity{TN: "+15551234567"},
				Dest: stirshaken.DestIdentity{TN: []string{"bogus", "+18005551234"}},
			},
			fromUser:  "+15551234567",
			toUser:    "+18005551234",
			wantError: true,
			errSubstr: "is not a valid E.164",
		},
		{
			name: "16-digit number — REJECT (E.164 max is 15)",
			passport: stirshaken.PASSporT{
				Orig: stirshaken.OrigIdentity{TN: "+1234567890123456"},
				Dest: stirshaken.DestIdentity{TN: []string{"+18005551234"}},
			},
			fromUser:  "1234567890123456",
			toUser:    "+18005551234",
			wantError: true,
			errSubstr: "From user",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := makeINVITE(tc.fromUser, tc.toUser)
			err := bindPASSporTToRequest(&tc.passport, req)
			if tc.wantError {
				if err == nil {
					t.Fatalf("want error, got nil")
				}
				if tc.errSubstr != "" && !strings.Contains(err.Error(), tc.errSubstr) {
					t.Errorf("error %q does not contain %q", err, tc.errSubstr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

// TestAssertedTNs: the E.164 numbers of P-Asserted-Identity, from sip and
// tel URIs, in one header or several, two at most.
func TestAssertedTNs(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		headers []string
		want    []string
	}{
		{"sip and tel in one header", []string{`"Alice, Inc" <sip:+15551234567@carrier.example;user=phone>, <tel:+15559876543>`}, []string{"+15551234567", "+15559876543"}},
		{"comma in a quoted display name", []string{`"Alice, Inc" <sip:+15551234567@x>, <tel:+15559876543>`}, []string{"+15551234567", "+15559876543"}},
		{"one per header", []string{`<tel:15551234567>`, `<sip:+15559876543@x>`}, []string{"+15551234567", "+15559876543"}},
		{"separators canonicalized", []string{`<tel:+1-555-123-4567>`}, []string{"+15551234567"}},
		{"other schemes skipped", []string{`<http:+15551234567@host>`, `<tel:+15559876543>`}, []string{"+15559876543"}},
		{"non-numeric user skipped", []string{`<sip:alice@x>`, `<tel:+15551234567>`}, []string{"+15551234567"}},
		{"two at most", []string{`<tel:+15551111111>, <tel:+15552222222>, <tel:+15553333333>`}, []string{"+15551111111", "+15552222222"}},
		{"none", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := makeINVITE("+15550000000", "+18005551234")
			for _, h := range tc.headers {
				req.AppendHeader(sip.NewHeader("P-Asserted-Identity", h))
			}
			if got := assertedTNs(req); !slices.Equal(got, tc.want) {
				t.Fatalf("assertedTNs = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestBindAssertedIdentity: orig.tn binds to a P-Asserted-Identity TN, any
// of them, before From (ATIS-1000074 §5.3.1).
func TestBindAssertedIdentity(t *testing.T) {
	t.Parallel()

	passport := func(orig string) *stirshaken.PASSporT {
		return &stirshaken.PASSporT{Orig: stirshaken.OrigIdentity{TN: orig}, Dest: stirshaken.DestIdentity{TN: []string{"18005551234"}}}
	}
	req := makeINVITE("anonymous", "+18005551234")
	req.AppendHeader(sip.NewHeader("P-Asserted-Identity", `<sip:+15551234567@x>, <tel:+15559876543>`))
	for orig, ok := range map[string]bool{"15551234567": true, "15559876543": true, "15550000000": false} {
		err := bindPASSporTToRequest(passport(orig), req)
		if ok != (err == nil) {
			t.Errorf("orig.tn %s: err = %v, want bound %v", orig, err, ok)
		}
	}
}
