package runner

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	diagoaudio "github.com/emiago/diago/audio"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/46labs/sipmaid/pkg/audio"
	"github.com/46labs/sipmaid/pkg/endpoint"
	"github.com/46labs/sipmaid/pkg/types"
	"github.com/46labs/sipmaid/pkg/variables"
)

// recordedEndpoint hands back a fixed recording on a G.711 call.
type recordedEndpoint struct {
	*endpoint.Mock
	path string
}

func (e *recordedEndpoint) StopRecording() (string, error) { return e.path, nil }
func (e *recordedEndpoint) NegotiatedCodec() string        { return "PCMU" }

// degradedRecording writes the reference with every fourth 20 ms frame
// silenced, as a recording that lost frames, and returns its path.
func degradedRecording(t *testing.T, reference string) string {
	t.Helper()
	pcm, rate, err := audio.ReadWAVPCM(reference)
	require.NoError(t, err)
	require.Equal(t, 8000, rate)
	const frameBytes = 320
	for off := 0; off+frameBytes <= len(pcm); off += 4 * frameBytes {
		clear(pcm[off : off+frameBytes])
	}
	var b bytes.Buffer
	_, err = diagoaudio.WavWriteVoipPCM(&b, pcm)
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "rec.wav")
	require.NoError(t, os.WriteFile(path, b.Bytes(), 0o600))
	return path
}

// TestVerifyMin: a verify passes at the step's @media.verifyMin, else at
// 0.7, and the failure names the step's threshold.
func TestVerifyMin(t *testing.T) {
	const reference = "../../audio/tone-440.wav"
	verify := func(floor string) (float64, error) {
		rec := degradedRecording(t, reference)
		uas := &recordedEndpoint{Mock: endpoint.NewMock("UAS"), path: rec}
		r := New(&types.TestDefinition{}, map[string]endpoint.Endpoint{"UAS": uas}, variables.New())
		mc := &types.MediaConfig{PlayFiles: map[string]string{"UAC": reference}, Verify: types.MediaVerifyUAS, VerifyMin: floor}
		m := &mediaOp{r: r, step: types.Step{From: "UAC", To: "UAS", Media: mc}, mc: mc,
			recordings: []recordJob{{ep: uas, name: "UAS", isPrimary: true, verify: true}}}
		return m.stopAndVerify()
	}
	score, err := verify("")
	require.NoError(t, err, "the default threshold passes")
	require.Greater(t, score, defaultVerifyMin)
	require.Less(t, score, 0.99, "the recording is degraded")

	for _, tc := range []struct {
		name string
		min  float64
		fail bool
	}{
		{"below the score", score - 0.01, false},
		{"above the score", score + 0.01, true},
		{"one", 1, true},
	} {
		floor := strconv.FormatFloat(tc.min, 'g', -1, 64)
		_, err := verify(floor)
		if !tc.fail {
			assert.NoError(t, err, tc.name)
			continue
		}
		require.Error(t, err, tc.name)
		assert.Contains(t, err.Error(), fmt.Sprintf("below threshold %.2f", tc.min), tc.name)
	}
}
