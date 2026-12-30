package txtab

import (
	"math/rand/v2"
	"testing"
	"time"
)

func TestHandWrittenMatchers(t *testing.T) {
	const letters = "0019-+.e"
	for range 100_000 {
		b := make([]byte, rand.IntN(6))
		for i := range b {
			b[i] = letters[rand.IntN(len(letters))]
		}
		s := string(b)
		if isInteger(s) != core().Types["int"].Pattern.MatchString(s) {
			t.Fatalf("integer %q", s)
		}
		if isDecimal(s) != core().Types["decimal"].Pattern.MatchString(s) {
			t.Fatalf("decimal %q", s)
		}
	}
}

func TestDecimal(t *testing.T) {
	for _, x := range []struct {
		a, b string
		want int
	}{
		{"1", "1.0", 0}, {"-0", "0", 0}, {"0.1", "0.09", 1}, {"-2", "-10", 1}, {"1e3", "1000", 0}, {"99999999999999999999", "100000000000000000000", -1},
		{"1e-999999999", "0", 1}, {"1e999999999", "9", 1}, {"-1e99999999999999999999", "1", -1},
	} {
		if got := parseDecimal(x.a).compare(parseDecimal(x.b)); got != x.want {
			t.Errorf("%s and %s: %d", x.a, x.b, got)
		}
	}
	sum := parseDecimal("0")
	for range 10 {
		sum = sum.add(parseDecimal("0.1"))
	}
	if sum.compare(parseDecimal("1")) != 0 {
		t.Error("ten times 0.1 is not 1")
	}
}

// A small file must not take the time or the memory of a big one.
func TestHugeExponents(t *testing.T) {
	start := time.Now()
	d := Parse([]byte("# texttables=1\n# table name=t\n# column name=a type=double min=1e-999999999 max=1e999999999\n# agg-sum a=1\n# agg-max a=1e999999999\n# order columns=a\na\n1e999999998\n1e-999999998\n1\n"))
	if !d.OK() || time.Since(start) > 2*time.Second {
		t.Error(d.Error, time.Since(start))
	}
}

func TestParseType(t *testing.T) {
	for _, s := range []string{"int", "decimal(12,2)", "string(5)", "datetime(3)", "string[]"} {
		if typ, ok := ParseType(s); !ok || typ.String() != s {
			t.Errorf("%s: %v %v", s, typ, ok)
		}
	}
	for _, s := range []string{"", "integer", "int(3)", "decimal(2,3)", "string[][]", "Int"} {
		if typ, ok := ParseType(s); ok {
			t.Errorf("%s is %v", s, typ)
		}
	}
}
