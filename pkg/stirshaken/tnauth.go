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
	spcs, others, err := tnAuthSPCs(cert)
	if err != nil {
		return "", err
	}
	if others > 0 {
		return "", errors.New("TNAuthList entry is not an SPC; SHAKEN allows no TN or range (ATIS-1000080 §6.4.1.2)")
	}
	if len(spcs) != 1 {
		return "", fmt.Errorf("TNAuthList has %d entries, SHAKEN allows one SPC (ATIS-1000080 §6.4.1.2)", len(spcs))
	}
	spc := spcs[0]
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

// tnAuthSPCs are the SPCs of cert's TNAuthList and how many TN or range
// entries it has besides (RFC 8226 §9); an error when it is missing,
// malformed or empty.
func tnAuthSPCs(cert *x509.Certificate) (spcs []string, others int, err error) {
	entries, err := tnAuthEntries(cert)
	if err != nil {
		return nil, 0, err
	}
	if len(entries) == 0 {
		return nil, 0, errors.New("TNAuthList is empty (RFC 8226 §9)")
	}
	for _, e := range entries {
		if e.Class != asn1.ClassContextSpecific || e.Tag != 0 {
			others++
			continue
		}
		// The module tags explicitly; the IA5String's own bytes are taken
		// as they are under implicit tagging.
		spc := string(e.Bytes)
		if e.IsCompound {
			if rest, err := asn1.UnmarshalWithParams(e.Bytes, &spc, "ia5"); err != nil {
				return nil, 0, fmt.Errorf("TNAuthList SPC: malformed: %w", err)
			} else if len(rest) > 0 {
				return nil, 0, errors.New("TNAuthList SPC: malformed: trailing data")
			}
		}
		spcs = append(spcs, spc)
	}
	return spcs, others, nil
}

// checkTNAuthChain keeps the leaf's SPCs within the TNAuthList of each CA
// on the verified path that carries one (RFC 8226 §9).
func checkTNAuthChain(path []*x509.Certificate) error {
	for _, ca := range path[1:] {
		if !slices.ContainsFunc(ca.Extensions, func(e pkix.Extension) bool { return e.Id.Equal(OIDTNAuthList) }) {
			continue
		}
		allowed, _, err := tnAuthSPCs(ca)
		if err != nil {
			return fmt.Errorf("CA %q: %w", ca.Subject.CommonName, err)
		}
		leaf, others, err := tnAuthSPCs(path[0])
		if err == nil && others > 0 {
			err = errors.New("the leaf's TN or range entries are not evaluated")
		}
		if err != nil {
			return fmt.Errorf("CA %q has a TNAuthList: %w", ca.Subject.CommonName, err)
		}
		for _, spc := range leaf {
			if !slices.Contains(allowed, spc) {
				return fmt.Errorf("SPC %q is outside CA %q's TNAuthList %v (RFC 8226 §9)", spc, ca.Subject.CommonName, allowed)
			}
		}
	}
	return nil
}

// withTNAuthListHandled is cert with a TNAuthList of SPCs only left out of
// its unhandled critical extensions: crypto/x509 would otherwise refuse a
// chain that marks it critical. checkTNAuthChain then applies it. A list
// naming TNs or ranges, a malformed list, and any other unknown critical
// extension stay unhandled.
func withTNAuthListHandled(cert *x509.Certificate) *x509.Certificate {
	if !slices.ContainsFunc(cert.UnhandledCriticalExtensions, OIDTNAuthList.Equal) {
		return cert
	}
	if _, others, err := tnAuthSPCs(cert); err != nil || others > 0 {
		return cert
	}
	c := *cert
	c.UnhandledCriticalExtensions = slices.DeleteFunc(slices.Clone(cert.UnhandledCriticalExtensions), OIDTNAuthList.Equal)
	return &c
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
