package generate

import (
	"bufio"
	"fmt"
	"os"
	"strings"
	"sync/atomic"

	"github.com/46labs/sipmaid/pkg/types"
)

type FilePool struct {
	numbers []string
	index   atomic.Int64
}

func NewFilePool(path string) (*FilePool, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open number pool %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	var numbers []string
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line != "" {
			numbers = append(numbers, line)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read number pool %s: %w", path, err)
	}
	if len(numbers) == 0 {
		return nil, fmt.Errorf("number pool %s is empty", path)
	}

	return &FilePool{numbers: numbers}, nil
}

func (p *FilePool) Next() string {
	idx := p.index.Add(1) - 1
	return p.numbers[idx%int64(len(p.numbers))]
}

func (p *FilePool) Len() int {
	return len(p.numbers)
}

type Generator struct {
	fromPattern string
	fromPool    *FilePool
	toPattern   string
	toPool      *FilePool
}

func NewGenerator(from, to *types.GenerateConfig) (*Generator, error) {
	g := &Generator{}
	if from != nil {
		switch from.Type {
		case types.GenerateRandom:
			if err := ValidatePattern(from.Pattern); err != nil {
				return nil, fmt.Errorf("from pattern: %w", err)
			}
			g.fromPattern = from.Pattern
		case types.GenerateFile:
			pool, err := NewFilePool(from.File)
			if err != nil {
				return nil, fmt.Errorf("from pool: %w", err)
			}
			g.fromPool = pool
		}
	}
	if to != nil {
		switch to.Type {
		case types.GenerateRandom:
			if err := ValidatePattern(to.Pattern); err != nil {
				return nil, fmt.Errorf("to pattern: %w", err)
			}
			g.toPattern = to.Pattern
		case types.GenerateFile:
			pool, err := NewFilePool(to.File)
			if err != nil {
				return nil, fmt.Errorf("to pool: %w", err)
			}
			g.toPool = pool
		}
	}
	return g, nil
}

func (g *Generator) Next() (from, to string) {
	if g.fromPool != nil {
		from = g.fromPool.Next()
	} else if g.fromPattern != "" {
		from = ExpandPattern(g.fromPattern)
	}
	if g.toPool != nil {
		to = g.toPool.Next()
	} else if g.toPattern != "" {
		to = ExpandPattern(g.toPattern)
	}
	return from, to
}
