package types

import "testing"

func TestQuoteDisplayName(t *testing.T) {
	tests := []struct {
		in, want string
		wantErr  bool
	}{
		{"Anonymous", "Anonymous", false},
		{`Alice "Support"`, `Alice \"Support\"`, false},
		{`back\slash`, `back\\slash`, false},
		{"tab\there", "tab\there", false},
		{"", "", false},
		{"line\r\nbreak", "", true},
		{"del\x7f", "", true},
	}
	for _, tt := range tests {
		got, err := QuoteDisplayName(tt.in)
		if (err != nil) != tt.wantErr || got != tt.want {
			t.Errorf("QuoteDisplayName(%q) = %q, %v; want %q, err=%v", tt.in, got, err, tt.want, tt.wantErr)
		}
	}
}
