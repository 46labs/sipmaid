package generate

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/46labs/sipmaid/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPatternExpand(t *testing.T) {
	result := ExpandPattern("+1NXXNXXXXXX")
	assert.Len(t, result, 12)
	assert.True(t, result[0] == '+')
	assert.True(t, result[1] == '1')
	assert.True(t, result[2] >= '2' && result[2] <= '9')
	assert.True(t, result[3] >= '0' && result[3] <= '9')
	assert.True(t, result[4] >= '0' && result[4] <= '9')
	assert.True(t, result[5] >= '2' && result[5] <= '9')
}

func TestPatternP(t *testing.T) {
	for range 100 {
		result := ExpandPattern("P")
		assert.Len(t, result, 1)
		assert.True(t, result[0] >= '1' && result[0] <= '9', "got %c", result[0])
	}
}

func TestPatternLiterals(t *testing.T) {
	result := ExpandPattern("+44")
	assert.Equal(t, "+44", result)
}

func TestPatternValidate(t *testing.T) {
	assert.NoError(t, ValidatePattern("+1NXXNXXXXXX"))
	assert.NoError(t, ValidatePattern("+44XXXXXXXXXX"))
	assert.NoError(t, ValidatePattern("+1212PXXXXXX"))
	assert.Error(t, ValidatePattern("+1QXXNXXXXXX"))
	assert.Error(t, ValidatePattern(""))
}

func TestFilePool(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "numbers.csv")
	err := os.WriteFile(path, []byte("+15551234567\n+15559876543\n+15550001111\n"), 0o644)
	require.NoError(t, err)

	pool, err := NewFilePool(path)
	require.NoError(t, err)
	assert.Equal(t, 3, pool.Len())

	n1 := pool.Next()
	n2 := pool.Next()
	n3 := pool.Next()
	assert.Equal(t, "+15551234567", n1)
	assert.Equal(t, "+15559876543", n2)
	assert.Equal(t, "+15550001111", n3)

	n4 := pool.Next()
	assert.Equal(t, "+15551234567", n4)
}

func TestFilePoolEmpty(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "empty.csv")
	err := os.WriteFile(path, []byte(""), 0o644)
	require.NoError(t, err)

	_, err = NewFilePool(path)
	assert.Error(t, err)
}

func TestFilePoolConcurrent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "numbers.csv")
	err := os.WriteFile(path, []byte("+15551000001\n+15551000002\n+15551000003\n"), 0o644)
	require.NoError(t, err)

	pool, err := NewFilePool(path)
	require.NoError(t, err)

	var wg sync.WaitGroup
	results := make([]string, 100)
	for i := range 100 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx] = pool.Next()
		}(i)
	}
	wg.Wait()

	for _, r := range results {
		assert.True(t, r == "+15551000001" || r == "+15551000002" || r == "+15551000003",
			"unexpected number: %s", r)
	}
}

func TestGeneratorNext(t *testing.T) {
	gen, err := NewGenerator(
		&types.GenerateConfig{Type: types.GenerateRandom, Pattern: "+1NXXNXXXXXX"},
		&types.GenerateConfig{Type: types.GenerateRandom, Pattern: "+44XXXXXXXXXX"},
	)
	require.NoError(t, err)

	from, to := gen.Next()
	assert.True(t, strings.HasPrefix(from, "+1"), "from should start with +1, got %s", from)
	assert.Len(t, from, 12)
	assert.True(t, strings.HasPrefix(to, "+44"), "to should start with +44, got %s", to)
	assert.Len(t, to, 13)

	for range 10 {
		f, tt := gen.Next()
		assert.True(t, strings.HasPrefix(f, "+1"), "from should start with +1")
		assert.Len(t, f, 12)
		assert.True(t, strings.HasPrefix(tt, "+44"), "to should start with +44")
		assert.Len(t, tt, 13)
	}
}
