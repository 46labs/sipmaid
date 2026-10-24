// Package sipmaid provides the public API for embedding sipmaid in external
// Go projects. Register custom setup/teardown functions, then call Run to
// execute test scenarios.
package sipmaid

import (
	"github.com/46labs/sipmaid/pkg/setup"
)

var registry = setup.NewRegistry()

// RegisterSetup registers a setup/teardown function by name. Call this before
// Run(). Test scenarios reference functions by name via the @setup.run
// annotation.
func RegisterSetup(name string, fn setup.Func) {
	registry.Register(name, fn)
}

// RegisterCheck registers a plan check by name. Call this before Run(). Plans
// reference checks by name via the @check annotation; a hook that shares
// state with a check registers one instance under both names.
func RegisterCheck(name string, c setup.Check) {
	registry.RegisterCheck(name, c)
}

// RegisterAction registers a mid-scenario action by name. Call this before
// Run(). Scenarios run it before a step via the @action annotation.
func RegisterAction(name string, a setup.Action) {
	registry.RegisterAction(name, a)
}

// GetRegistry returns the global setup registry. Use this when you need to
// inspect or pass the registry directly.
func GetRegistry() *setup.Registry {
	return registry
}
