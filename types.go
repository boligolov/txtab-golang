package txtab

import (
	"encoding/base64"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Type is type= of a column: decimal(12,2), string(40)[]. It comes from [ParseType] or [Column.Type]. Types can be
// compared with ==.
type Type struct {
	// Name without the size and [].
	Name string
	// Sized: a size is written, and those of the numbers below that belong to the type count.
	Sized bool
	// Length is the characters of a string, or the bytes of a binary.
	Length int
	// Precision is the digits of a decimal in all, Scale those after the point.
	Precision, Scale int
	// Fraction is the digits of the fraction of a second.
	Fraction int
	// Array: a JSON array of such values.
	Array bool

	def *typeDef
}

// ParseType is false when the text is not a type of the specification.
func ParseType(text string) (Type, bool) {
	v := core()
	if !v.Kinds["type"].Pattern.MatchString(text) {
		return Type{}, false
	}
	text, array := strings.CutSuffix(text, "[]")
	name, sizes, sized := strings.Cut(strings.TrimSuffix(text, ")"), "(")
	t := Type{Name: name, Sized: sized, Array: array, def: v.Types[name]}
	if t.def == nil {
		return Type{}, false
	}
	if !sized {
		return t, true
	}
	given := strings.Split(sizes, ",")
	if len(given) > len(t.def.Params) {
		return Type{}, false
	}
	for i, p := range t.def.Params {
		d := v.TypeParams[p]
		n := d.Default
		if i < len(given) {
			n = number(given[i])
		}
		if n < d.Min || d.Max != nil && n > *d.Max || d.NotAbove != "" && n > *t.slot(d.NotAbove) {
			return Type{}, false
		}
		*t.slot(p) = n
	}
	return t, true
}

func typeOf(a *Attrs) (Type, bool) {
	text, ok := a.Lookup("type")
	if !ok {
		return Type{}, false
	}
	return ParseType(text)
}

func (t *Type) slot(param string) *int {
	switch param {
	case "length":
		return &t.Length
	case "precision":
		return &t.Precision
	case "scale":
		return &t.Scale
	}
	return &t.Fraction
}

// param is false when the type has no such size.
func (t Type) param(name string) (int, bool) {
	if !t.Sized || !slices.Contains(t.def.Params, name) {
		return 0, false
	}
	return *t.slot(name), true
}

func (t Type) String() string {
	out := t.Name
	if t.Sized {
		var sizes []string
		for _, p := range t.def.Params {
			sizes = append(sizes, strconv.Itoa(*t.slot(p)))
		}
		out += "(" + strings.Join(sizes, ",") + ")"
	}
	if t.Array {
		out += "[]"
	}
	return out
}

// element is the type of one element of an array.
func (t Type) element() Type {
	t.Array = false
	return t
}

func (t Type) isInteger() bool { return t.def.integer }

func (t Type) isFloat() bool { return t.Name == "float" || t.Name == "double" }

func (t Type) isNumber() bool { return t.isInteger() || t.Name == "decimal" || t.isFloat() }

// hasEmpty says whether the empty text is a value.
func (t Type) hasEmpty() bool { return t.def.Empty && !t.Array }

// Fits says whether a value that is not null fits the type. The attributes are those of the column: unsigned, true and
// false count.
func (t Type) Fits(a *Attrs, v string) bool { return t.fitter(a)(v) }

// fitter is Fits for many values of a column.
func (t Type) fitter(a *Attrs) func(string) bool {
	one := t.fitterOfOne(a)
	if !t.Array {
		return one
	}
	return func(v string) bool {
		all, ok := elements(v)
		return ok && !slices.ContainsFunc(all, func(raw string) bool { return !t.fitsElement(raw, one) })
	}
}

func (t Type) fitsElement(raw string, one func(string) bool) bool {
	if raw == "null" || t.Name == "json" {
		return true
	}
	if raw[0] != '"' {
		if t.Name == "boolean" {
			return raw == "true" || raw == "false"
		}
		return t.isNumber() && (raw[0] == '-' || isDigit(raw[0])) && one(raw)
	}
	s, ok := jsonString(raw)
	if !ok || t.Name == "boolean" {
		return false
	}
	return (!t.isNumber() || s == "NaN" || s == "Infinity" || s == "-Infinity") && one(s)
}

func (t Type) fitterOfOne(a *Attrs) func(string) bool {
	switch {
	case t.Name == "boolean":
		yes, no := t.tokens(a)
		return func(v string) bool { return slices.Contains(yes, v) || slices.Contains(no, v) }
	case t.Name == "json":
		return func(v string) bool { return json.Valid([]byte(v)) }
	case t.isInteger():
		unsigned := a.Flag("unsigned")
		return func(v string) bool { return t.matches(v) && t.inRange(unsigned, v) }
	}
	return func(v string) bool { return t.matches(v) && t.fitsSize(v) }
}

// matches says whether a value has the form of the type.
func (t Type) matches(v string) bool {
	switch {
	case t.isInteger():
		return isInteger(v)
	case t.Name == "decimal":
		return isDecimal(v)
	}
	return t.def.Pattern == nil || t.def.Pattern.MatchString(v)
}

// The two most frequent patterns of core.json by hand: a regular expression takes ten times as long. A test compares them.
func isInteger(v string) bool {
	v = strings.TrimPrefix(v, "-")
	return v != "" && strings.TrimLeft(v, "0123456789") == ""
}

func isDecimal(v string) bool {
	whole, part, point := strings.Cut(v, ".")
	return isInteger(whole) && (!point || isDigits(part))
}

func isDigits(v string) bool { return v != "" && strings.TrimLeft(v, "0123456789") == "" }

func isDigit(b byte) bool { return '0' <= b && b <= '9' }

func (t Type) fitsSize(v string) bool {
	switch t.Name {
	case "date", "datetime", "datetimetz":
		if _, ok := days(v); !ok {
			return false
		}
	}
	if !t.Sized {
		return true
	}
	switch t.Name {
	case "string":
		return utf8.RuneCountInString(v) <= t.Length
	case "binary":
		return len(v)/4*3-strings.Count(v, "=") <= t.Length
	case "decimal":
		whole, part, _ := strings.Cut(strings.TrimPrefix(v, "-"), ".")
		return len(strings.TrimLeft(whole, "0")) <= t.Precision-t.Scale && len(strings.TrimRight(part, "0")) <= t.Scale
	}
	_, fraction, _ := strings.Cut(v, ".")
	if i := strings.IndexAny(fraction, "Z+-"); i >= 0 {
		fraction = fraction[:i]
	}
	return len(strings.TrimRight(fraction, "0")) <= t.Fraction
}

// inRange says whether an integer is one of the type.
func (t Type) inRange(unsigned bool, v string) bool {
	digits, negative := strings.CutPrefix(v, "-")
	n, err := strconv.ParseUint(digits, 10, 64)
	switch {
	case err != nil:
		return false
	case unsigned && negative:
		return n == 0
	case unsigned:
		return n <= t.def.unsigned
	case negative:
		return n <= t.def.below
	}
	return n <= t.def.above
}

// tokens of a boolean column: its own, or those of the type.
func (t Type) tokens(a *Attrs) (yes, no []string) {
	yes, no = t.def.True, t.def.False
	if a.Has("true") {
		yes = a.Values("true")
	}
	if a.Has("false") {
		no = a.Values("false")
	}
	return yes, no
}

// elements of a JSON array, each as it is written: 1.50 stays 1.50. False when it is not one.
func elements(v string) ([]string, bool) {
	var all []json.RawMessage
	if !strings.HasPrefix(strings.TrimLeft(v, " \t\r\n"), "[") || json.Unmarshal([]byte(v), &all) != nil {
		return nil, false
	}
	out := make([]string, len(all))
	for i, x := range all {
		out[i] = string(x)
	}
	return out, true
}

// jsonString reads a JSON string. False when it is none, or when it has half of a surrogate pair, which is no text.
func jsonString(raw string) (string, bool) {
	var s string
	if raw[0] != '"' || json.Unmarshal([]byte(raw), &s) != nil {
		return "", false
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' {
			continue
		}
		i++
		if raw[i] != 'u' {
			continue
		}
		unit := func(at int) uint64 {
			if at+6 > len(raw) || raw[at:at+2] != `\u` {
				return 0
			}
			n, _ := strconv.ParseUint(raw[at+2:at+6], 16, 32)
			return n
		}
		if n := unit(i - 1); n>>10 == 0xD800>>10 && unit(i+5)>>10 == 0xDC00>>10 {
			i += 6
		} else if n>>11 == 0xD800>>11 {
			return "", false
		}
		i += 4
	}
	return s, true
}

// fromBase64 is false when the text is not Base64 with padding.
func fromBase64(v string) ([]byte, bool) {
	if !core().Types["binary"].Pattern.MatchString(v) {
		return nil, false
	}
	out, err := base64.StdEncoding.DecodeString(v)
	return out, err == nil
}

const day = 24 * 60 * 60

// days since 1970-01-01 of a text that starts with a date; false when there is no such day.
func days(v string) (int64, bool) {
	if len(v) < 10 {
		return 0, false
	}
	y, err1 := strconv.Atoi(v[:4])
	m, err2 := strconv.Atoi(v[5:7])
	d, err3 := strconv.Atoi(v[8:10])
	if err1 != nil || err2 != nil || err3 != nil || y < 1 {
		return 0, false
	}
	t := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
	return t.Unix() / day, t.Day() == d && int(t.Month()) == m
}

// seconds since 1970-01-01T00:00 and the digits of the fraction, of a datetime or datetimetz that fits its type.
func seconds(v string) (n int64, fraction string, ok bool) {
	n, ok = days(v)
	if !ok || len(v) < 16 {
		return 0, "", false
	}
	clock, zone := v[11:], ""
	if i := strings.IndexAny(clock, "Z+-"); i >= 0 {
		clock, zone = clock[:i], clock[i:]
	}
	clock, fraction, _ = strings.Cut(clock, ".")
	count := func(s string) (sum int64) {
		unit := int64(3600)
		for x := range strings.SplitSeq(s, ":") {
			sum += int64(number(x)) * unit
			unit /= 60
		}
		return sum
	}
	n = n*day + count(clock)
	if zone != "" && zone != "Z" {
		if offset := count(zone[1:]); zone[0] == '+' {
			n -= offset
		} else {
			n += offset
		}
	}
	return n, fraction, true
}
