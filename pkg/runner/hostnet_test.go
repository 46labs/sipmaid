package runner

import "testing"

func TestParseUDPErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		header, values  string
		wantIn, wantRcv int
	}{
		{
			"normal snmp Udp lines",
			"Udp: InDatagrams NoPorts InErrors OutDatagrams RcvbufErrors SndbufErrors InCsumErrors IgnoredMulti",
			"Udp: 12345 6 7 8901 2 0 0 0",
			7, 2,
		},
		{"mismatched column counts", "Udp: InErrors RcvbufErrors", "Udp: 1", 0, 0},
		{"empty lines", "", "", 0, 0},
		{"target columns absent", "Udp: InDatagrams OutDatagrams", "Udp: 1 2", 0, 0},
		{"non-numeric value", "Udp: InErrors RcvbufErrors", "Udp: x 2", 0, 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			in, rcv := parseUDPErrors(tc.header, tc.values)
			if in != tc.wantIn || rcv != tc.wantRcv {
				t.Errorf("parseUDPErrors = (%d, %d), want (%d, %d)", in, rcv, tc.wantIn, tc.wantRcv)
			}
		})
	}
}
