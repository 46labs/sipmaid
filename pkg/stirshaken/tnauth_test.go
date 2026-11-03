package stirshaken

import (
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSPC: the SHAKEN profile of TNAuthList (ATIS-1000080 §6.4.1.2).
func TestSPC(t *testing.T) {
	entry := func(tag int, compound bool, inner []byte) asn1.RawValue {
		return asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: tag, IsCompound: compound, Bytes: inner}
	}
	ia5 := func(s string) []byte {
		b, err := asn1.MarshalWithParams(s, "ia5")
		require.NoError(t, err)
		return b
	}
	list := func(entries ...asn1.RawValue) []pkix.Extension {
		v, err := asn1.Marshal(entries)
		require.NoError(t, err)
		return []pkix.Extension{{Id: OIDTNAuthList, Value: v}}
	}
	for _, tc := range []struct {
		name string
		exts []pkix.Extension
		spc  string
		err  string
	}{
		{name: "explicit SPC", exts: []pkix.Extension{TNAuthListExtension("709J")}, spc: "709J"},
		{name: "implicit SPC", exts: list(entry(0, false, []byte("1234"))), spc: "1234"},
		{name: "no TNAuthList", err: "no TNAuthList"},
		{name: "two SPCs", exts: list(entry(0, true, ia5("1234")), entry(0, true, ia5("5678"))), err: "2 entries"},
		{name: "a TN, not an SPC", exts: list(entry(2, true, ia5("15551234567"))), err: "not an SPC"},
		{name: "lower case", exts: list(entry(0, true, ia5("ab12"))), err: "upper-case"},
		{name: "empty", exts: list(entry(0, true, ia5(""))), err: "empty"},
		{name: "malformed", exts: []pkix.Extension{{Id: OIDTNAuthList, Value: []byte{0x30, 0x05}}}, err: "malformed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spc, err := SPC(&x509.Certificate{Extensions: tc.exts})
			if tc.err != "" {
				require.ErrorContains(t, err, tc.err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.spc, spc)
		})
	}
}
