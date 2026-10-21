package sdp

import (
	"strings"

	"github.com/pion/srtp/v3"
)

// Crypto is an a=crypto line (RFC 4568 §9.1): its tag, suite, first key
// parameter and the session parameters after it. A line with more than one
// key parameter keeps the first.
type Crypto struct {
	Tag, Suite string
	Key        string // base64 master key and salt, "" when the line has no key parameter
	Lifetime   string // "" or the key's lifetime, such as 2^31
	MKI        string // "" or the key's MKI as value:length
	Params     string // session parameters as written, space-separated, "" for none
}

// ParseCrypto reads an a=crypto line; false unless it has a tag and a suite.
func ParseCrypto(line string) (Crypto, bool) {
	rest, ok := strings.CutPrefix(line, "a=crypto:")
	f := strings.Fields(rest)
	if !ok || len(f) < 2 {
		return Crypto{}, false
	}
	c := Crypto{Tag: f[0], Suite: f[1]}
	params := f[2:]
	if len(params) > 0 {
		if inline, ok := strings.CutPrefix(params[0], "inline:"); ok {
			first, _, _ := strings.Cut(inline, ";")
			parts := strings.SplitN(first, "|", 3)
			c.Key = parts[0]
			for _, p := range parts[1:] {
				if strings.Contains(p, ":") {
					c.MKI = p
				} else {
					c.Lifetime = p
				}
			}
			params = params[1:]
		}
	}
	c.Params = strings.Join(params, " ")
	return c, true
}

// String renders the a=crypto line.
func (c Crypto) String() string {
	s := "a=crypto:" + c.Tag + " " + c.Suite
	if c.Key != "" {
		s += " inline:" + c.Key
		if c.Lifetime != "" {
			s += "|" + c.Lifetime
		}
		if c.MKI != "" {
			s += "|" + c.MKI
		}
	}
	if c.Params != "" {
		s += " " + c.Params
	}
	return s
}

// Cryptos are the a=crypto lines in force for the audio section, in order.
func Cryptos(body []byte) []Crypto {
	return cryptos(Scope(body))
}

// Cryptos are the section's a=crypto lines, in order.
func (s Section) Cryptos() []Crypto {
	return cryptos(s.Attrs)
}

func cryptos(lines []string) []Crypto {
	var out []Crypto
	for _, l := range lines {
		if c, ok := ParseCrypto(l); ok {
			out = append(out, c)
		}
	}
	return out
}

// EditCryptos rewrites each of the section's a=crypto lines through edit.
func (s *Section) EditCryptos(edit func(*Crypto)) {
	editCryptos(s.Attrs, edit)
}

// EditCryptos rewrites every a=crypto line of body through edit, at session
// level and in each section: what a key normalization has to reach, since
// diago reads them all.
func EditCryptos(body []byte, edit func(*Crypto)) []byte {
	session, sections := Split(body)
	editCryptos(session, edit)
	for i := range sections {
		editCryptos(sections[i].Attrs, edit)
	}
	return Join(session, sections)
}

func editCryptos(lines []string, edit func(*Crypto)) {
	for i, l := range lines {
		if c, ok := ParseCrypto(l); ok {
			edit(&c)
			lines[i] = c.String()
		}
	}
}

// Suite is an SDES crypto suite (RFC 4568 §6.2, RFC 6188, RFC 7714): the
// master key and salt lengths its inline key decodes to, and the protection
// profile that runs it, zero for one pion/srtp lacks.
type Suite struct {
	KeyLen, SaltLen int
	Profile         srtp.ProtectionProfile
}

// Suites are the SDES crypto suites by name. AES_CM_256_HMAC_SHA1_80 is
// diago's spelling of RFC 6188's AES_256_CM_HMAC_SHA1_80.
var Suites = map[string]Suite{
	"AES_CM_128_HMAC_SHA1_80": {16, 14, srtp.ProtectionProfileAes128CmHmacSha1_80},
	"AES_CM_128_HMAC_SHA1_32": {16, 14, srtp.ProtectionProfileAes128CmHmacSha1_32},
	"F8_128_HMAC_SHA1_80":     {16, 14, 0},
	"AES_192_CM_HMAC_SHA1_80": {24, 14, 0},
	"AES_192_CM_HMAC_SHA1_32": {24, 14, 0},
	"AES_256_CM_HMAC_SHA1_80": {32, 14, srtp.ProtectionProfileAes256CmHmacSha1_80},
	"AES_CM_256_HMAC_SHA1_80": {32, 14, srtp.ProtectionProfileAes256CmHmacSha1_80},
	"AES_256_CM_HMAC_SHA1_32": {32, 14, srtp.ProtectionProfileAes256CmHmacSha1_32},
	"AEAD_AES_128_GCM":        {16, 12, srtp.ProtectionProfileAeadAes128Gcm},
	"AEAD_AES_256_GCM":        {32, 12, srtp.ProtectionProfileAeadAes256Gcm},
}
