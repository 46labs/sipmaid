package sdp

import (
	"testing"

	"github.com/pion/srtp/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseCrypto(t *testing.T) {
	for _, tc := range []struct {
		line     string
		want     Crypto
		rendered string // "" when String renders the line as it was
	}{
		{"a=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:KEY", Crypto{Tag: "1", Suite: "AES_CM_128_HMAC_SHA1_80", Key: "KEY"}, ""},
		{"a=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:KEY|2^31", Crypto{Tag: "1", Suite: "AES_CM_128_HMAC_SHA1_80", Key: "KEY", Lifetime: "2^31"}, ""},
		{"a=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:KEY|2^31|1:4", Crypto{Tag: "1", Suite: "AES_CM_128_HMAC_SHA1_80", Key: "KEY", Lifetime: "2^31", MKI: "1:4"}, ""},
		{"a=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:KEY|1:4", Crypto{Tag: "1", Suite: "AES_CM_128_HMAC_SHA1_80", Key: "KEY", MKI: "1:4"}, ""},
		{"a=crypto:2 AES_CM_128_HMAC_SHA1_32 inline:KEY|2^20 KDR=1 UNENCRYPTED_SRTCP", Crypto{Tag: "2", Suite: "AES_CM_128_HMAC_SHA1_32", Key: "KEY", Lifetime: "2^20", Params: "KDR=1 UNENCRYPTED_SRTCP"}, ""},
		{"a=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:KEY;inline:KEY2|2^31", Crypto{Tag: "1", Suite: "AES_CM_128_HMAC_SHA1_80", Key: "KEY"}, "a=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:KEY"},
		{"a=crypto:1 AES_CM_128_HMAC_SHA1_80", Crypto{Tag: "1", Suite: "AES_CM_128_HMAC_SHA1_80"}, ""},
		{"a=crypto:1 AES_CM_128_HMAC_SHA1_80 KDR=1", Crypto{Tag: "1", Suite: "AES_CM_128_HMAC_SHA1_80", Params: "KDR=1"}, ""},
		{"a=crypto:1  AES_CM_128_HMAC_SHA1_80  inline:KEY ", Crypto{Tag: "1", Suite: "AES_CM_128_HMAC_SHA1_80", Key: "KEY"}, "a=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:KEY"},
	} {
		got, ok := ParseCrypto(tc.line)
		require.True(t, ok, tc.line)
		assert.Equal(t, tc.want, got, tc.line)
		if tc.rendered == "" {
			tc.rendered = tc.line
		}
		assert.Equal(t, tc.rendered, got.String(), tc.line)
	}
	for _, line := range []string{"a=crypto:1", "a=crypto:", "a=rtcp-mux", "crypto:1 AES_CM_128_HMAC_SHA1_80 inline:KEY"} {
		_, ok := ParseCrypto(line)
		assert.False(t, ok, line)
	}
}

func TestCryptos(t *testing.T) {
	body := []byte("v=0\r\na=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:S\r\nm=video 2 RTP/SAVP 97\r\na=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:V\r\n" +
		"m=audio 1 RTP/SAVP 0\r\na=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:A1\r\na=crypto:2 AES_CM_128_HMAC_SHA1_32 inline:A2 \r\n")
	got := Cryptos(body)
	require.Len(t, got, 3, "the session's and the audio section's, not the video's")
	assert.Equal(t, []string{"S", "A1", "A2"}, []string{got[0].Key, got[1].Key, got[2].Key})

	_, sections := Split(body)
	audio, _ := Audio(sections)
	assert.Len(t, audio.Cryptos(), 2)
	audio.EditCryptos(func(c *Crypto) { c.Key = "" })
	assert.Equal(t, []string{"a=crypto:1 AES_CM_128_HMAC_SHA1_80", "a=crypto:2 AES_CM_128_HMAC_SHA1_32"}, audio.Attrs)

	t.Run("EditCryptos on a body reaches every line", func(t *testing.T) {
		in := []byte("v=0\na=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:S|2^31\nm=video 2 RTP/SAVP 97\na=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:V|2^31\n" +
			"m=audio 0 RTP/SAVP 0\na=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:A|2^31|1:4\n")
		out := EditCryptos(in, func(c *Crypto) { c.Lifetime = "" })
		assert.Equal(t, "v=0\r\na=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:S\r\nm=video 2 RTP/SAVP 97\r\na=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:V\r\n"+
			"m=audio 0 RTP/SAVP 0\r\na=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:A|1:4\r\n", string(out))
	})
}

func TestSuites(t *testing.T) {
	for name, s := range Suites {
		if s.Profile == 0 {
			continue
		}
		k, err := s.Profile.KeyLen()
		require.NoError(t, err, name)
		salt, err := s.Profile.SaltLen()
		require.NoError(t, err, name)
		assert.Equal(t, Suite{k, salt, s.Profile}, s, name)
	}
	assert.Equal(t, Suites["AES_256_CM_HMAC_SHA1_80"].Profile, Suites["AES_CM_256_HMAC_SHA1_80"].Profile, "both spellings")
	assert.Equal(t, srtp.ProtectionProfile(0), Suites["F8_128_HMAC_SHA1_80"].Profile)
	assert.Equal(t, 30, Suites["F8_128_HMAC_SHA1_80"].KeyLen+Suites["F8_128_HMAC_SHA1_80"].SaltLen)
}
