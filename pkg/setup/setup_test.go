package setup

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/46labs/sipmaid/pkg/variables"
	"github.com/stretchr/testify/require"
)

type mockSetup struct {
	setupCalled    bool
	teardownCalled bool
	params         json.RawMessage
	asyncJob       func() error
}

func handleAsyncJob(res error, asyncJobResult chan error) {
	if res != nil {
		asyncJobResult <- res
	} else {
		asyncJobResult <- nil
	}
}

func (m *mockSetup) Setup(ctx context.Context, params json.RawMessage) (*SetupResult, error) {
	m.setupCalled = true
	m.params = params
	vars := variables.New()
	vars.Set("trunk_id", "42")

	var asyncJobResult chan error
	if m.asyncJob != nil {
		asyncJobResult = make(chan error)
		go handleAsyncJob(m.asyncJob(), asyncJobResult)
	}

	return &SetupResult{Vars: vars, AsyncJobResult: asyncJobResult}, nil
}

func (m *mockSetup) Teardown(ctx context.Context) error {
	m.teardownCalled = true
	return nil
}

func TestSetupWithAsyncJob(t *testing.T) {
	reg := NewRegistry()

	// no async jobs
	mockNoAsync := &mockSetup{}
	NoAsyncSetup := "NoAsync"
	reg.Register(NoAsyncSetup, mockNoAsync)

	fnNoAsync, _ := reg.Get(NoAsyncSetup)
	NoAsyncRes, err := fnNoAsync.Setup(t.Context(), nil)
	require.NoError(t, err, "Setup error")
	require.True(t, mockNoAsync.setupCalled, "Setup was not called")
	require.Nil(t, NoAsyncRes.AsyncJobResult)

	// no async errors
	mockOk := &mockSetup{
		asyncJob: func() error { return nil },
	}
	okSetup := "ok"
	reg.Register(okSetup, mockOk)

	fnOk, _ := reg.Get(okSetup)
	okRes, err := fnOk.Setup(t.Context(), nil)
	require.NoError(t, err, "Setup error")
	require.True(t, mockOk.setupCalled, "Setup was not called")
	require.NotNil(t, okRes.AsyncJobResult)
	require.Nil(t, <-okRes.AsyncJobResult)

	// async error
	expectedErr := errors.New("expected async error")
	mockErr := &mockSetup{
		asyncJob: func() error { return expectedErr },
	}
	errSetup := "err"
	reg.Register(errSetup, mockErr)

	fnError, _ := reg.Get(errSetup)
	errRes, err := fnError.Setup(t.Context(), nil)
	require.NoError(t, err, "Setup error")
	require.True(t, mockOk.setupCalled, "Setup was not called")
	require.NotNil(t, errRes.AsyncJobResult)
	require.True(t, expectedErr.Error() == (<-errRes.AsyncJobResult).Error())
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
	res, err := fn.Setup(context.Background(), params)
	if err != nil {
		t.Fatalf("Setup error: %v", err)
	}
	if !mock.setupCalled {
		t.Error("Setup was not called")
	}
	if string(mock.params) != `{"api_key": "secret"}` {
		t.Errorf("params = %s", mock.params)
	}
	if res.Vars.Get("trunk_id") != "42" {
		t.Errorf("trunk_id = %q", res.Vars.Get("trunk_id"))
	}
}

type mockTeardownWithParams struct {
	teardownParams json.RawMessage
	baseCalled     bool
}

func (m *mockTeardownWithParams) Setup(ctx context.Context, params json.RawMessage) (*SetupResult, error) {
	return &SetupResult{Vars: variables.New()}, nil
}

func (m *mockTeardownWithParams) Teardown(ctx context.Context) error {
	m.baseCalled = true
	return nil
}

func (m *mockTeardownWithParams) TeardownWithParams(ctx context.Context, params json.RawMessage) error {
	m.teardownParams = params
	return nil
}

func TestFuncWithTeardownParams(t *testing.T) {
	mock := &mockTeardownWithParams{}
	// Verify it satisfies both interfaces.
	var _ Func = mock
	var _ FuncWithTeardownParams = mock

	err := mock.TeardownWithParams(context.Background(), json.RawMessage(`{"cleanup": true}`))
	if err != nil {
		t.Fatalf("TeardownWithParams error: %v", err)
	}
	if string(mock.teardownParams) != `{"cleanup": true}` {
		t.Errorf("params = %s", mock.teardownParams)
	}
	if mock.baseCalled {
		t.Error("base Teardown should not have been called")
	}
}

func TestFuncWithTeardownParamsFallsBackToBase(t *testing.T) {
	// A Func that does NOT implement FuncWithTeardownParams should use base Teardown.
	mock := &mockSetup{}
	var fn Func = mock
	_, isTDP := fn.(FuncWithTeardownParams)
	if isTDP {
		t.Error("mockSetup should not implement FuncWithTeardownParams")
	}
	err := fn.Teardown(context.Background())
	if err != nil {
		t.Fatalf("Teardown error: %v", err)
	}
	if !mock.teardownCalled {
		t.Error("base Teardown should have been called")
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

type nopAction struct{}

func (nopAction) Act(context.Context, json.RawMessage, *variables.Variables) error { return nil }

func TestRegistryActions(t *testing.T) {
	reg := NewRegistry()
	reg.RegisterAction("flip", nopAction{})
	if _, ok := reg.GetAction("flip"); !ok {
		t.Fatal("GetAction returned false for a registered action")
	}
	if _, ok := reg.GetAction("other"); ok {
		t.Error("GetAction returned true for an unregistered action")
	}
	if _, ok := reg.Get("flip"); ok {
		t.Error("an action is not a setup function")
	}
}
