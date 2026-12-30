package txtab

import (
	"cmp"
	"math"
	"strconv"
	"strings"
)

// decimal is an exact number of any length: 0.digits × 10^exponent. Zero has no digits. Equal numbers are ==.
type decimal struct {
	negative bool
	digits   string // without zeros at either end
	exponent int64
}

func newDecimal(negative bool, digits string, exponent int64) decimal {
	short := strings.TrimLeft(digits, "0")
	exponent -= int64(len(digits) - len(short))
	if short = strings.TrimRight(short, "0"); short == "" {
		return decimal{}
	}
	return decimal{negative, short, exponent}
}

func decimalOf(n int) decimal {
	s := strconv.Itoa(n)
	return newDecimal(false, s, int64(len(s)))
}

// parseDecimal reads a text that fits the pattern of a numeric type and is not NaN or Infinity.
func parseDecimal(s string) decimal {
	s, negative := strings.CutPrefix(s, "-")
	var exponent int64
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		const huge = math.MaxInt64 / 4
		e, err := strconv.ParseInt(s[i+1:], 10, 64)
		if err != nil || e > huge || e < -huge {
			e = huge
			if s[i+1] == '-' {
				e = -huge
			}
		}
		s, exponent = s[:i], e
	}
	whole, part, _ := strings.Cut(s, ".")
	return newDecimal(negative, whole+part, exponent+int64(len(whole)))
}

func (a decimal) sign() int {
	switch {
	case a.digits == "":
		return 0
	case a.negative:
		return -1
	}
	return 1
}

func (a decimal) compare(b decimal) int {
	if c := cmp.Compare(a.sign(), b.sign()); c != 0 {
		return c
	}
	size := cmp.Or(cmp.Compare(a.exponent, b.exponent), strings.Compare(a.digits, b.digits))
	if a.negative {
		return -size
	}
	return size
}

// aligned gives the digits on a scale where the first one has the weight 10^(top - 1).
func (a decimal) aligned(top, n int64) []byte {
	out := []byte(strings.Repeat("0", int(n)))
	copy(out[top-a.exponent:], a.digits)
	return out
}

// add is only for numbers without an exponent: with one the sum may have more digits than there is memory.
func (a decimal) add(b decimal) decimal {
	if a.digits == "" {
		return b
	}
	if b.digits == "" {
		return a
	}
	top := max(a.exponent, b.exponent) + 1 // room for a carry
	n := top - min(a.exponent-int64(len(a.digits)), b.exponent-int64(len(b.digits)))
	x, y, negative := a.aligned(top, n), b.aligned(top, n), a.negative
	sign := 1
	if a.negative != b.negative {
		sign = -1
		if string(x) < string(y) {
			x, y, negative = y, x, b.negative
		}
	}
	carry := 0
	for i := n - 1; i >= 0; i-- {
		d := int(x[i]-'0') + sign*int(y[i]-'0') + carry
		carry = 0
		if d > 9 {
			d, carry = d-10, 1
		} else if d < 0 {
			d, carry = d+10, -1
		}
		x[i] = byte('0' + d)
	}
	return newDecimal(negative, string(x), top)
}
