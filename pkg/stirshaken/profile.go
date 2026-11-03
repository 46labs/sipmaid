package stirshaken

import (
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// SHAKENPolicyArc is the arc of the STI-PA's SHAKEN Certificate Policy;
// each CP version has its own OID under it (2.16.840.1.114569.1.1.4 for
// CP 1.4).
const SHAKENPolicyArc = "2.16.840.1.114569.1.1"

// oidKeyUsage is the Key Usage extension (RFC 5280 §4.2.1.3).
var oidKeyUsage = []int{2, 5, 29, 15}

// checkProfile checks a SHAKEN leaf against the ATIS-1000080 §6.4.1
// profile beyond its TNAuthList: Key Usage with digitalSignature, a CRL
// distribution point, one SHAKEN policy, and "SHAKEN <SPC>" in the CN.
func checkProfile(leaf *x509.Certificate, spc string) error {
	if leaf.KeyUsage != x509.KeyUsageDigitalSignature || !slices.ContainsFunc(leaf.Extensions, func(e pkix.Extension) bool {
		return e.Id.Equal(oidKeyUsage) && e.Critical
	}) {
		return errors.New("SHAKEN cert: Key Usage is not a critical digitalSignature alone (ATIS-1000080 §6.4.1)")
	}
	if len(leaf.CRLDistributionPoints) == 0 {
		return errors.New("SHAKEN cert: no CRL Distribution Points (ATIS-1000080 §6.4.1)")
	}
	if len(leaf.Policies) != 1 || !strings.HasPrefix(leaf.Policies[0].String(), SHAKENPolicyArc+".") {
		return fmt.Errorf("SHAKEN cert: Certificate Policies %v, want one SHAKEN policy under %s (ATIS-1000080 §6.4.1)", leaf.Policies, SHAKENPolicyArc)
	}
	if !namesSPC(leaf.Subject.CommonName, spc) {
		return fmt.Errorf("SHAKEN cert: CN %q does not name %q (ATIS-1000080 §6.4.1)", leaf.Subject.CommonName, "SHAKEN "+spc)
	}
	return nil
}

// namesSPC reports whether cn holds the words "SHAKEN" and spc in a row.
func namesSPC(cn, spc string) bool {
	words := strings.Fields(cn)
	for i := 1; i < len(words); i++ {
		if words[i-1] == "SHAKEN" && words[i] == spc {
			return true
		}
	}
	return false
}
