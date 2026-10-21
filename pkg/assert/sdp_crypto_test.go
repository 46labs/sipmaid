package assert

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/46labs/sipmaid/pkg/types"
)

func TestSDPCryptoFormat(t *testing.T) {
	const (
		key30 = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwd"
		key46 = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8gISIjJCUmJygpKissLQ=="
		key28 = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGw=="
		key29 = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxw="
	)
	sdp := func(crypto ...string) []byte {
		var body strings.Builder
		body.WriteString("v=0\r\no=- 1 1 IN IP4 10.0.0.1\r\ns=-\r\nc=IN IP4 10.0.0.1\r\nt=0 0\r\nm=audio 4000 RTP/SAVP 0\r\n")
		for _, c := range crypto {
			body.WriteString("a=crypto:" + c + "\r\n")
		}
		return []byte(body.String())
	}
	for _, tt := range []struct {
		name   string
		value  string
		crypto []string
		pass   bool
	}{
		{"80-bit tag", "rfc4568", []string{"1 AES_CM_128_HMAC_SHA1_80 inline:" + key30}, true},
		{"AES-256", "rfc4568", []string{"1 AES_256_CM_HMAC_SHA1_32 inline:" + key46}, true},
		{"GCM", "rfc4568", []string{"1 AEAD_AES_128_GCM inline:" + key28}, true},
		{"lifetime and MKI", "rfc4568 lifetime", []string{"1 AES_CM_128_HMAC_SHA1_80 inline:" + key30 + "|2^31|1:4"}, true},
		{"decimal lifetime", "rfc4568 lifetime", []string{"1 AES_CM_128_HMAC_SHA1_80 inline:" + key30 + "|1048576"}, true},
		{"MKI alone", "rfc4568", []string{"1 AES_CM_128_HMAC_SHA1_80 inline:" + key30 + "|1:4"}, true},
		{"two lines", "rfc4568", []string{"1 AES_CM_128_HMAC_SHA1_80 inline:" + key30, "2 AES_256_CM_HMAC_SHA1_80 inline:" + key46}, true},
		{"session params", "rfc4568", []string{"1 AES_CM_128_HMAC_SHA1_80 inline:" + key30 + " UNENCRYPTED_SRTCP"}, true},

		{"no crypto line", "rfc4568", nil, false},
		{"bad second line", "rfc4568", []string{"1 AES_CM_128_HMAC_SHA1_80 inline:" + key30, "2 AES_256_CM_HMAC_SHA1_80 inline:" + key30}, false},
		{"invalid base64", "rfc4568", []string{"1 AES_CM_128_HMAC_SHA1_80 inline:not*base64"}, false},
		{"wrong key length", "rfc4568", []string{"1 AES_CM_128_HMAC_SHA1_80 inline:" + key29}, false},
		{"missing lifetime", "rfc4568 lifetime", []string{"1 AES_CM_128_HMAC_SHA1_80 inline:" + key30 + "|1:4"}, false},
		{"malformed lifetime", "rfc4568", []string{"1 AES_CM_128_HMAC_SHA1_80 inline:" + key30 + "|2^x"}, false},
		{"malformed MKI", "rfc4568", []string{"1 AES_CM_128_HMAC_SHA1_80 inline:" + key30 + "|2^31|1:"}, false},
		{"MKI length over 128", "rfc4568", []string{"1 AES_CM_128_HMAC_SHA1_80 inline:" + key30 + "|1:129"}, false},
		{"dangling separator", "rfc4568", []string{"1 AES_CM_128_HMAC_SHA1_80 inline:" + key30 + "|"}, false},
		{"unknown format", "rfc4568x", []string{"1 AES_CM_128_HMAC_SHA1_80 inline:" + key30}, false},
		{"two lifetimes", "rfc4568", []string{"1 AES_CM_128_HMAC_SHA1_80 inline:" + key30 + "|2^31|2^20"}, false},
		{"MKI before lifetime", "rfc4568", []string{"1 AES_CM_128_HMAC_SHA1_80 inline:" + key30 + "|1:4|2^31"}, false},
		{"unknown suite", "rfc4568", []string{"1 FOO_128_HMAC_SHA1_80 inline:" + key30}, false},
		{"F8", "rfc4568", []string{"1 F8_128_HMAC_SHA1_80 inline:" + key30}, true},
		{"non-numeric tag", "rfc4568", []string{"a AES_CM_128_HMAC_SHA1_80 inline:" + key30}, false},
		{"no inline", "rfc4568", []string{"1 AES_CM_128_HMAC_SHA1_80 " + key30}, false},
		{"no key params", "rfc4568", []string{"1 AES_CM_128_HMAC_SHA1_80"}, false},
	} {
		rule := types.AssertRule{Domain: types.AssertSDP, Subject: "crypto", Operator: types.AssertFormat, Value: tt.value}
		res := EvaluateSDP(rule, sdp(tt.crypto...))
		assert.Equal(t, tt.pass, res.Passed, "%s: %s", tt.name, res.Error)
	}
}
