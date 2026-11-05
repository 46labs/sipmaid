package main

import "testing"

func TestVersionString(t *testing.T) {
	defer func(v, c string) { version, commit = v, c }(version, commit)
	for _, tc := range []struct{ version, commit, want string }{
		{"1.2.3", "abc123", "1.2.3 (abc123)"},
		{"1.2.3", "", "1.2.3"},
	} {
		version, commit = tc.version, tc.commit
		if got := versionString(); got != tc.want {
			t.Errorf("versionString() = %q, want %q", got, tc.want)
		}
	}
}
