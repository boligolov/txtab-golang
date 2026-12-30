package txtab

import (
	_ "embed"
	"encoding/json"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

// The vocabularies of the specification. The code is driven by them.
var (
	//go:embed data/core.json
	coreJSON []byte
	//go:embed data/extensions.json
	extensionsJSON []byte
	//go:embed data/ddl.json
	ddlJSON []byte
)

type vocabulary struct {
	File struct {
		RecognizedBy   string  `json:"recognized_by"`
		KeywordPattern pattern `json:"keyword_pattern"`
		CustomPrefix   string  `json:"custom_prefix"`
	}
	Native    dialectDef
	Described dialectDef
	Names     struct {
		Delim  Map[char]
		Quote  Map[char]
		Escape Map[map[string]string]
	}
	Kinds map[string]*kindDef
	Lines map[string]*lineDef
	SQL   struct {
		DialectPattern pattern `json:"dialect_pattern"`
		Dialects       map[string]string
		ScriptKey      string `json:"script_key"`
	}
	Types      map[string]*typeDef
	TypeParams map[string]paramDef `json:"type_params"`
	Codes      map[string]codeDef
}

type dialectDef struct {
	Delim, Quote  string
	DelimSuspects []string `json:"delim_suspects"`
	// suspects are the characters of DelimSuspects.
	suspects string
}

// kindDef says which values a key may have.
type kindDef struct {
	OneOf          []string `json:"one_of"`
	Pattern        *pattern
	Ordered        bool
	BaseNames      string `json:"base_names"`
	Names          string
	MaxChars       int       `json:"max_chars"`
	ExcludedChars  []string  `json:"excluded_chars"`
	UnsafePatterns []pattern `json:"unsafe_patterns"`
	UTF8Labels     []string  `json:"utf8_labels"`
}

type lineDef struct {
	UnknownKey    string   `json:"unknown_key"`
	MisplacedKeys []string `json:"misplaced_keys"`
	Keys          Map[*keyDef]
	// DialectKeys end with a SQL dialect; here is what is before it.
	DialectKeys Map[*keyDef] `json:"dialect_keys"`
	Known       json.RawMessage
}

// keyDef is a key of a line, or an attribute of a column.
type keyDef struct {
	Kind        string
	List        bool
	Invalid     string
	Unsafe      string
	OnlyWith    string `json:"only_with"`
	Excludes    []string
	Types       []string
	NotLessThan string `json:"not_less_than"`
	Default     string
}

type typeDef struct {
	Pattern     *pattern
	Params      []string
	Empty       bool
	Min, Max    string
	UnsignedMax string   `json:"unsigned_max"`
	True, False []string // the tokens of boolean
	integer     bool
	below       uint64 // the size of Min
	above       uint64
	unsigned    uint64
}

type paramDef struct {
	Min      int
	Max      *int
	NotAbove string `json:"not_above"`
	Default  int
}

type codeDef struct{ Severity, Verify string }

type extensionDef struct {
	Kinds  map[string]*kindDef
	Tokens Map[struct {
		Part, Pattern string
	}]
	Table, Column Map[*keyDef]
	Lines         map[string]*lineDef
	Codes         map[string]codeDef
}

type aggregateDef struct {
	Types  []string
	Result string
}

// pattern is a regular expression that has to match the whole string.
type pattern struct{ *regexp.Regexp }

func (p *pattern) UnmarshalJSON(data []byte) (err error) {
	var s string
	if err = json.Unmarshal(data, &s); err == nil {
		p.Regexp, err = whole(s)
	}
	return err
}

func whole(p string) (*regexp.Regexp, error) {
	if _, err := regexp.Compile(p); err != nil { // on its own first: "a)(b" is wrong, "(?:a)(b)" is not
		return nil, err
	}
	return regexp.Compile(`\A(?:` + p + `)\z`)
}

// char is a character; 0 is none.
type char rune

func (c *char) UnmarshalJSON(data []byte) error {
	var s string
	err := json.Unmarshal(data, &s)
	*c = 0
	if s != "" {
		*c = char(first(s))
	}
	return err
}

// first is the first character of a text.
func first(s string) rune {
	r, _ := utf8.DecodeRuneInString(s)
	return r
}

func read[T any](data []byte) *T {
	out := new(T)
	if err := json.Unmarshal(data, out); err != nil {
		panic("txtab: a vocabulary: " + err.Error())
	}
	return out
}

var core = sync.OnceValue(func() *vocabulary {
	v := read[vocabulary](coreJSON)
	v.Native.suspects = strings.Join(v.Native.DelimSuspects, "")
	for _, t := range v.Types {
		if t.UnsignedMax == "" {
			continue
		}
		t.integer = true
		t.below, _ = strconv.ParseUint(strings.TrimPrefix(t.Min, "-"), 10, 64)
		t.above, _ = strconv.ParseUint(t.Max, 10, 64)
		t.unsigned, _ = strconv.ParseUint(t.UnsignedMax, 10, 64)
	}
	return v
})

var extensions = sync.OnceValue(func() *Map[*extensionDef] {
	return &read[struct{ Extensions Map[*extensionDef] }](extensionsJSON).Extensions
})

var aggregates = sync.OnceValue(func() map[string]aggregateDef {
	return *read[map[string]aggregateDef](extensions().Get("analytics").Lines["agg-*"].Known)
})

func codeOf(code string) codeDef {
	if d, ok := core().Codes[code]; ok {
		return d
	}
	for _, x := range extensions().All() {
		if d, ok := x.Codes[code]; ok {
			return d
		}
	}
	panic("txtab: not a code of the specification: " + code)
}

func isList(line, key string) bool {
	d := core().Lines[line].key(key)
	return d != nil && d.List
}

// key says what core.json has about a key of a line; nil: it is not known.
func (l *lineDef) key(key string) *keyDef {
	if d := l.Keys.Get(key); d != nil {
		return d
	}
	for start, d := range l.DialectKeys.All() {
		if dialect, ok := strings.CutPrefix(key, start); ok && isDialect(dialect) {
			return d
		}
	}
	return nil
}

// isDialect says whether s is written like a SQL dialect. It may be one that is not known.
func isDialect(s string) bool { return core().SQL.DialectPattern.MatchString(s) }

// dialectOfType gives the dialect at the end of a key such as sql-type-postgres-17.
func dialectOfType(key string) (string, bool) {
	dialect, ok := strings.CutPrefix(key, sqlType)
	return dialect, ok && isDialect(dialect)
}

// sqlType begins a key that ends with a dialect.
const sqlType = "sql-type-"

func isCustom(key string) bool { return strings.HasPrefix(key, core().File.CustomPrefix) }

func (k *kindDef) fits(v string) bool {
	if k.OneOf != nil {
		return slices.Contains(k.OneOf, v)
	}
	if k.Pattern != nil && !k.Pattern.MatchString(v) {
		return false
	}
	if k.Ordered {
		a, b := pageRange(v)
		return a <= b
	}
	if k.BaseNames != "" {
		_, ok := ParseType(v)
		return ok
	}
	if k.Names != "" {
		names, known := &core().Names, false
		switch k.Names[strings.LastIndexByte(k.Names, '/')+1:] {
		case "delim":
			known = names.Delim.Has(v)
		case "quote":
			known = names.Quote.Has(v)
		default:
			known = names.Escape.Has(v)
		}
		n := utf8.RuneCountInString(v)
		return known || 0 < n && n <= k.MaxChars && !slices.Contains(k.ExcludedChars, v)
	}
	return true
}

func fits(kind, v string) bool { return core().Kinds[kind].fits(v) }

// fitsIn is the same for a kind that an extension may have added.
func fitsIn(extension, kind, v string) bool {
	if k := extensions().Get(extension).Kinds[kind]; k != nil {
		return k.fits(v)
	}
	return fits(kind, v)
}

// pageRange reads "0-99".
func pageRange(v string) (first, last int) {
	a, b, _ := strings.Cut(v, "-")
	return number(a), number(b)
}

// number reads digits; what is too large for the machine is the largest there is.
func number(v string) int {
	n, err := strconv.Atoi(v)
	if err != nil {
		return math.MaxInt
	}
	return n
}

// index reads a zero-based index below n; -1 when it is not one.
func index(v string, n int) int {
	if i := number(v); fits("uint", v) && i < n {
		return i
	}
	return -1
}
