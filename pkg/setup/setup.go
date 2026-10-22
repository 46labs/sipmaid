package setup

import (
	"context"
	"encoding/json"

	"github.com/46labs/sipmaid/pkg/variables"
)

type SetupResult struct {
	Vars           *variables.Variables
	AsyncJobResult chan error
}

// Func is the interface for setup/teardown logic that provisions external
// resources (e.g. SIP trunks) and returns variables for use during test
// execution.
type Func interface {
	// Setup provisions resources using the given params and returns variables
	// that can be referenced in the test scenario.
	Setup(ctx context.Context, params json.RawMessage) (*SetupResult, error)

	// Teardown cleans up any resources created during Setup.
	Teardown(ctx context.Context) error
}

// FuncWithTeardownParams is an optional extension of Func that accepts
// parameters during teardown. Hooks that implement this interface will
// receive @teardown.params when available; otherwise the base Teardown()
// is called.
type FuncWithTeardownParams interface {
	Func
	TeardownWithParams(ctx context.Context, params json.RawMessage) error
}

// Check asserts state that earlier plan entries produced (a CDR, a report, a
// recording). It returns nil when the assertion holds.
type Check interface {
	Check(ctx context.Context, params json.RawMessage, vars *variables.Variables) error
}

// Registry maps names to Func implementations and, in a separate name
// space, to Checks.
type Registry struct {
	funcs  map[string]Func
	checks map[string]Check
}

// NewRegistry creates a new empty Registry.
func NewRegistry() *Registry {
	return &Registry{
		funcs:  make(map[string]Func),
		checks: make(map[string]Check),
	}
}

// RegisterCheck adds a Check under the given name.
func (r *Registry) RegisterCheck(name string, c Check) {
	r.checks[name] = c
}

// GetCheck retrieves a registered Check by name.
func (r *Registry) GetCheck(name string) (Check, bool) {
	c, ok := r.checks[name]
	return c, ok
}

// Register adds a Func under the given name.
func (r *Registry) Register(name string, fn Func) {
	r.funcs[name] = fn
}

// Get retrieves a registered Func by name. The second return value indicates
// whether the name was found.
func (r *Registry) Get(name string) (Func, bool) {
	fn, ok := r.funcs[name]
	return fn, ok
}
