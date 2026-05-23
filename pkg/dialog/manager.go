package dialog

import (
	"sort"
	"strings"
)

type Manager struct {
	active  string
	dialogs map[string]*State
}

func NewManager() *Manager {
	return &Manager{
		dialogs: make(map[string]*State),
	}
}

func (m *Manager) Set(name string) {
	if _, ok := m.dialogs[name]; !ok {
		m.dialogs[name] = NewState(name)
	}
	m.active = name
}

func (m *Manager) Active() *State {
	if m.active == "" {
		return nil
	}
	return m.dialogs[m.active]
}

func (m *Manager) ActiveName() string {
	return m.active
}

func (m *Manager) Get(name string) *State {
	return m.dialogs[name]
}

func (m *Manager) Names() []string {
	names := make([]string, 0, len(m.dialogs))
	for name := range m.dialogs {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Transitions returns a map of dialog name to a human-readable transition
// string (e.g., "init -> dialing -> answered -> terminated").
func (m *Manager) Transitions() map[string]string {
	result := make(map[string]string, len(m.dialogs))
	for name, state := range m.dialogs {
		history := state.History()
		phases := make([]string, len(history))
		for i, p := range history {
			phases[i] = string(p)
		}
		result[name] = strings.Join(phases, " -> ")
	}
	return result
}

// Track updates dialog state fields on the active dialog. Empty/nil values
// are skipped so callers can update only the fields they have.
func (m *Manager) Track(callID, localTag, remoteTag, remoteURI string, routeSet []string) {
	s := m.Active()
	if s == nil {
		return
	}
	if callID != "" {
		s.CallID = callID
	}
	if localTag != "" {
		s.LocalTag = localTag
	}
	if remoteTag != "" {
		s.RemoteTag = remoteTag
	}
	if remoteURI != "" {
		s.RemoteURI = remoteURI
	}
	if len(routeSet) > 0 {
		s.RouteSet = routeSet
	}
}

func (m *Manager) Resolve(ref string) string {
	parts := strings.SplitN(ref, ".", 3)
	if len(parts) != 3 || parts[0] != "dialog" {
		return ""
	}

	name := parts[1]
	field := parts[2]

	s, ok := m.dialogs[name]
	if !ok {
		return ""
	}

	switch field {
	case "call_id":
		return s.CallID
	case "local_tag":
		return s.LocalTag
	case "remote_tag":
		return s.RemoteTag
	case "remote_uri":
		return s.RemoteURI
	case "established":
		if s.Established {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}
