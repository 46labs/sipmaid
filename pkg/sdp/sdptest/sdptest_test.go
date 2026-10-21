package sdptest

import "testing"

func TestBodies(t *testing.T) {
	seen := map[string]bool{}
	for _, b := range Bodies {
		if b.Name == "" || b.SDP == "" || b.Doc == "" {
			t.Errorf("body %+v has an empty field", b)
		}
		if seen[b.Name] {
			t.Errorf("duplicate body name %q", b.Name)
		}
		seen[b.Name] = true
	}
	if got := len(Names()); got != len(Bodies) {
		t.Errorf("Names has %d entries, want %d", got, len(Bodies))
	}
}

func TestGetUnknownPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("Get of an unknown name did not panic")
		}
	}()
	Get("no-such-body")
}
