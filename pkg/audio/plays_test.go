package audio

import (
	"math/rand"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const playsRate = 8000

// recordPlays is what a far end records of play repeated count times: each
// repeat after pause(i) samples of silence.
func recordPlays(play []int16, count int, pause func(i int) int) []byte {
	var rec []int16
	for i := range count {
		if i > 0 {
			rec = append(rec, make([]int16, pause(i))...)
		}
		rec = append(rec, play...)
	}
	return samplesToBytes(rec)
}

func TestComparePlays(t *testing.T) {
	t.Parallel()
	tone := generateSine(440, playsRate, 1.5)
	ref := samplesToBytes(tone)
	// Each repeat follows the last after one or two 20 ms ticks, as a
	// back-to-back playback reaches the recorder. Each subtest draws from its
	// own source: the subtests run in parallel, and a rand.Rand is not safe
	// for concurrent use.
	ticks := func() func(int) int {
		jitter := rand.New(rand.NewSource(7))
		return func(int) int { return 160 * (1 + jitter.Intn(2)) }
	}

	t.Run("back to back with tick pauses", func(t *testing.T) {
		t.Parallel()
		tick := ticks()
		rec := recordPlays(tone, 8, tick)
		p := Playback{Count: 8}
		got, err := ComparePlays(ref, rec, playsRate, p)
		require.NoError(t, err)
		assert.Greater(t, got, 0.95)
		// A pause of whole frames is what a frame slip looks like, so the
		// whole recording scored as one stream follows them too.
		whole, err := ComparePCM(p.Expected(ref, playsRate), rec, playsRate)
		require.NoError(t, err)
		assert.Greater(t, whole, 0.95)
	})
	t.Run("a filled gap", func(t *testing.T) {
		t.Parallel()
		rec := recordPlays(tone, 4, func(int) int { return 2000 + 160 })
		got, err := ComparePlays(ref, rec, playsRate, Playback{Count: 4, Gap: 250 * time.Millisecond})
		require.NoError(t, err)
		assert.Greater(t, got, 0.95)
	})
	t.Run("a compacted gap", func(t *testing.T) {
		t.Parallel()
		rec := recordPlays(tone, 4, func(int) int { return 0 })
		got, err := ComparePlays(ref, rec, playsRate, Playback{Count: 4, Gap: 2 * time.Second})
		require.NoError(t, err)
		assert.Greater(t, got, 0.95)
	})
	t.Run("late start and lost first packets", func(t *testing.T) {
		t.Parallel()
		tick := ticks()
		late := append(make([]int16, 2400), tone...)
		rec := recordPlays(late, 1, tick)
		rec = append(rec, recordPlays(tone, 2, tick)...)
		got, err := ComparePlays(ref, rec, playsRate, Playback{Count: 3})
		require.NoError(t, err)
		assert.Greater(t, got, 0.9)
		lost := recordPlays(tone, 3, tick)[2*800:]
		got, err = ComparePlays(ref, lost, playsRate, Playback{Count: 3})
		require.NoError(t, err)
		assert.Greater(t, got, 0.9)
	})
	t.Run("a missing play fails", func(t *testing.T) {
		t.Parallel()
		silent := make([]int16, len(tone))
		rec := samplesToBytes(append(append(append([]int16{}, tone...), silent...), tone...))
		got, err := ComparePlays(ref, rec, playsRate, Playback{Count: 3})
		require.NoError(t, err)
		assert.Less(t, got, 0.3)
	})
	t.Run("a wrong play fails", func(t *testing.T) {
		t.Parallel()
		other := generateSine(880, playsRate, 1.5)
		rec := samplesToBytes(append(append(append([]int16{}, tone...), other...), tone...))
		got, err := ComparePlays(ref, rec, playsRate, Playback{Count: 3})
		require.NoError(t, err)
		assert.Less(t, got, 0.3)
	})
	t.Run("the window cuts the last play", func(t *testing.T) {
		t.Parallel()
		tick := ticks()
		rec := recordPlays(tone, 3, tick)
		p := Playback{Count: 5, Window: 4 * time.Second}
		assert.Equal(t, []int{12000, 12000, 7840}, p.plays(len(tone), playsRate))
		got, err := ComparePlays(ref, rec[:2*(24000+320+7840)], playsRate, p)
		require.NoError(t, err)
		assert.Greater(t, got, 0.9)
	})
	t.Run("a cut below minPlay is not scored", func(t *testing.T) {
		t.Parallel()
		p := Playback{Count: 3, Window: 3100 * time.Millisecond}
		assert.Equal(t, []int{12000, 12000}, p.plays(len(tone), playsRate))
		gapped := Playback{Count: 3, Gap: time.Second, Window: 6 * time.Second}
		assert.Equal(t, []int{12000, 12000, 7520}, gapped.plays(len(tone), playsRate), "a send each, a frame in")
	})
	t.Run("one clip cannot stand for every play", func(t *testing.T) {
		t.Parallel()
		clip := generateSine(440, playsRate, 0.2)
		got, err := ComparePlays(samplesToBytes(clip), samplesToBytes(clip), playsRate, Playback{Count: 8})
		require.NoError(t, err)
		assert.Less(t, got, 0.3)
	})
	t.Run("one short clip cannot stand for a final play", func(t *testing.T) {
		t.Parallel()
		clip := samplesToBytes(generateSine(440, playsRate, 0.3))
		got, err := ComparePlays(clip, clip, playsRate, Playback{Count: 2})
		require.NoError(t, err)
		assert.Less(t, got, 0.3)
	})
	t.Run("a last play cut short beyond the slack fails", func(t *testing.T) {
		t.Parallel()
		tick := ticks()
		noise := addNoise(make([]int16, len(tone)), 0.5)
		rec := recordPlays(noise, 3, tick)
		ref := samplesToBytes(noise)
		got, err := ComparePlays(ref, rec[:len(rec)-2*6000], playsRate, Playback{Count: 3})
		require.NoError(t, err)
		assert.Less(t, got, 0.3, "half the last play is missing")
		got, err = ComparePlays(ref, rec[:len(rec)-2*800], playsRate, Playback{Count: 3})
		require.NoError(t, err)
		assert.Greater(t, got, 0.9, "100 ms missing is within the slack")
	})
	t.Run("the default gap is compacted", func(t *testing.T) {
		t.Parallel()
		// 1 s and a frame is over the recorder's one-second fill.
		rec := recordPlays(tone, 4, func(int) int { return 0 })
		got, err := ComparePlays(ref, rec, playsRate, Playback{Count: 4, Gap: time.Second})
		require.NoError(t, err)
		assert.Greater(t, got, 0.95)
	})
	t.Run("silence in the reference matches silence", func(t *testing.T) {
		t.Parallel()
		tick := ticks()
		paused := append(append(append([]int16{}, tone[:4000]...), make([]int16, 4000)...), tone[8000:]...)
		rec := recordPlays(paused, 3, tick)
		got, err := ComparePlays(samplesToBytes(paused), rec, playsRate, Playback{Count: 3})
		require.NoError(t, err)
		assert.Greater(t, got, 0.95)
		filled := recordPlays(tone, 3, tick)
		got, err = ComparePlays(samplesToBytes(paused), filled, playsRate, Playback{Count: 3})
		require.NoError(t, err)
		assert.Less(t, got, 0.3, "sound where the reference is silent")
	})
	t.Run("a last play missing over a fifth fails", func(t *testing.T) {
		t.Parallel()
		tick := ticks()
		rec := recordPlays(tone, 2, tick)
		got, err := ComparePlays(ref, rec[:len(rec)-2*4000], playsRate, Playback{Count: 2})
		require.NoError(t, err)
		assert.Less(t, got, 0.3, "500 ms of 1.5 s missing")
	})
	t.Run("one 20 ms clip cannot stand for eight", func(t *testing.T) {
		t.Parallel()
		clip := samplesToBytes(generateSine(440, playsRate, 0.02))
		got, err := ComparePlays(clip, clip, playsRate, Playback{Count: 8})
		require.NoError(t, err)
		assert.Less(t, got, 0.3)
	})
	t.Run("a continuous stream of repeats", func(t *testing.T) {
		t.Parallel()
		rec := recordPlays(tone, 20, func(int) int { return 0 })
		got, err := ComparePlays(ref, rec, playsRate, Playback{Count: 20})
		require.NoError(t, err)
		assert.Greater(t, got, 0.95)
	})
	t.Run("a play cut to its silent start", func(t *testing.T) {
		t.Parallel()
		quiet := append(make([]int16, 2000), tone...)
		rec := samplesToBytes(append(append([]int16{}, quiet...), quiet[:2000]...))
		p := Playback{Count: 2, Window: (1750 + 20 + 250) * time.Millisecond}
		require.Equal(t, []int{len(quiet), 2000}, p.plays(len(quiet), playsRate))
		got, err := ComparePlays(samplesToBytes(quiet), rec, playsRate, p)
		require.NoError(t, err)
		assert.Greater(t, got, 0.95)
	})
}

// A long window of plays is scored in bounded time.
//
//nolint:paralleltest // times CPU work against the wall clock; parallel tests would share its CPU
func TestComparePlaysLongWindowIsFast(t *testing.T) {
	tone := generateSine(440, playsRate, 1.5)
	jitter := rand.New(rand.NewSource(7))
	rec := recordPlays(tone, 120, func(int) int { return 160 * (1 + jitter.Intn(2)) })
	start := time.Now()
	got, err := ComparePlays(samplesToBytes(tone), rec, playsRate, Playback{Count: 120})
	require.NoError(t, err)
	assert.Greater(t, got, 0.95)
	assert.Less(t, time.Since(start), 10*time.Second)
}
