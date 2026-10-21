package variables

import (
	"maps"
	"regexp"
	"strings"
	"sync"
)

// Variables stores key-value string pairs with thread-safe access.
type Variables struct {
	mu   sync.RWMutex
	data map[string]string
}

// New creates a new empty Variables instance.
func New() *Variables {
	return &Variables{
		data: make(map[string]string),
	}
}

// Set stores a key-value pair.
func (v *Variables) Set(key, value string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.data[key] = value
}

// Get retrieves the value for a key, returning an empty string if not found.
func (v *Variables) Get(key string) string {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.data[key]
}

// ref matches a {name} the run substitutes. A regex quantifier such as {10}
// starts with a digit and is left alone.
var ref = regexp.MustCompile(`\{([A-Za-z_][^{}]*)\}`)

// Substitute replaces each {name} in s with the value lookup finds for name;
// a reference lookup does not resolve stays as written.
func Substitute(s string, lookup func(name string) (string, bool)) string {
	return ref.ReplaceAllStringFunc(s, func(m string) string {
		if val, ok := lookup(m[1 : len(m)-1]); ok {
			return val
		}
		return m
	})
}

// Resolve replaces {key} patterns in the input string with their values.
// Unknown keys and the msg. namespace (resolved per message) are left as-is.
func (v *Variables) Resolve(input string) string {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return Substitute(input, func(name string) (string, bool) {
		if strings.HasPrefix(name, "msg.") {
			return "", false
		}
		val, ok := v.data[name]
		return val, ok
	})
}

// Merge copies all key-value pairs from other into v. Existing keys in v are
// overwritten when they also exist in other.
func (v *Variables) Merge(other *Variables) {
	other.mu.RLock()
	snapshot := maps.Clone(other.data)
	other.mu.RUnlock()

	v.mu.Lock()
	defer v.mu.Unlock()
	maps.Copy(v.data, snapshot)
}

// All returns a copy of all stored key-value pairs.
func (v *Variables) All() map[string]string {
	v.mu.RLock()
	defer v.mu.RUnlock()

	return maps.Clone(v.data)
}
