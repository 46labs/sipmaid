// Package sipmaid provides the public API for embedding sipmaid in external
// Go projects. Register custom setup/teardown functions, then call Run to
// execute test scenarios.
package sipmaid

import (
	"github.com/sipmaid/sipmaid/pkg/setup"
)

var registry = setup.NewRegistry()

// RegisterSetup registers a setup/teardown function by name. Call this before
// Run(). Test scenarios reference functions by name via the @setup.run
// annotation.
func RegisterSetup(name string, fn setup.Func) {
	registry.Register(name, fn)
}

// GetRegistry returns the global setup registry. Use this when you need to
// inspect or pass the registry directly.
func GetRegistry() *setup.Registry {
	return registry
}
