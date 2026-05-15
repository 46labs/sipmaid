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
	default:
		return ""
	}
}
