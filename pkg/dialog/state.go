package dialog

import (
	"fmt"
	"sync"

	"github.com/google/uuid"
)

type Phase string

const (
	PhaseInit        Phase = "init"
	PhaseDialing     Phase = "dialing"      // UAC: INVITE sent, awaiting provisional/final
	PhaseRinging     Phase = "ringing"      // UAS: INVITE received, awaiting local answer/reject
	PhaseEarly       Phase = "early"
	PhaseAnswered    Phase = "answered"
	PhaseHeld        Phase = "held"
	PhaseUpdating    Phase = "updating"
	PhaseTerminating Phase = "terminating"
	PhaseTerminated  Phase = "terminated"
)

type Event string

const (
	// UAC-side events (this endpoint initiated the dialog).
	EventInviteSent       Event = "invite_sent"
	EventProvisional      Event = "provisional"
	EventAnswered         Event = "answered"
	EventBye              Event = "bye"
	EventByeOK            Event = "bye_ok"
	EventCancelled        Event = "cancelled"
	EventErrorResponse    Event = "error_response"
	EventReInviteSent     Event = "reinvite_sent"
	EventHeld             Event = "held"
	EventResumed          Event = "resumed"
	EventReInviteRejected Event = "reinvite_rejected"
	EventTransportFailure Event = "transport_failure"

	// UAS-side events (this endpoint accepted the dialog).
	EventInviteReceived Event = "invite_received"
	EventAnswerSent     Event = "answer_sent"
	EventByeReceived    Event = "bye_received"
	EventByeOKSent      Event = "bye_ok_sent"
)

type State struct {
	Name string

	// phaseMu serializes Phase / PhaseHistory / preUpdatePhase access.
	// Reads from sipgo handler goroutines race with reads from the
	// runner and tests when Transition writes the next phase; a
	// dedicated lock keeps the FSM consistent without dragging the
	// rest of State's fields into the same critical section.
	// Callers must use CurrentPhase() / History() — direct .Phase
	// reads are not safe under concurrent transitions.
	phaseMu        sync.RWMutex
	Phase          Phase
	PhaseHistory   []Phase // append-only log of phases this dialog has been in
	preUpdatePhase Phase

	CallID         string
	LocalTag       string
	RemoteTag      string
	CSeq           uint32
	RouteSet       []string // Record-Route URIs as strings
	RemoteURI      string   // Remote Contact URI as string
	Established    bool     // true after 2xx + ACK
	LastInviteCSeq uint32   // CSeq of the last INVITE (for ACK reuse)
}

// CurrentPhase returns the dialog's current FSM phase. Safe for
// concurrent use against goroutines running Transition.
func (s *State) CurrentPhase() Phase {
	s.phaseMu.RLock()
	defer s.phaseMu.RUnlock()
	return s.Phase
}

// History returns a snapshot of the phase history. Safe for concurrent
// use; the returned slice is a copy.
func (s *State) History() []Phase {
	s.phaseMu.RLock()
	defer s.phaseMu.RUnlock()
	out := make([]Phase, len(s.PhaseHistory))
	copy(out, s.PhaseHistory)
	return out
}

// NewState returns a State initialized for a fresh SIP dialog. Every new
// dialog — whether the implicit "default" created at endpoint Start or one
// created from a `%% @dialog name` annotation — needs a Call-ID and CSeq
// counter from the moment it exists. Without this, a sender that switches
// to a fresh named dialog before establishment would send INVITE/REGISTER
// with empty Call-ID and CSeq=0, which proxies reject and which corrupts
// subsequent in-dialog request construction.
func NewState(name string) *State {
	return &State{
		Name:         name,
		Phase:        PhaseInit,
		PhaseHistory: []Phase{PhaseInit},
		CallID:       uuid.New().String(),
		CSeq:         1,
	}
}

var transitions = map[Phase]map[Event]Phase{
	PhaseInit: {
		EventInviteSent:     PhaseDialing,  // UAC: we initiated
		EventInviteReceived: PhaseRinging,  // UAS: we accepted an incoming INVITE
	},
	PhaseDialing: {
		EventProvisional:      PhaseEarly,
		EventAnswered:         PhaseAnswered,
		EventCancelled:        PhaseTerminated,
		EventErrorResponse:    PhaseTerminated,
		EventTransportFailure: PhaseTerminated,
	},
	PhaseRinging: {
		// UAS-side: waiting to commit a final response. EventAnswerSent
		// progresses on 2xx; EventErrorResponse covers 3xx-6xx (reusing
		// the existing terminal event since the outcome is identical
		// from the dialog's perspective).
		EventAnswerSent:       PhaseAnswered,
		EventErrorResponse:    PhaseTerminated,
		EventCancelled:        PhaseTerminated,
		EventTransportFailure: PhaseTerminated,
	},
	PhaseEarly: {
		EventAnswered:         PhaseAnswered,
		EventCancelled:        PhaseTerminated,
		EventErrorResponse:    PhaseTerminated,
		EventTransportFailure: PhaseTerminated,
	},
	PhaseAnswered: {
		EventReInviteSent:     PhaseUpdating,
		EventBye:              PhaseTerminating,
		EventByeReceived:      PhaseTerminating, // UAS observed a BYE
		EventTransportFailure: PhaseTerminated,
	},
	PhaseUpdating: {
		EventResumed:          PhaseAnswered,
		EventHeld:             PhaseHeld,
		EventReInviteRejected: PhaseAnswered, // default target; Transition() uses preUpdatePhase instead
		EventTransportFailure: PhaseTerminated,
	},
	PhaseHeld: {
		EventReInviteSent:     PhaseUpdating,
		EventBye:              PhaseTerminating,
		EventByeReceived:      PhaseTerminating,
		EventTransportFailure: PhaseTerminated,
	},
	PhaseTerminating: {
		EventByeOK:            PhaseTerminated, // UAC sent BYE, got 2xx
		EventByeOKSent:        PhaseTerminated, // UAS received BYE, sent 2xx
		EventTransportFailure: PhaseTerminated,
	},
}

func (s *State) Transition(event Event) error {
	s.phaseMu.Lock()
	defer s.phaseMu.Unlock()

	phaseMap, ok := transitions[s.Phase]
	if !ok {
		return fmt.Errorf("dialog %q: invalid transition from %s on %s", s.Name, s.Phase, event)
	}
	next, ok := phaseMap[event]
	if !ok {
		return fmt.Errorf("dialog %q: invalid transition from %s on %s", s.Name, s.Phase, event)
	}

	if event == EventReInviteSent {
		s.preUpdatePhase = s.Phase
	}

	if event == EventReInviteRejected && s.preUpdatePhase != "" {
		s.Phase = s.preUpdatePhase
		s.PhaseHistory = append(s.PhaseHistory, s.preUpdatePhase)
		s.preUpdatePhase = ""
		return nil
	}

	s.Phase = next
	s.PhaseHistory = append(s.PhaseHistory, next)
	return nil
}
