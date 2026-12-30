package txtab

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

// simple is a type for the extensions: without a size, and no array.
type simple struct {
	Type
	unsigned bool
}

// simpleOf is nil for an array, or without a type.
func simpleOf(a *Attrs) *simple {
	t, ok := typeOf(a)
	if !ok || t.Array {
		return nil
	}
	return &simple{Type{Name: t.Name, def: t.def}, a.Flag("unsigned")}
}

func simpleNamed(name string) *simple {
	t, ok := ParseType(name)
	if !ok {
		return nil
	}
	return &simple{Type: t}
}

func (t *simple) isTime() bool {
	switch t.Name {
	case "date", "time", "datetime", "datetimetz":
		return true
	}
	return false
}

// allowed says whether a type is one of some. Without such a list any is, and none too.
func allowed(some []string, t *simple) bool {
	return some == nil || t != nil && slices.Contains(some, t.Name)
}

// datum is a value to compare with others of its type. Equal ones are ==.
type datum struct {
	nan      bool
	infinity int // -1, 0 or 1
	number   decimal
	seconds  int64
	text     string // or the digits of the fraction of a second, without zeros at the end
}

func (a datum) compare(b datum) int {
	return cmp.Or(cmp.Compare(a.infinity, b.infinity), a.number.compare(b.number), cmp.Compare(a.seconds, b.seconds), strings.Compare(a.text, b.text))
}

// read is false when the text does not fit the type, or the type has no order.
func (t *simple) read(s string) (datum, bool) {
	if !t.isNumber() && !t.isTime() || !t.matches(s) {
		return datum{}, false
	}
	switch s {
	case "NaN":
		return datum{nan: true}, true
	case "Infinity":
		return datum{infinity: 1}, true
	case "-Infinity":
		return datum{infinity: -1}, true
	}
	if t.isNumber() {
		return datum{number: parseDecimal(s)}, !t.isInteger() || t.inRange(t.unsigned, s)
	}
	switch t.Name {
	case "date":
		s += "T00:00"
	case "time":
		s = "1970-01-01T" + s
	}
	n, fraction, ok := seconds(s)
	return datum{seconds: n, text: strings.TrimRight(fraction, "0")}, ok
}

// format is how the texts of a column are written.
type format struct {
	typ            *simple      // nil: the text is only divided
	time           *timePattern // nil: core notation
	decimal, group rune         // of numbers
}

// timePattern is a format= of a date or a time.
type timePattern struct {
	regex     *regexp.Regexp
	parts     []string
	shortYear bool
}

var formatToken = sync.OnceValue(func() *regexp.Regexp {
	x := extensions().Get("formats")
	names := x.Tokens.Keys()
	slices.SortStableFunc(names, func(a, b string) int { return len(b) - len(a) })
	return regexp.MustCompile(`(?s)'[^']*'|` + strings.Join(names, "|") + `|.`)
})

// newTimePattern is nil when the format makes no sense for the type.
func newTimePattern(typ, text string) *timePattern {
	known := &extensions().Get("formats").Tokens
	all := formatToken().FindAllString(text, -1)
	p := &timePattern{shortYear: slices.Contains(all, "yy")}
	rx := ""
	for i, t := range all {
		token, ok := known.Lookup(t)
		if !ok {
			if t == "''" {
				t = "'"
			} else if len(t) > 1 && t[0] == '\'' {
				t = t[1 : len(t)-1]
			}
			rx += regexp.QuoteMeta(t)
			continue
		}
		if len(t) == 1 && t != "a" && i+1 < len(all) {
			// one or two digits, and then another: nobody can tell where the first ends
			next := all[i+1]
			if isDigit(next[0]) || next[0] == '\'' && isDigit(next[1]) || known.Has(next) && next != "a" && next != "XXX" {
				return nil
			}
		}
		if slices.Contains(p.parts, token.Part) {
			return nil
		}
		p.parts = append(p.parts, token.Part)
		rx += "(" + token.Pattern + ")"
	}
	var need, may []string
	if typ != "time" {
		need = append(need, "year", "month", "day")
	}
	if typ != "date" {
		need = append(need, "hour", "minute")
		may = []string{"second", "millisecond", "half"}
	}
	if typ == "datetimetz" {
		need = append(need, "offset")
	}
	has := func(part string) bool { return slices.Contains(p.parts, part) }
	for _, n := range need {
		if !has(n) {
			return nil
		}
	}
	for _, x := range p.parts {
		if !slices.Contains(need, x) && !slices.Contains(may, x) {
			return nil
		}
	}
	twelve := slices.Contains(all, "hh") || slices.Contains(all, "h")
	if has("half") != twelve || has("millisecond") && !has("second") {
		return nil
	}
	p.regex = regexp.MustCompile(`\A(?:` + rx + `)\z`)
	return p
}

// read gives the text in core notation.
func (p *timePattern) read(typ *simple, s string) (string, bool) {
	m := p.regex.FindStringSubmatch(s)
	if m == nil {
		return "", false
	}
	part := func(name string) string {
		if i := slices.Index(p.parts, name); i >= 0 {
			return m[i+1]
		}
		return ""
	}
	digits := func(name string) int {
		n, _ := strconv.Atoi(part(name))
		return n
	}
	out := ""
	if typ.Name != "time" {
		y := digits("year")
		if p.shortYear {
			if y += 1900; y < 1970 {
				y += 100
			}
		}
		out = fmt.Sprintf("%04d-%02d-%02d", y, digits("month"), digits("day"))
	}
	if typ.Name != "date" {
		h := digits("hour")
		if half := part("half"); half != "" {
			if h < 1 || h > 12 {
				return "", false
			}
			if h %= 12; strings.EqualFold(half, "pm") {
				h += 12
			}
		}
		if out != "" {
			out += "T"
		}
		out += fmt.Sprintf("%02d:%s:%s", h, part("minute"), orElse(part("second"), "00"))
		if ms := part("millisecond"); ms != "" {
			out += "." + ms
		}
		out += part("offset")
	}
	_, ok := typ.read(out)
	return out, ok
}

// formatOf gives the format of a column, nil when it has none. False: its keys make no sense.
func formatOf(a *Attrs) (*format, bool) {
	keys := &extensions().Get("formats").Column
	var typ *simple
	if name, ok := a.Lookup("parse-as"); ok {
		typ = simpleNamed(name)
	}
	any := false
	for _, k := range a.Keys() {
		d := keys.Get(k)
		if d == nil || k == "example" {
			continue
		}
		any = true
		if !fitsIn("formats", d.Kind, a.Get(k)) || d.OnlyWith != "" && !a.Has(d.OnlyWith) || !allowed(d.Types, typ) {
			return nil, false
		}
	}
	if !any {
		return nil, true
	}
	if t, ok := a.Lookup("type"); ok && t != "string" {
		return nil, false
	}
	f := &format{typ: typ}
	if typ == nil {
		return f, true
	}
	if typ.isTime() {
		if text, ok := a.Lookup("format"); ok {
			f.time = newTimePattern(typ.Name, text)
			return f, f.time != nil
		}
		return f, true
	}
	f.decimal = first(orElse(a.Get("decimal-mark"), keys.Get("decimal-mark").Default))
	if g := a.Get("group-mark"); g != "" {
		f.group = first(g)
	}
	return f, f.group != f.decimal
}

// read gives the text in core notation; false when it cannot be read.
func (f *format) read(s string) (string, bool) {
	switch {
	case f.typ == nil:
		return s, true
	case f.time != nil:
		return f.time.read(f.typ, s)
	case !f.typ.isTime():
		var ok bool
		if s, ok = f.plain(s); !ok {
			return "", false
		}
	}
	_, ok := f.typ.read(s)
	return s, ok
}

// plain gives a number without its group marks and with a point.
func (f *format) plain(s string) (string, bool) {
	head, tail, point := strings.Cut(s, string(f.decimal))
	if point && f.typ.isInteger() {
		return "", false
	}
	var out strings.Builder
	between := false // is there a digit right before, that no mark has followed yet?
	for i, c := range head {
		isGroup := f.group != 0 && c == f.group || f.group == ' ' && (c == '\u00a0' || c == '\u202f')
		next := i + utf8.RuneLen(c)
		if isGroup && between && next < len(head) && isDigit(head[next]) {
			between = false
			continue
		}
		between = '0' <= c && c <= '9'
		out.WriteRune(c)
	}
	if f.decimal != '.' && (strings.Contains(out.String(), ".") || strings.Contains(tail, ".")) {
		return "", false // a point is no mark here
	}
	if point {
		out.WriteString("." + tail)
	}
	return out.String(), true
}
