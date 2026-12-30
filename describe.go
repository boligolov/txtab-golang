package txtab

import (
	"cmp"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

var (
	guessedTypes = []string{"int", "long", "decimal", "double", "boolean", "date", "datetime", "datetimetz", "time", "uuid"}
	// guessedNulls stand for a missing value in many exports. One is taken for it only when all the other values are of
	// one type.
	guessedNulls = []string{"NULL", "null", "NA", "N/A", `\N`, "NaN", "None", "-"}
)

var (
	notInNames = regexp.MustCompile(`[^A-Za-z0-9_]+`)
	leadsZero  = regexp.MustCompile(`\A-?0[0-9]`)
)

// Identifier makes a valid name for a column or a table called name, not one of used, and adds it there.
func Identifier(name string, used map[string]bool) string {
	if !fits("identifier", name) {
		ascii := strings.Map(func(c rune) rune {
			if c >= utf8.RuneSelf {
				return -1
			}
			return c
		}, norm.NFKD.String(name))
		if name = strings.Trim(notInNames.ReplaceAllString(ascii, "_"), "_"); name == "" {
			name = "column_" + strconv.Itoa(len(used))
		} else if isDigit(name[0]) {
			name = "column_" + name
		}
	}
	out := name
	for i := 2; used[out]; i++ {
		out = name + "_" + strconv.Itoa(i)
	}
	used[out] = true
	return out
}

// guessDelim gives the delimiter with the most fields, the same number in every record of the beginning.
func guessDelim(text string) string {
	const sample = 1 << 16 // characters
	n := 0
	for i := range text {
		if n++; n > sample {
			text = text[:i]
			if end := strings.LastIndexByte(text, '\n'); end >= 0 {
				text = text[:end+1]
			}
			break
		}
	}
	best, most := "comma", 1
	for name, d := range core().Names.Delim.All() {
		width := 0
		err := csvRecords(text, rune(d), '"', func(_ int, fields []string) *Diagnostic {
			if width == 0 {
				width = len(fields)
			}
			if width != len(fields) {
				return failure("record-arity-mismatch", 0, "")
			}
			return nil
		})
		if err == nil && width > most {
			best, most = name, width
		}
	}
	return best
}

// infer gives the type and the null marker of some values, "" when there is nothing to say.
func infer(values map[string]bool) (typ, null string) {
	delete(values, "")
	if len(values) == 0 {
		return "", ""
	}
	all := slices.Collect(maps.Keys(values))
	for _, marker := range append([]string{""}, guessedNulls...) {
		if marker != "" && !values[marker] {
			continue
		}
		some := slices.DeleteFunc(slices.Clone(all), func(v string) bool { return v == marker })
		if len(some) == 0 {
			continue
		}
		every := func(f func(string) bool) bool {
			return !slices.ContainsFunc(some, func(v string) bool { return !f(v) })
		}
		if !every(func(v string) bool { return !leadsZero.MatchString(v) || strings.ContainsAny(v[1:], "-:T") }) {
			break // codes with leading zeros are not numbers
		}
		for _, name := range guessedTypes {
			if name == "boolean" && every(func(v string) bool { return v == "0" || v == "1" }) {
				continue
			}
			if t, _ := ParseType(name); every(t.fitter(new(Attrs))) {
				return name, marker
			}
		}
	}
	return "string", ""
}

// Describe gives the text of a .txtab for a CSV file next to it, called fileName: the columns, their types, the number
// of records. The CSV is not changed. The encoding is UTF-8 when it is ""; the delimiter (a character, or comma, tab,
// semicolon, pipe) is guessed when it is "".
func Describe(data []byte, fileName, encoding, delim string) (string, error) {
	label := orElse(encoding, "utf-8")
	text, known, valid, marked := decode(data, label)
	if !known {
		return "", refuse("the encoding %s is not known", label)
	}
	if !valid {
		return "", refuse("not %s: name the encoding", label)
	}
	if marked || slices.Contains(core().Kinds["encoding"].UTF8Labels, strings.ToLower(strings.TrimSpace(encoding))) {
		encoding = ""
	}
	if delim == "" {
		delim = guessDelim(text)
	}
	if !fits("delim", delim) {
		return "", refuse("%s is no delimiter", delim)
	}
	character := first(delim)
	if d, ok := core().Names.Delim.Lookup(delim); ok {
		character = rune(d)
	}
	var header []string
	var values []map[string]bool
	count := 0
	err := csvRecords(text, character, '"', func(line int, fields []string) *Diagnostic {
		if header == nil {
			header = fields
			for range fields {
				values = append(values, map[string]bool{})
			}
			return nil
		}
		if len(fields) != len(header) {
			return failure("record-arity-mismatch", line, strconv.Itoa(len(fields))+" instead of "+strconv.Itoa(len(header)))
		}
		count++
		for i, f := range fields {
			values[i][f] = true
		}
		return nil
	})
	if err != nil {
		return "", refuse("%s", err.Error())
	}
	if header == nil {
		return "", refuse("the file is empty")
	}
	if len(slices.Compact(slices.Sorted(slices.Values(header)))) != len(header) {
		return "", refuse("two columns have the same header")
	}
	stem := fileName
	if i := strings.LastIndexByte(fileName, '.'); i >= 0 {
		stem = fileName[:i]
	}
	a := NewAttrs("name", Identifier(stem, map[string]bool{}), "reference", fileName, "delim", delim)
	if encoding != "" {
		a.Set("encoding", encoding)
	}
	a.Set("rows", strconv.Itoa(count))
	table, wrong := systemLine("table", &a)
	out := []string{"# texttables=1", table}
	used := map[string]bool{}
	for i, h := range header {
		a := NewAttrs("name", Identifier(h, used))
		if h != a.Get("name") {
			a.Set("title", h)
		}
		typ, null := infer(values[i])
		if typ != "" {
			a.Set("type", typ)
		}
		if null != "" {
			a.Set("null", null)
		}
		s, err := systemLine("column", &a)
		wrong = cmp.Or(wrong, err)
		out = append(out, s)
	}
	if wrong != nil {
		return "", wrong
	}
	return strings.Join(out, "\n") + "\n", nil
}
