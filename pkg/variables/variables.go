package variables

import (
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

// Resolve replaces {key} patterns in the input string with their values.
// Unknown keys are left as-is (e.g. "{unknown}" stays "{unknown}"), and so
// is the msg. namespace, which an assertion resolves against its message.
func (v *Variables) Resolve(input string) string {
	v.mu.RLock()
	defer v.mu.RUnlock()

	result := input
	for key, val := range v.data {
		if !strings.HasPrefix(key, "msg.") {
			result = strings.ReplaceAll(result, "{"+key+"}", val)
		}
	}
	return result
}

// Merge copies all key-value pairs from other into v. Existing keys in v are
// overwritten when they also exist in other.
func (v *Variables) Merge(other *Variables) {
	other.mu.RLock()
	snapshot := make(map[string]string, len(other.data))
	for k, val := range other.data {
		snapshot[k] = val
	}
	other.mu.RUnlock()

	v.mu.Lock()
	defer v.mu.Unlock()
	for k, val := range snapshot {
		v.data[k] = val
	}
}

// All returns a copy of all stored key-value pairs.
func (v *Variables) All() map[string]string {
	v.mu.RLock()
	defer v.mu.RUnlock()

	cp := make(map[string]string, len(v.data))
	for k, val := range v.data {
		cp[k] = val
	}
	return cp
}
