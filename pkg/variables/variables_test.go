package variables

import (
	"sync"
	"testing"
)

func TestResolve(t *testing.T) {
	vars := New()
	vars.Set("trunk_id", "123")
	vars.Set("UAC.local_ip", "10.0.0.1")

	tests := []struct{ input, expected string }{
		{"no vars here", "no vars here"},
		{"trunk {trunk_id}", "trunk 123"},
		{"ip={UAC.local_ip}", "ip=10.0.0.1"},
		{"{trunk_id} and {UAC.local_ip}", "123 and 10.0.0.1"},
		{"{unknown}", "{unknown}"},
	}
	for _, tt := range tests {
		got := vars.Resolve(tt.input)
		if got != tt.expected {
			t.Errorf("Resolve(%q) = %q, want %q", tt.input, got, tt.expected)
		}
	}
}

func TestMerge(t *testing.T) {
	a := New()
	a.Set("x", "1")
	b := New()
	b.Set("y", "2")
	b.Set("x", "overwritten")
	a.Merge(b)
	if a.Get("x") != "overwritten" {
		t.Errorf("x=%q", a.Get("x"))
	}
	if a.Get("y") != "2" {
		t.Errorf("y=%q", a.Get("y"))
	}
}

func TestGetMissing(t *testing.T) {
	vars := New()
	if got := vars.Get("missing"); got != "" {
		t.Errorf("Get(missing) = %q, want empty", got)
	}
}

func TestAll(t *testing.T) {
	vars := New()
	vars.Set("a", "1")
	vars.Set("b", "2")

	all := vars.All()
	if len(all) != 2 {
		t.Fatalf("All() returned %d entries, want 2", len(all))
	}
	if all["a"] != "1" || all["b"] != "2" {
		t.Errorf("All() = %v", all)
	}

	// Verify it's a copy by mutating and re-checking.
	all["a"] = "mutated"
	if vars.Get("a") != "1" {
		t.Error("All() did not return a copy")
	}
}

func TestConcurrentAccess(t *testing.T) {
	vars := New()
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			key := "key"
			vars.Set(key, "val")
			vars.Get(key)
			vars.Resolve("{key}")
			vars.All()
		}(i)
	}
	wg.Wait()
}

// TestResolveLeavesMsgNamespace: {msg.…} belongs to the assertion's message,
// so a variable of that name does not replace it.
func TestResolveLeavesMsgNamespace(t *testing.T) {
	v := New()
	v.Set("msg.Contact.host", "setup")
	v.Set("host", "h")
	if got := v.Resolve("{msg.Contact.host} {host}"); got != "{msg.Contact.host} h" {
		t.Errorf("Resolve = %q", got)
	}
}
