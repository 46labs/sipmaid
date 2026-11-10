package endpoint

import "testing"

func TestRecordCursor(t *testing.T) {
	t.Parallel()

	type step struct {
		ssrc, ts uint32
		fill     int
		skip     bool
	}
	cases := []struct {
		name  string
		steps []step
	}{
		{"consecutive", []step{{1, 1000, 0, false}, {1, 1160, 0, false}, {1, 1320, 0, false}}},
		{"one lost", []step{{1, 1000, 0, false}, {1, 1320, 160, false}, {1, 1480, 0, false}}},
		{"telephone-event span", []step{{1, 1000, 0, false}, {1, 1000 + 160 + 800, 800, false}}},
		{"late packet skipped", []step{{1, 1000, 0, false}, {1, 1320, 160, false}, {1, 1160, 0, true}, {1, 1480, 0, false}}},
		{"duplicate skipped", []step{{1, 1000, 0, false}, {1, 1000, 0, true}}},
		{"ssrc change starts fresh", []step{{1, 1000, 0, false}, {2, 90000, 0, false}, {2, 90160, 0, false}}},
		{"jump beyond a second is a new timeline", []step{{1, 1000, 0, false}, {1, 1000 + 160 + 9000, 0, false}}},
		{"timestamp wrap", []step{{1, 0xFFFFFF60, 0, false}, {1, 0, 0, false}, {1, 320, 160, false}}},
		{"late packet from before the wrap", []step{{1, 0xFFFFFF60, 0, false}, {1, 0, 0, false}, {1, 0xFFFFFF60, 0, true}, {1, 160, 0, false}}},
		{"gap of exactly a second is filled", []step{{1, 1000, 0, false}, {1, 1000 + 160 + 8000, 8000, false}}},
		{"gap of a second and a sample is a new timeline", []step{{1, 1000, 0, false}, {1, 1000 + 160 + 8001, 0, false}}},
		{"old ssrc reappearing starts fresh again", []step{{1, 1000, 0, false}, {2, 90000, 0, false}, {1, 1160, 0, false}, {1, 1480, 160, false}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var c recordCursor
			for i, s := range tc.steps {
				fill, skip := c.advance(s.ssrc, s.ts, 160)
				if fill != s.fill || skip != s.skip {
					t.Fatalf("step %d: fill=%d skip=%v, want fill=%d skip=%v", i, fill, skip, s.fill, s.skip)
				}
			}
		})
	}
}
