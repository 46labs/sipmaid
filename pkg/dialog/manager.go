package dialog

import (
	"maps"
	"net/url"
	"slices"
	"strings"
	"sync"
)

// Manager owns the per-endpoint dialog set and fork-group routing state.
// All public methods are internally synchronized via mu so concurrent
// callers (the test/runner goroutine running SetDialog/Set, the response
// goroutine routing arrivals through EnsureBranch/Promote, and matcher
// paths reading the dialogs map) cannot data-race on the maps.
//
// Locking rules:
//   - Public methods lock mu (write or read; mu is a Mutex so reads also
//     take exclusive — the maps are small and read sites are not hot
//     enough to justify RWMutex).
//   - Public methods that need to call another method on the same Manager
//     delegate to *Locked helpers that assume mu is held; they NEVER
//     call back into public methods (would recurse and deadlock).
//   - No Manager method calls back into other packages while holding mu,
//     so there is no lock-ordering risk with the endpoint's own d.mu.
//     Outer callers may hold d.mu before calling Manager methods; the
//     order is always d.mu (outer) → Manager.mu (inner).
type Manager struct {
	mu      sync.Mutex
	active  string
	dialogs map[string]*State

	// Fork-group routing state, keyed by parent dialog name. Scoped to
	// one fork group per parent name at a time (cleared by
	// ResetForkGroup on a fresh initial INVITE).
	//
	// primaryTag holds the first To-tag observed for a parent; that tag
	// is adopted by the parent State itself (branch-zero). Additional
	// distinct tags fork into parent#tag branch States.
	primaryTag map[string]string
	// labelToTag binds a scenario @branch label to an actual SIP tag,
	// per parent. Bound on first author reference, resolved thereafter.
	labelToTag map[string]map[string]string
	// branchOrder records branch keys (parent#tag) in creation order so
	// branches() is deterministic.
	branchOrder map[string][]string
	// forkRootState pins the original parent State (live pointer) at the
	// moment its first tag was bound (primaryTag set). EnsureBranch
	// returns this for primary-tag adoption INSTEAD of dialogs[parent],
	// so a Promote that rebinds dialogs[parent] to a sibling cannot
	// misroute a late EnsureBranch(parent, primaryTag) to the wrong
	// State (Promote-orphan bug).
	forkRootState map[string]*State
	// forkRootSeed is an IMMUTABLE snapshot of the parent's identity
	// fields at first-tag binding. New sibling branches inherit from
	// this seed, NOT from the live forkRootState (which may have
	// progressed to Answering/Answered if branch-zero itself answered).
	// Inheriting from the live State would let a late new branch start
	// in a post-early-dialog phase and break its FSM.
	forkRootSeed map[string]forkRootSeed
}

// forkRootSeed snapshots a fork group's parent State at first-tag
// binding so late-arriving sibling branches inherit a stable
// early-dialog seed regardless of subsequent mutations on
// branch-zero (events, captureDialogState, Promote).
type forkRootSeed struct {
	callID         string
	cseq           uint32
	lastInviteCSeq uint32
	phase          Phase
	phaseHistory   []Phase
	role           Role
	peerName       string
	// The From the parent INVITE sent; in-dialog requests on every branch
	// reuse it.
	localFrom   FromIdentity
	remoteParty FromIdentity
	// Request-derived identity carried into sibling branches so a UAS
	// BYE/REFER originated from a promoted branch builds with the
	// correct dialog context. UAC-side forking leaves these empty
	// (parent has not yet captured anything on the response path);
	// each UAC branch gets its own identity from its own 2xx.
	remoteTag   string
	remoteURI   string
	routeSet    []string
	established bool
	// A forked branch inherits the parent's offer state: otherwise a
	// sibling's answer lands in OfferNone though the INVITE made it
	// OfferLocal.
	offer             OfferState
	inviteOACompleted bool
	// Same inheritance argument for the delayed-offer latch: a sibling
	// branch answering a delayed offer in its ACK needs to know the
	// parent INVITE carried no session description. Without it the
	// branch's ACK goes out bodyless and the offer is never answered.
	delayedOfferOut bool
}

func NewManager() *Manager {
	return &Manager{
		dialogs:       make(map[string]*State),
		primaryTag:    make(map[string]string),
		labelToTag:    make(map[string]map[string]string),
		branchOrder:   make(map[string][]string),
		forkRootState: make(map[string]*State),
		forkRootSeed:  make(map[string]forkRootSeed),
	}
}

// branchKey composes the dialogs-map key for a forked branch State.
func branchKey(parent, tag string) string {
	return parent + "#" + tag
}

func (m *Manager) Set(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.dialogs[name]; !ok {
		m.dialogs[name] = NewState(name)
	}
	m.active = name
}

func (m *Manager) Active() *State {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.activeLocked()
}

// activeLocked returns the active dialog State assuming m.mu is held.
func (m *Manager) activeLocked() *State {
	if m.active == "" {
		return nil
	}
	return m.dialogs[m.active]
}

func (m *Manager) ActiveName() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.active
}

func (m *Manager) Get(name string) *State {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.dialogs[name]
}

// ByMessage resolves the dialog State that owns a message carrying the given
// Call-ID and peer/local tags. It scans the dialog set rather than consulting a
// maintained index, so it can never go stale as State identity mutates in place
// through a dialog's lifecycle (tag minting, request/response capture,
// promotion). remoteTag is the peer's tag (the From-tag on an inbound request,
// the To-tag on an inbound response); localTag is our own tag when the message
// carries it (empty on an early or initial message).
//
// Matching: the Call-ID must match. A matching tag raises the score, but a
// mismatching tag does NOT exclude a candidate — so a new fork response (same
// Call-ID, a To-tag with no sibling State yet) still resolves to the fork-owning
// State by Call-ID alone, letting the demux defer branch selection to
// EnsureBranch. The most specific match (agreeing on the most tags) wins, so an
// established dialog is preferred over an early-dialog sibling sharing the
// Call-ID. The candidate set includes fork-root (branch-zero) States pinned in
// forkRootState after a Promote, which are no longer in the name-keyed map but
// still own late primary-tag messages.
//
// Inbound routing uses it for an in-dialog request whose Call-ID is not the
// active dialog's (endpoint inboundDialog).
func (m *Manager) ByMessage(callID, localTag, remoteTag string) (*State, bool) {
	if callID == "" {
		return nil, false
	}

	// Snapshot the candidate State pointers under m.mu (both the name-keyed
	// dialogs and pinned fork-root States, deduped), then read each identity
	// without holding m.mu to keep the map critical section short.
	m.mu.Lock()
	seen := make(map[*State]struct{}, len(m.dialogs)+len(m.forkRootState))
	states := make([]*State, 0, len(m.dialogs)+len(m.forkRootState))
	for _, s := range m.dialogs {
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			states = append(states, s)
		}
	}
	for _, s := range m.forkRootState {
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			states = append(states, s)
		}
	}
	m.mu.Unlock()

	var best *State
	bestScore := -1
	for _, s := range states {
		id := s.Identity()
		if id.CallID != callID {
			continue
		}
		score := 0
		if remoteTag != "" && id.RemoteTag == remoteTag {
			score += 2
		}
		if localTag != "" && id.LocalTag == localTag {
			score++
		}
		// Deterministic tiebreak on equal score: map iteration order is not
		// stable, so prefer the lexically-smallest dialog name. Ties only arise
		// for same-Call-ID states with no distinguishing tag yet.
		if score > bestScore || (score == bestScore && best != nil && s.Name < best.Name) {
			best, bestScore = s, score
		}
	}
	if best == nil {
		return nil, false
	}
	return best, true
}

// AllDialogs returns the visible dialog States, excluding forked
// branch States (ForkParent != ""). Cleanup gates each one: a
// consultative transfer can own several dialogs on one endpoint.
func (m *Manager) AllDialogs() []*State {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*State, 0, len(m.dialogs))
	for _, state := range m.dialogs {
		if state.ForkParent != "" {
			continue
		}
		out = append(out, state)
	}
	// Stable order by Name for deterministic iteration in tests.
	slices.SortFunc(out, func(a, b *State) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// LabeledBranch is a fork branch a scenario named with @branch.
type LabeledBranch struct {
	Parent, Label string
	State         *State
}

// LabeledBranches returns every branch bound to a @branch label, branch-zero
// included, by parent and label: two forked 2xx leave two live dialogs.
func (m *Manager) LabeledBranches() []LabeledBranch {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []LabeledBranch
	for _, parent := range slices.Sorted(maps.Keys(m.labelToTag)) {
		labels := m.labelToTag[parent]
		for _, label := range slices.Sorted(maps.Keys(labels)) {
			tag := labels[label]
			s := m.dialogs[branchKey(parent, tag)]
			if tag == m.primaryTag[parent] {
				s = m.forkRootState[parent]
			}
			if s != nil {
				out = append(out, LabeledBranch{Parent: parent, Label: label, State: s})
			}
		}
	}
	return out
}

// Names returns the visible dialog names. Forked branch States
// (ForkParent != "") are excluded so a fork group surfaces as ONE
// dialog name; the answered branch is visible via the promoted parent.
func (m *Manager) Names() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	names := make([]string, 0, len(m.dialogs))
	for name, state := range m.dialogs {
		if state.ForkParent != "" {
			continue
		}
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// Visible returns each dialog a scenario names, by name: a fork group once,
// under its parent's name, holding the answered branch once Promote ran.
func (m *Manager) Visible() map[string]*State {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]*State, len(m.dialogs))
	for name, state := range m.dialogs {
		if state.ForkParent == "" || state.ForkParent == name {
			out[name] = state
		}
	}
	return out
}

// Transitions returns a map of dialog name to a human-readable transition
// string (e.g., "init -> dialing -> answered -> terminated"). Forked
// branch States are excluded (see Names).
func (m *Manager) Transitions() map[string]string {
	m.mu.Lock()
	defer m.mu.Unlock()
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

// seedFrom snapshots p for the branches forked off it. Identity() takes
// p.identityMu (read); the lock order is Manager.mu, then State.identityMu.
func seedFrom(p *State) forkRootSeed {
	idp := p.Identity()
	return forkRootSeed{
		callID:            idp.CallID,
		cseq:              idp.CSeq,
		lastInviteCSeq:    idp.LastInviteCSeq,
		phase:             p.CurrentPhase(),
		phaseHistory:      p.History(),
		role:              p.CurrentRole(),
		peerName:          idp.PeerName,
		localFrom:         idp.LocalFrom,
		remoteParty:       idp.RemoteParty,
		remoteTag:         idp.RemoteTag,
		remoteURI:         idp.RemoteURI,
		routeSet:          idp.RouteSet,
		established:       idp.Established,
		offer:             p.OfferState(),
		inviteOACompleted: p.InviteOACompleted(),
		delayedOfferOut:   p.DelayedOfferOut(),
	}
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
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.ensureBranchLocked(parent, tag)
}

func (m *Manager) ensureBranchLocked(parent, tag string) *State {
	p := m.dialogs[parent]
	if p == nil {
		return nil
	}
	if tag == "" {
		return p
	}
	if m.primaryTag[parent] == "" {
		m.primaryTag[parent] = tag
		// Pin the fork-root live pointer + immutable seed snapshot.
		// The live pointer is used for primary-tag adoption lookups so
		// they keep routing to branch-zero post-Promote. The seed is
		// used for sibling inheritance so a late new branch inherits
		// the EARLY-DIALOG phase regardless of how branch-zero has
		// since progressed.
		//
		// Identity() takes p.identityMu (read) — race-safe against a
		// concurrent CaptureFromResponse on the same parent. Lock
		// order is Manager.mu (held) → State.identityMu.
		m.forkRootState[parent] = p
		m.forkRootSeed[parent] = seedFrom(p)
		return p
	}
	if tag == m.primaryTag[parent] {
		// Primary-tag adoption: route to the live branch-zero pointer.
		// Pre-Promote this equals dialogs[parent]; post-Promote it stays
		// anchored on branch-zero while dialogs[parent] points at the
		// answered sibling.
		if root := m.forkRootState[parent]; root != nil {
			return root
		}
		return p
	}
	key := branchKey(parent, tag)
	if b, ok := m.dialogs[key]; ok {
		return b
	}
	// Inheritance from the immutable seed, NOT the live forkRootState
	// (which may have progressed to Answering/Answered if branch-zero
	// itself answered and got captureDialogState). Falls back to a
	// live snapshot if no seed exists (shouldn't happen given primary
	// binding always sets it, but defensive).
	seed, ok := m.forkRootSeed[parent]
	if !ok {
		seed = seedFrom(p)
	}
	b := NewState(key)
	b.ForkParent = parent
	b.BranchTag = tag
	b.callID = seed.callID
	b.cseq = seed.cseq
	// LastInviteCSeq is what ACK construction reuses to mirror the
	// INVITE's CSeq number — must inherit so a forked ACK keys
	// correctly against the published ack-routing entry.
	b.lastInviteCSeq = seed.lastInviteCSeq
	// Seed the branch from the FORK ROOT'S early-dialog phase (frozen
	// at first-tag binding), NOT from a live State. Without this, a
	// freshly-created sibling could start in Answering/Answered if
	// branch-zero itself answered, and its own FSM events would be
	// swallowed (e.g. EventAnswerSent is invalid from Answered).
	b.phase = seed.phase
	// Deep-copy the seed's phase history so multiple late siblings
	// (and the seed itself) do not share an underlying array. With
	// History() returning a len==cap slice the first append on any
	// holder would naturally reallocate, but copying defensively keeps
	// the invariant explicit and robust against future History()
	// implementation changes.
	b.phaseHistory = append([]Phase(nil), seed.phaseHistory...)
	b.role = seed.role
	// Carry forward parent identity that downstream code (e.g. runner
	// cleanup BYE) reads off the active dialog after a Promote.
	b.peerName = seed.peerName
	b.localFrom = seed.localFrom
	b.remoteParty = seed.remoteParty
	// Carry forward request-derived identity captured by the parent at
	// inbound INVITE receipt (UAS side); empty on UAC-side forking
	// where each branch gets its own identity from its 2xx. A UAS BYE/
	// REFER originated from a promoted branch needs these to build the
	// in-dialog request correctly.
	b.remoteTag = seed.remoteTag
	b.remoteURI = seed.remoteURI
	if len(seed.routeSet) > 0 {
		b.routeSet = append([]string(nil), seed.routeSet...)
	}
	b.established = seed.established
	// The parent's offer state, so a forked response on this branch sees
	// OfferLocal when the INVITE carried an offer.
	b.SetOfferState(seed.offer)
	b.SetInviteOACompleted(seed.inviteOACompleted)
	b.SetDelayedOfferOut(seed.delayedOfferOut)
	m.dialogs[key] = b
	m.branchOrder[parent] = append(m.branchOrder[parent], key)
	return b
}

// BindBranchLabel binds a scenario @branch label to a SIP tag within
// parent's fork group. Idempotent; a later bind to a different tag
// overwrites (callers enforce equality where required).
func (m *Manager) BindBranchLabel(parent, label, tag string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.bindBranchLabelLocked(parent, label, tag)
}

func (m *Manager) bindBranchLabelLocked(parent, label, tag string) {
	if m.labelToTag[parent] == nil {
		m.labelToTag[parent] = make(map[string]string)
	}
	m.labelToTag[parent][label] = tag
}

// BranchTagForLabel resolves a label to its bound tag within parent's
// fork group. ok is false when the label is unbound.
func (m *Manager) BranchTagForLabel(parent, label string) (tag string, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.branchTagForLabelLocked(parent, label)
}

func (m *Manager) branchTagForLabelLocked(parent, label string) (tag string, ok bool) {
	byLabel := m.labelToTag[parent]
	if byLabel == nil {
		return "", false
	}
	tag, ok = byLabel[label]
	return tag, ok
}

// branches returns the forked branch States under parent in creation
// order. The parent-adopted branch-zero is NOT included (it is the
// parent State itself). Empty for non-forked or unknown parents.
// Returned *State pointers reference live objects shared with other
// goroutines (response goroutine, runner, FSM transitions). Callers
// MUST use accessor methods — Identity(), CurrentPhase(), History(),
// CurrentRole(), CaptureFromResponse, NextCSeq, Set* — and NEVER read
// or write identity / phase fields directly. See State doc for the
// lock-discipline contract.
func (m *Manager) branches(parent string) []*State {
	m.mu.Lock()
	defer m.mu.Unlock()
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
// subsequent in-dialog requests; tag of branch-zero rebinds it to the fork
// root. No-op for an unknown tag.
func (m *Manager) Promote(parent, tag string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if b, ok := m.dialogs[branchKey(parent, tag)]; ok {
		m.dialogs[parent] = b
	} else if root := m.forkRootState[parent]; root != nil && tag == m.primaryTag[parent] {
		m.dialogs[parent] = root
	}
}

// ResetForkGroup clears all fork-group routing state for parent and
// drops its sibling branch States. Called on a fresh initial INVITE on
// the parent name (see the cluster plan lifecycle). Idempotent; a no-op
// when no fork group exists.
func (m *Manager) ResetForkGroup(parent string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range m.branchOrder[parent] {
		delete(m.dialogs, k)
	}
	delete(m.branchOrder, parent)
	delete(m.primaryTag, parent)
	delete(m.labelToTag, parent)
	delete(m.forkRootState, parent)
	delete(m.forkRootSeed, parent)
}

// ResolveOrCreateBranch atomically resolves parent's @branch label to a
// dialog State, minting + binding a fresh tag via mintFn on first
// reference. Returns (branchState, tag) — the tag for caller use (e.g.
// overriding the response To-tag) and the State to drive FSM events on.
// nil State on unknown parent.
//
// Wraps BranchTagForLabel + (optional) BindBranchLabel + EnsureBranch
// under a single lock so concurrent callers cannot observe partial
// state or mint two different tags for the same label.
func (m *Manager) ResolveOrCreateBranch(parent, label string, mintFn func() string) (*State, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	tag, ok := m.branchTagForLabelLocked(parent, label)
	if !ok {
		tag = mintFn()
		m.bindBranchLabelLocked(parent, label, tag)
	}
	return m.ensureBranchLocked(parent, tag), tag
}

// MatchOrBindBranch checks whether observed equals the bound tag for
// parent's label. Binds observed on first reference (returns true). If
// already bound to a different tag, returns false. Atomic.
func (m *Manager) MatchOrBindBranch(parent, label, observed string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	bound, ok := m.branchTagForLabelLocked(parent, label)
	if !ok {
		m.bindBranchLabelLocked(parent, label, observed)
		return true
	}
	return bound == observed
}

// Track updates dialog state fields on the active dialog. Empty/nil values
// are skipped so callers can update only the fields they have.
func (m *Manager) Track(callID, localTag, remoteTag, remoteURI string, routeSet []string) {
	m.mu.Lock()
	s := m.activeLocked()
	m.mu.Unlock()
	if s == nil {
		return
	}
	// Identity field writes go through State.identityMu, NOT Manager.mu.
	// Manager.mu protects the dialogs map shape (lookups, set/forget,
	// fork-group routing); identityMu protects per-State SIP-identity
	// fields against the response goroutine racing with the runner.
	s.identityMu.Lock()
	if callID != "" {
		s.callID = callID
	}
	if localTag != "" {
		s.localTag = localTag
	}
	if remoteTag != "" {
		s.remoteTag = remoteTag
	}
	if remoteURI != "" {
		s.remoteURI = remoteURI
	}
	if len(routeSet) > 0 {
		s.routeSet = routeSet
	}
	s.identityMu.Unlock()
}

func (m *Manager) Resolve(ref string) string {
	parts := strings.SplitN(ref, ".", 3)
	if len(parts) != 3 || parts[0] != "dialog" {
		return ""
	}

	name := parts[1]
	field := parts[2]

	m.mu.Lock()
	s, ok := m.dialogs[name]
	m.mu.Unlock()
	if !ok {
		return ""
	}

	// Read identity fields through Identity() so {dialog.*} substitution
	// is race-safe against CaptureFromResponse / Track / setters running
	// on the same State. Lock ordering preserved: Manager.mu was held
	// only for the dialog-map lookup; the field read takes identityMu
	// after Manager.mu is released.
	id := s.Identity()
	switch field {
	case "call_id":
		return id.CallID
	case "local_tag":
		return id.LocalTag
	case "remote_tag":
		return id.RemoteTag
	case "remote_uri":
		return id.RemoteURI
	case "established":
		if id.Established {
			return "true"
		}
		return "false"
	case "replaces":
		// The RFC 3891 §3 tuple for a consultative-transfer INVITE's
		// Replaces header; empty until the dialog has a Call-ID and both tags.
		if id.CallID == "" || id.LocalTag == "" || id.RemoteTag == "" {
			return ""
		}
		return id.CallID + ";to-tag=" + id.RemoteTag + ";from-tag=" + id.LocalTag
	case "replaces_uri_escaped":
		// URI-encoded for the Refer-To URI's embedded ?Replaces= (RFC
		// 5589 §7): ; and = escaped per RFC 3986 §2.4.
		if id.CallID == "" || id.LocalTag == "" || id.RemoteTag == "" {
			return ""
		}
		raw := id.CallID + ";to-tag=" + id.RemoteTag + ";from-tag=" + id.LocalTag
		return url.QueryEscape(raw)
	default:
		return ""
	}
}
