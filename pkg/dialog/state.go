package dialog

import "fmt"

type Phase string

const (
	PhaseInit        Phase = "init"
	PhaseDialing     Phase = "dialing"
	PhaseEarly       Phase = "early"
	PhaseAnswered    Phase = "answered"
	PhaseHeld        Phase = "held"
	PhaseUpdating    Phase = "updating"
	PhaseTerminating Phase = "terminating"
	PhaseTerminated  Phase = "terminated"
)

type Event string

const (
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
)

type State struct {
	Name           string
	Phase          Phase
	CallID         string
	LocalTag       string
	RemoteTag      string
	CSeq           uint32
	preUpdatePhase Phase
}

func NewState(name string) *State {
	return &State{
		Name:  name,
		Phase: PhaseInit,
	}
}

var transitions = map[Phase]map[Event]Phase{
	PhaseInit: {
		EventInviteSent: PhaseDialing,
	},
	PhaseDialing: {
		EventProvisional:      PhaseEarly,
		EventAnswered:         PhaseAnswered,
		EventCancelled:        PhaseTerminated,
		EventErrorResponse:    PhaseTerminated,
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
		EventTransportFailure: PhaseTerminated,
	},
	PhaseTerminating: {
		EventByeOK:            PhaseTerminated,
		EventTransportFailure: PhaseTerminated,
	},
}

func (s *State) Transition(event Event) error {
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
		s.preUpdatePhase = ""
		return nil
	}

	s.Phase = next
	return nil
}
