package generate

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
)

func ExpandPattern(pattern string) string {
	var b strings.Builder
	b.Grow(len(pattern))
	for _, c := range pattern {
		switch c {
		case 'N':
			b.WriteByte(byte('2' + rand.IntN(8)))
		case 'P':
			b.WriteByte(byte('1' + rand.IntN(9)))
		case 'X':
			b.WriteByte(byte('0' + rand.IntN(10)))
		default:
			b.WriteRune(c)
		}
	}
	return b.String()
}

func ValidatePattern(pattern string) error {
	if pattern == "" {
		return errors.New("pattern is empty")
	}
	for i, c := range pattern {
		if c >= '0' && c <= '9' {
			continue
		}
		if c == '+' || c == 'N' || c == 'P' || c == 'X' {
			continue
		}
		return fmt.Errorf("invalid character %q at position %d", c, i)
	}
	return nil
}
