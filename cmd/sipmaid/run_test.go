package main

import (
	"maps"
	"testing"
)

func TestParseVars(t *testing.T) {
	for _, tc := range []struct {
		name    string
		in      []string
		want    map[string]string
		wantErr bool
	}{
		{"one", []string{"uas=10.0.0.5"}, map[string]string{"uas": "10.0.0.5"}, false},
		{"repeated, last wins", []string{"a=1", "b=2", "a=3"}, map[string]string{"a": "3", "b": "2"}, false},
		{"= in the value", []string{"q=x=y"}, map[string]string{"q": "x=y"}, false},
		{"empty value", []string{"a="}, map[string]string{"a": ""}, false},
		{"no =", []string{"uas"}, nil, true},
		{"no key", []string{"=1"}, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseVars(tc.in)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if !tc.wantErr && !maps.Equal(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}
