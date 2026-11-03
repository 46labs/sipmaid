package stirshaken

import (
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"errors"
	"fmt"
	"slices"
)

// OIDTNAuthList is id-pe-TNAuthList, the TN Authorization List
// extension (RFC 8226 §9).
var OIDTNAuthList = asn1.ObjectIdentifier{1, 3, 6, 1, 5, 5, 7, 1, 26}

// SPC is the service provider code of cert's TNAuthList under the SHAKEN
// profile (ATIS-1000080 §6.4.1.2): exactly one entry, an SPC ([0]) of
// upper-case letters and digits, no TN or range.
func SPC(cert *x509.Certificate) (string, error) {
	entries, err := tnAuthEntries(cert)
	if err != nil {
		return "", err
	}
	if len(entries) != 1 {
		return "", fmt.Errorf("TNAuthList has %d entries, SHAKEN allows one SPC (ATIS-1000080 §6.4.1.2)", len(entries))
	}
	e := entries[0]
	if e.Class != asn1.ClassContextSpecific || e.Tag != 0 {
		return "", errors.New("TNAuthList entry is not an SPC; SHAKEN allows no TN or range (ATIS-1000080 §6.4.1.2)")
	}
	// The module tags explicitly; the IA5String's own bytes are taken
	// as they are under implicit tagging.
	spc := string(e.Bytes)
	if e.IsCompound {
		if rest, err := asn1.UnmarshalWithParams(e.Bytes, &spc, "ia5"); err != nil {
			return "", fmt.Errorf("TNAuthList SPC: malformed: %w", err)
		} else if len(rest) > 0 {
			return "", errors.New("TNAuthList SPC: malformed: trailing data")
		}
	}
	if spc == "" {
		return "", errors.New("TNAuthList SPC is empty")
	}
	for _, c := range spc {
		if (c < 'A' || c > 'Z') && (c < '0' || c > '9') {
			return "", fmt.Errorf("TNAuthList SPC %q is not upper-case letters and digits (ATIS-1000080 §6.4.1.2)", spc)
		}
	}
	return spc, nil
}

// withTNAuthListHandled is cert with a TNAuthList of SPCs only left out of
// its unhandled critical extensions: crypto/x509 would otherwise refuse a
// chain that marks it critical. A list naming TNs or ranges asserts number
// authority sipmaid does not evaluate, so it stays unhandled, as does a
// malformed list and any other unknown critical extension.
func withTNAuthListHandled(cert *x509.Certificate) *x509.Certificate {
	if !slices.ContainsFunc(cert.UnhandledCriticalExtensions, OIDTNAuthList.Equal) || !tnAuthListSPCsOnly(cert) {
		return cert
	}
	c := *cert
	c.UnhandledCriticalExtensions = slices.DeleteFunc(slices.Clone(cert.UnhandledCriticalExtensions), OIDTNAuthList.Equal)
	return &c
}

// tnAuthListSPCsOnly reports whether cert's TNAuthList parses under RFC
// 8226 §9 with every entry an SPC [0].
func tnAuthListSPCsOnly(cert *x509.Certificate) bool {
	entries, err := tnAuthEntries(cert)
	return err == nil && len(entries) > 0 && !slices.ContainsFunc(entries, func(e asn1.RawValue) bool {
		return e.Class != asn1.ClassContextSpecific || e.Tag != 0
	})
}

// tnAuthEntries are the entries of cert's TNAuthList (RFC 8226 §9).
func tnAuthEntries(cert *x509.Certificate) ([]asn1.RawValue, error) {
	i := slices.IndexFunc(cert.Extensions, func(e pkix.Extension) bool { return e.Id.Equal(OIDTNAuthList) })
	if i < 0 {
		return nil, errors.New("cert has no TNAuthList (RFC 8226 §9)")
	}
	var entries []asn1.RawValue
	if rest, err := asn1.Unmarshal(cert.Extensions[i].Value, &entries); err != nil {
		return nil, fmt.Errorf("TNAuthList: malformed: %w", err)
	} else if len(rest) > 0 {
		return nil, errors.New("TNAuthList: malformed: trailing data")
	}
	return entries, nil
}

// TNAuthListExtension is a TNAuthList naming one SPC, for issuing a SHAKEN
// cert.
func TNAuthListExtension(spc string) pkix.Extension {
	inner, _ := asn1.MarshalWithParams(spc, "ia5")
	value, _ := asn1.Marshal([]asn1.RawValue{{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: inner}})
	return pkix.Extension{Id: OIDTNAuthList, Value: value}
}
