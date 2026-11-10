package runner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/46labs/sipmaid/pkg/audio"
	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/types"
)

// recordingEndpoint is a Mock whose recorder leaves a real file behind, so a
// test can see whether the runner cleaned it up.
type recordingEndpoint struct {
	*endpoint.Mock
	file      string
	recordErr error
	stopEmpty bool // StopRecording reports no path, as Mock does
	playErr   error
	dtmfErr   error
}

func (e *recordingEndpoint) RecordAudio(_ context.Context, path string) error {
	if e.recordErr != nil {
		return e.recordErr
	}
	e.file = path
	return os.WriteFile(path, []byte("RIFF"), 0o600)
}

func (e *recordingEndpoint) StopRecording() (string, error) {
	if e.stopEmpty {
		return "", nil
	}
	return e.file, nil
}

func (e *recordingEndpoint) PlayAudio(context.Context, string, audio.Playback) error {
	return e.playErr
}

func (e *recordingEndpoint) SendDTMF(context.Context, string) error { return e.dtmfErr }

// TestRunnerMediaErrorDiscardsRecordings pins that every error return after
// the recorders start removes their files.
func TestRunnerMediaErrorDiscardsRecordings(t *testing.T) {
	t.Parallel()

	play := func(dtmf map[string]string) *types.MediaConfig {
		return &types.MediaConfig{
			Direction: types.MediaDirectionSendRecv,
			PlayFile:  "audio/reference.wav",
			Verify:    types.MediaVerifyBoth,
			DTMF:      dtmf,
			Duration:  50 * time.Millisecond,
		}
	}
	cases := []struct {
		name      string
		media     *types.MediaConfig
		recordErr error // on the UAC, which verify=both starts second
		stopEmpty bool
		playErr   error
		dtmfErr   error
		wantErr   string
	}{
		{
			name:    "playback fails",
			media:   play(nil),
			playErr: errors.New("boom"),
			wantErr: "playback on",
		},
		{
			name:      "second recorder fails to start",
			media:     play(nil),
			recordErr: errors.New("not armed"),
			wantErr:   "start recording on",
		},
		{
			name:      "dtmf fails and stop reports no path",
			media:     play(map[string]string{"UAC": "1"}),
			stopEmpty: true,
			dtmfErr:   errors.New("no telephone-event"),
			wantErr:   "dtmf on",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			td := &types.TestDefinition{
				Name:    "media-cleanup",
				Timeout: 5 * time.Second,
				Participants: []types.Participant{
					{Name: "UAC", Type: types.ParticipantTypeSIP},
					{Name: "UAS", Type: types.ParticipantTypeSIP},
				},
				Steps: []types.Step{
					{Index: 0, From: "UAC", To: "UAS", Type: types.StepTypeMedia, Label: "media", Media: tc.media},
				},
			}
			uac := &recordingEndpoint{Mock: endpoint.NewMock("UAC"), recordErr: tc.recordErr,
				stopEmpty: tc.stopEmpty, playErr: tc.playErr, dtmfErr: tc.dtmfErr}
			uas := &recordingEndpoint{Mock: endpoint.NewMock("UAS"), stopEmpty: tc.stopEmpty, playErr: tc.playErr}

			r := New(td, map[string]endpoint.Endpoint{"UAC": uac, "UAS": uas}, nil)
			result := r.Run(context.Background())
			if result.Passed {
				t.Fatalf("expected the media step to fail")
			}
			var got error
			for _, sr := range result.Steps {
				if sr.Error != nil {
					got = sr.Error
				}
			}
			if got == nil || !strings.Contains(got.Error(), tc.wantErr) {
				t.Fatalf("step error %v, want %q", got, tc.wantErr)
			}
			if uas.file == "" {
				t.Fatalf("UAS never recorded")
			}
			for _, ep := range []*recordingEndpoint{uac, uas} {
				if ep.file == "" {
					continue // its recorder never started
				}
				if _, err := os.Stat(ep.file); !errors.Is(err, os.ErrNotExist) {
					_ = os.Remove(ep.file)
					t.Errorf("%s recording %s left behind (stat err %v)", ep.Name(), filepath.Base(ep.file), err)
				}
			}
		})
	}
}
