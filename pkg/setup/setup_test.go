package setup

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/sipmaid/sipmaid/pkg/variables"
)

type mockSetup struct {
	setupCalled    bool
	teardownCalled bool
	params         json.RawMessage
}

func (m *mockSetup) Setup(ctx context.Context, params json.RawMessage) (*variables.Variables, error) {
	m.setupCalled = true
	m.params = params
	vars := variables.New()
	vars.Set("trunk_id", "42")
	return vars, nil
}

func (m *mockSetup) Teardown(ctx context.Context) error {
	m.teardownCalled = true
	return nil
}

func TestRegistryRegisterAndGet(t *testing.T) {
	reg := NewRegistry()
	mock := &mockSetup{}
	reg.Register("telnyx", mock)

	got, ok := reg.Get("telnyx")
	if !ok {
		t.Fatal("Get returned false for registered func")
	}
	if got != mock {
		t.Error("Get returned different instance")
	}

	_, ok = reg.Get("nonexistent")
	if ok {
		t.Error("Get returned true for unregistered func")
	}
}

func TestRegistrySetupReturnsVariables(t *testing.T) {
	reg := NewRegistry()
	mock := &mockSetup{}
	reg.Register("telnyx", mock)

	fn, _ := reg.Get("telnyx")
	params := json.RawMessage(`{"api_key": "secret"}`)
	vars, err := fn.Setup(context.Background(), params)
	if err != nil {
		t.Fatalf("Setup error: %v", err)
	}
	if !mock.setupCalled {
		t.Error("Setup was not called")
	}
	if string(mock.params) != `{"api_key": "secret"}` {
		t.Errorf("params = %s", mock.params)
	}
	if vars.Get("trunk_id") != "42" {
		t.Errorf("trunk_id = %q", vars.Get("trunk_id"))
	}
}

func TestRegistryTeardown(t *testing.T) {
	reg := NewRegistry()
	mock := &mockSetup{}
	reg.Register("telnyx", mock)

	fn, _ := reg.Get("telnyx")
	err := fn.Teardown(context.Background())
	if err != nil {
		t.Fatalf("Teardown error: %v", err)
	}
	if !mock.teardownCalled {
		t.Error("Teardown was not called")
	}
}
