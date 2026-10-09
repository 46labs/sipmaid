package media

import "testing"

func TestDTMFString(t *testing.T) {
	tests := []struct {
		name   string
		events []DTMFEvent
		want   string
	}{
		{"empty", nil, ""},
		{"digits in order", []DTMFEvent{
			{Event: 1, StartTimestamp: 100, EndOfEvent: true}, {Event: 2, StartTimestamp: 1300, EndOfEvent: true}, {Event: 3, StartTimestamp: 2500, EndOfEvent: true},
		}, "123"},
		{"arrival order does not matter", []DTMFEvent{
			{Event: 4, StartTimestamp: 2500, EndOfEvent: true}, {Event: 1, StartTimestamp: 100, EndOfEvent: true},
		}, "14"},
		{"star hash and letters", []DTMFEvent{
			{Event: 10, StartTimestamp: 1, EndOfEvent: true}, {Event: 11, StartTimestamp: 2, EndOfEvent: true}, {Event: 12, StartTimestamp: 3, EndOfEvent: true}, {Event: 15, StartTimestamp: 4, EndOfEvent: true},
		}, "*#AD"},
		{"flash", []DTMFEvent{{Event: 16, StartTimestamp: 1, EndOfEvent: true}}, "!"},
		{"an event without its end is not a digit", []DTMFEvent{
			{Event: 1, StartTimestamp: 1, EndOfEvent: true}, {Event: 2, StartTimestamp: 2}, {Event: 3, StartTimestamp: 3, EndOfEvent: true},
		}, "13"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := DTMFString(tt.events); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestEvaluateDTMFDigits(t *testing.T) {
	stats := Stats{DTMFEvents: []DTMFEvent{{Event: 1, StartTimestamp: 1, EndOfEvent: true}, {Event: 2, StartTimestamp: 2, EndOfEvent: true}}}
	if r := EvaluateDTMFDigits(stats, "12"); !r.Passed {
		t.Fatalf("expected pass, got %s", r.Error)
	}
	if r := EvaluateDTMFDigits(stats, "21"); r.Passed || r.Actual != "12" {
		t.Fatalf("expected failure with actual 12, got passed=%v actual=%q", r.Passed, r.Actual)
	}
	if r := EvaluateDTMFDigits(Stats{}, ""); !r.Passed {
		t.Fatal("no events must equal the empty string")
	}
}
