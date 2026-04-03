package setup

import (
	"context"
	"encoding/json"

	"github.com/sipmaid/sipmaid/pkg/variables"
)

// Func is the interface for setup/teardown logic that provisions external
// resources (e.g. SIP trunks) and returns variables for use during test
// execution.
type Func interface {
	// Setup provisions resources using the given params and returns variables
	// that can be referenced in the test scenario.
	Setup(ctx context.Context, params json.RawMessage) (*variables.Variables, error)

	// Teardown cleans up any resources created during Setup.
	Teardown(ctx context.Context) error
}

// Registry maps names to Func implementations.
type Registry struct {
	funcs map[string]Func
}

// NewRegistry creates a new empty Registry.
func NewRegistry() *Registry {
	return &Registry{
		funcs: make(map[string]Func),
	}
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
