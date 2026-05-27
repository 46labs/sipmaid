package dialog

import (
	"sort"
	"strings"
)

type Manager struct {
	active  string
	dialogs map[string]*State

	// Fork-group routing state, keyed by parent dialog name. Scoped to
	// one fork group per parent name at a time (cleared by
	// ResetForkGroup on a fresh initial INVITE). Caller-synchronized like
	// the rest of Manager (no internal mutex).
	//
	// primaryTag holds the first To-tag observed for a parent; that tag
	// is adopted by the parent State itself (branch-zero). Additional
	// distinct tags fork into parent#tag branch States.
	primaryTag map[string]string
	// labelToTag binds a scenario @branch label to an actual SIP tag,
	// per parent. Bound on first author reference, resolved thereafter.
	labelToTag map[string]map[string]string
	// branchOrder records branch keys (parent#tag) in creation order so
	// Branches() is deterministic.
	branchOrder map[string][]string
}

func NewManager() *Manager {
	return &Manager{
		dialogs:     make(map[string]*State),
		primaryTag:  make(map[string]string),
		labelToTag:  make(map[string]map[string]string),
		branchOrder: make(map[string][]string),
	}
}

// branchKey composes the dialogs-map key for a forked branch State.
func branchKey(parent, tag string) string {
	return parent + "#" + tag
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

// Names returns the visible dialog names. Forked branch States
// (ForkParent != "") are excluded so a fork group surfaces as ONE
// dialog name; the answered branch is visible via the promoted parent.
func (m *Manager) Names() []string {
	names := make([]string, 0, len(m.dialogs))
	for name, state := range m.dialogs {
		if state.ForkParent != "" {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Transitions returns a map of dialog name to a human-readable transition
// string (e.g., "init -> dialing -> answered -> terminated"). Forked
// branch States are excluded (see Names).
func (m *Manager) Transitions() map[string]string {
	result := make(map[string]string, len(m.dialogs))
	for name, state := range m.dialogs {
		if state.ForkParent != "" {
			continue
		}
		history := state.History()
		phases := make([]string, len(history))
		for i, p := range history {
			phases[i] = string(p)
		}
		result[name] = strings.Join(phases, " -> ")
	}
	return result
}

// EnsureBranch returns the dialog State that owns the given SIP tag
// within parent's fork group. The first distinct tag (and any untagged
// message) is adopted by the parent State itself (branch-zero); each
// additional distinct tag forks a parent#tag branch State inheriting the
// parent's Call-ID and CSeq. Returns nil if the parent is unknown.
//
// Keying on a primaryTag set at first tagged response (rather than the
// parent's RemoteTag, which is only set on 2xx) is what prevents early
// 18x branches from collapsing onto the parent before any answer.
func (m *Manager) EnsureBranch(parent, tag string) *State {
	p := m.dialogs[parent]
	if p == nil {
		return nil
	}
	if tag == "" {
		return p
	}
	if m.primaryTag[parent] == "" {
		m.primaryTag[parent] = tag
		return p
	}
	if tag == m.primaryTag[parent] {
		return p
	}
	key := branchKey(parent, tag)
	if b, ok := m.dialogs[key]; ok {
		return b
	}
	b := NewState(key)
	b.ForkParent = parent
	b.BranchTag = tag
	b.CallID = p.CallID
	b.CSeq = p.CSeq
	m.dialogs[key] = b
	m.branchOrder[parent] = append(m.branchOrder[parent], key)
	return b
}

// BindBranchLabel binds a scenario @branch label to a SIP tag within
// parent's fork group. Idempotent; a later bind to a different tag
// overwrites (callers enforce equality where required).
func (m *Manager) BindBranchLabel(parent, label, tag string) {
	if m.labelToTag[parent] == nil {
		m.labelToTag[parent] = make(map[string]string)
	}
	m.labelToTag[parent][label] = tag
}

// BranchTagForLabel resolves a label to its bound tag within parent's
// fork group. ok is false when the label is unbound.
func (m *Manager) BranchTagForLabel(parent, label string) (tag string, ok bool) {
	byLabel := m.labelToTag[parent]
	if byLabel == nil {
		return "", false
	}
	tag, ok = byLabel[label]
	return tag, ok
}

// Branches returns the forked branch States under parent in creation
// order. The parent-adopted branch-zero is NOT included (it is the
// parent State itself). Empty for non-forked or unknown parents.
func (m *Manager) Branches(parent string) []*State {
	keys := m.branchOrder[parent]
	out := make([]*State, 0, len(keys))
	for _, k := range keys {
		if s, ok := m.dialogs[k]; ok {
			out = append(out, s)
		}
	}
	return out
}

// Promote rebinds the parent name to the branch State owning tag, so
// Get/Set/Active on the parent name resolve to the answered branch for
// subsequent in-dialog requests. No-op when tag is the parent-adopted
// branch-zero (the parent already IS that State) or unknown.
func (m *Manager) Promote(parent, tag string) {
	if b, ok := m.dialogs[branchKey(parent, tag)]; ok {
		m.dialogs[parent] = b
	}
}

// ResetForkGroup clears all fork-group routing state for parent and
// drops its sibling branch States. Called on a fresh initial INVITE on
// the parent name (see the cluster plan lifecycle). Idempotent; a no-op
// when no fork group exists.
func (m *Manager) ResetForkGroup(parent string) {
	for _, k := range m.branchOrder[parent] {
		delete(m.dialogs, k)
	}
	delete(m.branchOrder, parent)
	delete(m.primaryTag, parent)
	delete(m.labelToTag, parent)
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
