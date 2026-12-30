package txtab

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"iter"
	"maps"
	"math"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// A description becomes CREATE TABLE by the rules of the specification: data/ddl.json. This only writes SQL and never
// runs any. Nothing is dropped silently: what a database cannot do is in Notes of a Script.

type rules struct {
	Name    string
	Quote   [2]string
	NameMax *struct {
		Length int
		In     string
	} `json:"name_max"`
	NotInNames string `json:"not_in_names"`
	Types      map[string]typeRules
	Literals   struct {
		Boolean          [2]string
		String           string
		BackslashDoubled bool   `json:"backslash_doubled"`
		SpecialNumbers   string `json:"special_numbers"`
		Date             string
		DateTime         string
		Separator        string
		DateTimeTZ       string
		Offset           string
		Binary           string
		Array            string
	}
	DefaultBy            map[string]string `json:"default_by"`
	DefaultInParentheses *prefix           `json:"default_in_parentheses"`
	Identity             struct {
		Column         string
		OnlyPrimaryKey bool `json:"only_primary_key"`
		Types          map[string]string
		Before         []string
		BeforeData     []string `json:"before_data"`
		AfterData      []string `json:"after_data"`
		Key            string
		Note           string
	}
	Comments struct {
		InTable  string `json:"in_table"`
		InColumn string `json:"in_column"`
		Table    string
		Column   string
		Note     string
	}
	AfterTable string                             `json:"after_table"`
	NotNull    *struct{ Nullable, Except string } `json:"not_null"`
	Keys       struct {
		PrimaryKey         string `json:"primary_key"`
		Unique             string
		ForeignKey         string `json:"foreign_key"`
		Index              string
		Check              string
		OnDelete           []string                        `json:"on_delete"`
		OnDeleteNotOn      []string                        `json:"on_delete_not_on"`
		OneCascadePath     bool                            `json:"one_cascade_path"`
		CheckNamed         bool                            `json:"check_named"`
		ForeignKeyNamed    bool                            `json:"foreign_key_named"`
		OneIndexPerColumns bool                            `json:"one_index_per_columns"`
		NotInKeys          *pattern                        `json:"not_in_keys"`
		MaxBytes           *struct{ Total, Character int } `json:"max_bytes"`
	}
	Warnings []string
}

// typeRules are tried in order.
type typeRules []typeRule

type typeRule struct {
	SQL  string
	With []string
	Max  map[string]int
	Key  bool
	Note string
}

// UnmarshalJSON reads SQL, a rule, or a list of rules.
func (t *typeRules) UnmarshalJSON(data []byte) error {
	switch data[0] {
	case '[':
		return json.Unmarshal(data, (*[]typeRule)(t))
	case '{':
		*t = make(typeRules, 1)
		return json.Unmarshal(data, &(*t)[0])
	}
	*t = make(typeRules, 1)
	return json.Unmarshal(data, &(*t)[0].SQL)
}

// prefix is a regular expression for the beginning of a string.
type prefix struct{ *regexp.Regexp }

func (p *prefix) UnmarshalJSON(data []byte) (err error) {
	var s string
	if err = json.Unmarshal(data, &s); err == nil {
		p.Regexp, err = regexp.Compile(`\A(?:` + s + `)`)
	}
	return err
}

var dialects = sync.OnceValue(func() *Map[*rules] {
	return &read[struct{ Dialects Map[*rules] }](ddlJSON).Dialects
})

func rulesFor(dialect string) (*rules, error) {
	if r := dialects().Get(baseOf(dialect)); r != nil {
		return r, nil
	}
	return nil, refuse("no rules for %s; there are rules for %s", dialect, strings.Join(Dialects(), ", "))
}

// Dialects gives the databases there are rules for.
func Dialects() []string { return dialects().Keys() }

// QuoteName puts a name in quotes as a database wants it.
func QuoteName(dialect, name string) (string, error) {
	r, err := rulesFor(dialect)
	if err != nil {
		return "", err
	}
	return r.quote(name)
}

// QuoteText makes a literal of a text.
func QuoteText(dialect, text string) (string, error) {
	r, err := rulesFor(dialect)
	if err != nil {
		return "", err
	}
	return r.text(text), nil
}

// Script is everything that makes the tables of a file in a database. It comes from [Doc.Script].
type Script struct {
	Dialect string
	// Before has the statements before the data: what the file has for it, then the tables.
	Before []string
	// After has those after the data: counters, comments, indexes, foreign keys, and what the file has for it.
	After []string
	// Notes say what the database cannot do, and what was assumed.
	Notes []string
	// Order has the names of the tables in the order to fill them.
	Order []string

	doc *Doc
}

type ddlColumn struct {
	name     string
	position int
	typ      Type
	attrs    *Attrs
	choices  []string
	// sqlTypes: dialect, type
	sqlTypes map[string]string
	required bool
	unsigned bool
	identity bool
	start    string // the number of the next record, when the records are known
}

type ddlTable struct {
	*Table
	columns     []*ddlColumn
	unique      [][]string
	foreignKeys []*ForeignKey
	notes       []string
}

func (t *ddlTable) note(format string, args ...any) {
	t.notes = append(t.notes, fmt.Sprintf(format, args...))
}

func (t *ddlTable) column(name string) *ddlColumn {
	for _, c := range t.columns {
		if c.name == name {
			return c
		}
	}
	return nil
}

// needs says whether a column has no nulls.
func (t *ddlTable) needs(c *ddlColumn) bool {
	return c.required || slices.Contains(t.PrimaryKey, c.name)
}

// full says whether no column of a key has nulls.
func (t *ddlTable) full(key []string) bool {
	return !slices.ContainsFunc(key, func(n string) bool {
		c := t.column(n)
		return !slices.Contains(t.PrimaryKey, n) && (c == nil || !c.required)
	})
}

// newDDLTable takes a table of a file with its columns in the order of the data.
func newDDLTable(t *Table) *ddlTable {
	out := &ddlTable{Table: t}
	text, _ := ParseType("string")
	for _, c := range t.Columns {
		a := &c.Attrs
		x := &ddlColumn{
			name: orElse(c.Name(), "column_"+a.Get("index")), position: cmp.Or(c.Position+1, c.index+1, math.MaxInt) - 1, attrs: a,
			sqlTypes: map[string]string{}, required: a.Flag("required"), unsigned: a.Flag("unsigned"), identity: a.Flag("identity"),
		}
		var ok bool
		if x.typ, ok = c.Type(); !ok {
			x.typ = text
			out.note("%s: no type: taken for a text", x.name)
		}
		if e, ok := a.Lookup("enum"); ok {
			x.choices = strings.Split(e, "|")
		}
		for _, s := range a.Values("sql-type") {
			dialect, typ, _ := strings.Cut(s, " ")
			x.sqlTypes[baseOf(dialect)] = strings.TrimSpace(typ)
		}
		if x.identity && t.Read {
			x.start = nextNumber(t, c.Position)
		}
		if a.Flag("unique") {
			out.unique = append(out.unique, []string{x.name})
		}
		out.columns = append(out.columns, x)
	}
	out.unique = slices.Concat(t.Unique, out.unique)
	for p := range t.Width {
		if t.ColumnAt(p) != nil {
			continue
		}
		name := ""
		if t.HeaderCells != nil {
			name = t.HeaderCells[p]
		}
		name = orElse(name, fmt.Sprintf("column_%d", p))
		out.note("%s: not described: taken for a text", name)
		out.columns = append(out.columns, &ddlColumn{name: name, position: p, typ: text, attrs: new(Attrs)})
	}
	slices.SortStableFunc(out.columns, func(a, b *ddlColumn) int { return cmp.Compare(a.position, b.position) })
	for _, f := range t.ForeignKeys {
		own := *f
		own.OnDelete = strings.ReplaceAll(f.OnDelete, "-", " ")
		out.foreignKeys = append(out.foreignKeys, &own)
	}
	return out
}

// nextNumber is the number after the largest one of a column.
func nextNumber(t *Table, position int) string {
	last := new(big.Int)
	if position >= 0 {
		for _, r := range t.Records {
			if n, ok := new(big.Int).SetString(r[position].Text, 10); ok && n.Cmp(last) > 0 {
				last = n
			}
		}
	}
	return last.Add(last, big.NewInt(1)).String()
}

var place = regexp.MustCompile(`\{[a-z_]+\}`)

// fill puts values into {name} places.
func fill(template string, values map[string]string) string {
	return place.ReplaceAllStringFunc(template, func(m string) string {
		if v, ok := values[m[1:len(m)-1]]; ok {
			return v
		}
		return m
	})
}

func (r *rules) quote(n string) (string, error) {
	if m := r.NameMax; m != nil {
		size := len(n)
		if m.In != "bytes" {
			size = utf8.RuneCountInString(n)
		}
		if size > m.Length {
			return "", refuse("%s: the name is too long: %s", r.Name, n)
		}
	}
	if strings.ContainsAny(n, r.NotInNames) {
		return "", refuse("%s: a name cannot have %s: %s", r.Name, r.NotInNames, n)
	}
	return r.Quote[0] + strings.ReplaceAll(n, r.Quote[1], r.Quote[1]+r.Quote[1]) + r.Quote[1], nil
}

func (r *rules) quoteAll(names []string) (string, error) {
	out := make([]string, len(names))
	for i, n := range names {
		var err error
		if out[i], err = r.quote(n); err != nil {
			return "", err
		}
	}
	return strings.Join(out, ", "), nil
}

func (r *rules) text(s string) string {
	if r.Literals.BackslashDoubled {
		s = strings.ReplaceAll(s, `\`, `\\`)
	}
	return strings.ReplaceAll(r.Literals.String, "{}", strings.ReplaceAll(s, "'", "''"))
}

// sqlType gives the type of a column; note gets what is lost.
func (r *rules) sqlType(c *ddlColumn, typ Type, db string, key bool, note func(string)) (string, error) {
	if own := c.sqlTypes[db]; own != "" {
		return own, nil
	}
	if typ.Array {
		rule := r.Types["array"]
		if len(rule) == 0 {
			return "", refuse("%s: no arrays in %s", c.name, db)
		}
		if rule[0].Note != "" {
			note(rule[0].Note)
		}
		if !strings.Contains(rule[0].SQL, "{type}") {
			return rule[0].SQL, nil
		}
		one, err := r.sqlType(c, typ.element(), db, false, note)
		return strings.ReplaceAll(rule[0].SQL, "{type}", one), err
	}
	name := typ.Name
	if c.unsigned && typ.isInteger() {
		name += " unsigned"
	}
	for _, rule := range r.Types[name] {
		if rule.fits(typ) && (!rule.Key || key) {
			if rule.Note != "" {
				note(rule.Note)
			}
			sizes := map[string]string{}
			for _, k := range []string{"length", "precision", "scale", "fraction"} {
				if n, ok := typ.param(k); ok {
					sizes[k] = strconv.Itoa(n)
				}
			}
			return fill(rule.SQL, sizes), nil
		}
	}
	return "", refuse("%s: no type for %s in %s", c.name, typ, db)
}

func (rule *typeRule) fits(typ Type) bool {
	for _, k := range rule.With {
		if _, ok := typ.param(k); !ok {
			return false
		}
	}
	for k, top := range rule.Max {
		if n, ok := typ.param(k); ok && n > top {
			return false
		}
	}
	return true
}

// value makes a literal of a value that is not null.
func (r *rules) value(v string, c *ddlColumn, typ Type, db string) (string, error) {
	lit := &r.Literals
	put := func(template, v string) (string, error) { return strings.ReplaceAll(template, "{}", v), nil }
	wrong := refuse("%s: %q is not a %s", c.name, v, typ)
	if typ.Array {
		if lit.Array == "json" {
			return r.text(v), nil
		}
		return r.array(v, c, typ, db, wrong)
	}
	switch {
	case typ.isFloat() && (v == "NaN" || strings.HasSuffix(v, "Infinity")):
		if lit.SpecialNumbers == "" {
			return "", refuse("%s has no %s", r.Name, v)
		}
		return strings.ReplaceAll(lit.SpecialNumbers, "{}", v), nil
	case typ.isFloat() && db == "oracle":
		return "to_binary_double('" + v + "')", nil
	case typ.isNumber():
		return v, nil
	}
	switch typ.Name {
	case "boolean":
		if yes, _ := typ.tokens(c.attrs); slices.Contains(yes, v) {
			return lit.Boolean[0], nil
		}
		return lit.Boolean[1], nil
	case "date":
		return put(lit.Date, v)
	case "datetime":
		return put(lit.DateTime, strings.Replace(v, "T", lit.Separator, 1))
	case "datetimetz":
		n, fraction, ok := seconds(v)
		if !ok {
			return "", wrong
		}
		t := time.Unix(n, 0).UTC()
		s := fmt.Sprintf("%04d-%02d-%02d%s%s", t.Year(), t.Month(), t.Day(), lit.Separator, t.Format("15:04:05"))
		if fraction != "" {
			s += "." + fraction
		}
		switch lit.Offset {
		case "utc, left out":
		case "+00:00":
			s += "+00:00"
		default:
			s += " +00:00"
		}
		return put(lit.DateTimeTZ, s)
	case "binary":
		data, ok := fromBase64(v)
		if !ok {
			return "", wrong
		}
		return put(lit.Binary, hex.EncodeToString(data))
	}
	return r.text(v), nil
}

var arrayEscapes = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

// array makes a literal of an array, in a database that has them.
func (r *rules) array(v string, c *ddlColumn, typ Type, db string, wrong error) (string, error) {
	all, ok := elements(v)
	if !ok {
		return "", wrong
	}
	braces := r.Literals.Array == "{}"
	for i, x := range all {
		if x == "null" {
			all[i] = "NULL"
			continue
		}
		if x[0] == '"' && typ.Name != "json" {
			if x, ok = jsonString(x); !ok {
				return "", wrong
			}
		}
		if !braces {
			one, err := r.value(x, c, typ.element(), db)
			if err != nil {
				return "", err
			}
			all[i] = one
			continue
		}
		if typ.Name == "binary" {
			data, ok := fromBase64(x)
			if !ok {
				return "", wrong
			}
			x = `\x` + hex.EncodeToString(data)
		}
		all[i] = `"` + arrayEscapes.Replace(x) + `"`
	}
	if braces {
		return r.text("{" + strings.Join(all, ",") + "}"), nil
	}
	return "[" + strings.Join(all, ",") + "]", nil
}

// short makes a generated name that fits every database.
func short(name string) string {
	if len(name) <= 60 {
		return name
	}
	sum := sha256.Sum256([]byte(name))
	return shorten(name) + "_" + hex.EncodeToString(sum[:4])
}

const targetFirst = "in_table, target first"

func sameColumns(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

func contains(all [][]string, x []string) bool {
	return slices.ContainsFunc(all, func(y []string) bool { return slices.Equal(x, y) })
}

// ordered gives the tables in the order to create them, with the foreign keys the database can have. own: tables made
// by other SQL.
func (r *rules) ordered(all []*ddlTable, own map[string]bool) []*ddlTable {
	k := &r.Keys
	if k.ForeignKey == "none" {
		return all
	}
	keys := map[string][][]string{}
	reach := map[string]map[string]bool{} // from which tables on delete goes to which
	left := map[string]bool{}
	for _, t := range all {
		some := [][]string{t.PrimaryKey}
		for _, u := range t.unique {
			if k.Unique != "index where not null" || t.full(u) {
				some = append(some, u)
			}
		}
		keys[t.Name], reach[t.Name], left[t.Name] = some, map[string]bool{t.Name: true}, true
	}
	var done []*ddlTable
	for todo := slices.Clone(all); len(todo) > 0; {
		next := 0
		if k.ForeignKey == targetFirst {
			next = max(0, slices.IndexFunc(todo, func(t *ddlTable) bool {
				return !slices.ContainsFunc(t.foreignKeys, func(f *ForeignKey) bool { return f.Table != t.Name && left[f.Table] })
			}))
		}
		t := todo[next]
		todo = slices.Delete(todo, next, next+1)
		var good []*ForeignKey
		for _, f := range t.foreignKeys {
			if to, ok := keys[f.Table]; ok && !own[f.Table] {
				i := slices.IndexFunc(to, func(key []string) bool { return sameColumns(key, f.Target) })
				if i < 0 {
					t.note("the foreign key to %s is left out: its target is no key", f.Table)
					continue
				}
				pairs := map[string]string{} // the last one, when a column is there twice
				for j, n := range f.Target {
					pairs[n] = f.Columns[j]
				}
				f.Target, f.Columns = to[i], nil
				for _, n := range to[i] {
					f.Columns = append(f.Columns, pairs[n])
				}
			}
			if k.ForeignKey == targetFirst && f.Table != t.Name && left[f.Table] {
				t.note("the foreign key to %s is left out: it closes a circle", f.Table)
				continue
			}
			r.checkOnDelete(t, f, reach)
			good = append(good, f)
		}
		t.foreignKeys = good
		delete(left, t.Name)
		done = append(done, t)
	}
	return done
}

// checkOnDelete takes out what the database does not allow.
func (r *rules) checkOnDelete(t *ddlTable, f *ForeignKey, reach map[string]map[string]bool) {
	act := strings.ReplaceAll(f.OnDelete, " ", "-")
	if !slices.Contains(r.Keys.OnDelete, act) {
		return
	}
	some := func(is func(*ddlColumn) bool) bool {
		return slices.ContainsFunc(f.Columns, func(n string) bool { c := t.column(n); return c != nil && is(c) })
	}
	refused := slices.ContainsFunc(r.Keys.OnDeleteNotOn, func(what string) bool {
		switch what {
		case "identity":
			return some(func(c *ddlColumn) bool { return c.identity })
		case "set-null: required":
			return act == "set-null" && some(t.needs)
		}
		return act == "set-default" && some(func(c *ddlColumn) bool {
			return t.needs(c) && !c.attrs.Has("default") && !c.attrs.Has("default-by")
		})
	})
	if refused {
		t.note("no on delete %s from %s: the database does not allow it for these columns", f.OnDelete, f.Table)
		f.OnDelete = ""
		return
	}
	if !r.Keys.OneCascadePath {
		return
	}
	below := maps.Clone(reach[t.Name])
	for _, to := range reach {
		if !to[f.Table] {
			continue
		}
		for n := range below {
			if to[n] {
				t.note("no on delete %s from %s: the database allows one path", f.OnDelete, f.Table)
				f.OnDelete = ""
				return
			}
		}
	}
	for _, to := range reach {
		if to[f.Table] {
			maps.Copy(to, below)
		}
	}
}

// creation makes the statements of one table.
type creation struct {
	*ddlTable
	rules *rules
	db    string
	sql   map[string]string // types of the columns
	err   error             // the first one

	table, tableText  string // in quotes
	pk                []string
	uniques, indexes  [][]string
	pkDone            bool
	lines, extra      []string
	before, after     []string
	foreignKeysOfTail []string
}

func (c *creation) quote(name string) string {
	s, err := c.rules.quote(name)
	c.err = cmp.Or(c.err, err)
	return s
}

func (c *creation) quoteAll(names []string) string {
	s, err := c.rules.quoteAll(names)
	c.err = cmp.Or(c.err, err)
	return s
}

func (c *creation) value(v string, x *ddlColumn) string {
	s, err := c.rules.value(v, x, x.typ, c.db)
	c.err = cmp.Or(c.err, err)
	return s
}

func (c *creation) sqlType(x *ddlColumn, note func(string)) string {
	key := len(x.choices) > 0 || slices.Contains(c.PrimaryKey, x.name)
	for _, set := range slices.Concat(c.unique, c.Index) {
		key = key || slices.Contains(set, x.name)
	}
	for _, f := range c.foreignKeys {
		key = key || slices.Contains(f.Columns, x.name)
	}
	s, err := c.rules.sqlType(x, x.typ, c.db, key, note)
	c.err = cmp.Or(c.err, err)
	return s
}

var (
	sqlLength   = regexp.MustCompile(`\A(varchar|varbinary|char|binary)\((\d+)\)`)
	sqlFraction = regexp.MustCompile(`\((\d)\)`)
)

// fitsKey says whether the database can have a key on some columns.
func (c *creation) fitsKey(names []string) bool {
	k, size := &c.rules.Keys, 0
	for _, n := range names {
		typ, ok := c.sql[n]
		if !ok {
			continue
		}
		if k.NotInKeys != nil && k.NotInKeys.MatchString(typ) {
			c.note("a key on %s is left out: its type cannot be in a key", strings.Join(names, ","))
			return false
		}
		if k.MaxBytes == nil {
			continue
		}
		bytes := 8
		if m := sqlLength.FindStringSubmatch(typ); m != nil {
			bytes = min(number(m[2]), 1<<40)
			if strings.HasSuffix(m[1], "char") {
				bytes *= k.MaxBytes.Character
			}
		}
		size += bytes
	}
	if k.MaxBytes != nil && size > k.MaxBytes.Total {
		c.note("a key on %s is left out: it is longer than %d bytes", strings.Join(names, ","), k.MaxBytes.Total)
		return false
	}
	return true
}

func (r *rules) create(t *ddlTable, db string) (*creation, error) {
	c := &creation{ddlTable: t, rules: r, db: db, sql: map[string]string{}}
	c.table, c.tableText = c.quote(t.Name), r.text(t.Name)
	if s := t.Keys.Get("schema"); s != "" {
		c.note("schema %s is not used: the table goes where the connection points", s)
	}
	for _, x := range t.columns {
		c.sql[x.name] = c.sqlType(x, func(string) {})
	}
	if c.err != nil {
		return nil, c.err
	}
	c.chooseKeys()
	for _, x := range t.columns {
		c.column(x)
	}
	c.lines = append(c.lines, c.extra...)
	c.keys()
	end := strings.ReplaceAll(r.AfterTable, "{key}", "tuple()")
	if len(c.pk) > 0 {
		end = strings.ReplaceAll(r.AfterTable, "{key}", "("+c.quoteAll(c.pk)+")")
	}
	if d := t.Keys.Get("description"); d != "" {
		end += c.comment(r.Comments.InTable, r.Comments.Table, map[string]string{"table": c.table, "table_text": c.tableText, "text": r.text(d)})
	}
	c.before = append(c.before, "create table "+c.table+" (\n  "+strings.Join(c.lines, ",\n  ")+"\n)"+end)
	return c, c.err
}

// comment gives a comment inside the table; one outside goes after the data.
func (c *creation) comment(inside, outside string, values map[string]string) string {
	if inside != "" {
		return fill(inside, values)
	}
	if outside != "" {
		c.after = append(c.after, fill(outside, values))
	} else if n := c.rules.Comments.Note; n != "" {
		c.note("%s", n)
	}
	return ""
}

func (c *creation) chooseKeys() {
	if len(c.PrimaryKey) > 0 && c.fitsKey(c.PrimaryKey) {
		c.pk = c.PrimaryKey
	}
	for _, u := range c.unique {
		if c.fitsKey(u) && !slices.Equal(u, c.pk) && !contains(c.uniques, u) {
			c.uniques = append(c.uniques, u)
		}
	}
	for _, x := range c.Index {
		repeated := c.rules.Keys.OneIndexPerColumns && (slices.Equal(x, c.pk) || contains(c.uniques, x) || contains(c.indexes, x))
		if c.fitsKey(x) && !repeated {
			c.indexes = append(c.indexes, x)
		}
	}
	c.foreignKeys = slices.DeleteFunc(c.foreignKeys, func(f *ForeignKey) bool { return !c.fitsKey(f.Columns) })
}

func (c *creation) column(x *ddlColumn) {
	r, onlyKey := c.rules, slices.Equal(c.pk, []string{x.name})
	name, needed := c.quote(x.name), c.needs(x)
	typ := c.sqlType(x, func(n string) { c.note("%s: %s", x.name, n) })
	if t, ok := r.Identity.Types[typ]; ok && x.identity {
		typ = t
	}
	values := map[string]string{"table": c.table, "name": name, "type": typ, "table_text": c.tableText, "name_text": r.text(x.name)}
	if n := r.NotNull; n != nil && !needed && !strings.HasPrefix(typ, n.Except) {
		typ = strings.ReplaceAll(n.Nullable, "{type}", typ)
	}
	line := name + " " + typ
	if x.identity {
		if r.Identity.Column == "" || r.Identity.OnlyPrimaryKey && !onlyKey {
			c.note("%s: %s", x.name, orElse(r.Identity.Note, "no numbering of new records outside the primary key"))
		} else {
			line = c.identity(x, values)
		}
	}
	if by, ok := x.attrs.Lookup("default-by"); ok {
		if d, ok := r.DefaultBy[by]; ok {
			fraction := "0"
			if m := sqlFraction.FindStringSubmatch(typ); m != nil {
				fraction = m[1]
			}
			line += " default " + strings.ReplaceAll(d, "{fraction}", fraction)
		} else {
			c.note("%s: no default for %s", x.name, by)
		}
	} else if v, ok := defaultOf(x.attrs); ok {
		v = c.value(v, x)
		if p := r.DefaultInParentheses; p != nil && p.MatchString(typ) {
			v = "(" + v + ")"
		}
		line += " default " + v
	}
	if needed && r.NotNull == nil && !(c.pkDone && onlyKey) {
		line += " not null"
	}
	if _, own := x.sqlTypes[c.db]; len(x.choices) > 0 && !own && !x.typ.Array {
		line += c.check(x, name)
	}
	if d := x.attrs.Get("description"); d != "" {
		values["text"] = r.text(d)
		line += c.comment(r.Comments.InColumn, r.Comments.Column, values)
	}
	c.lines = append(c.lines, line)
}

// identity gives the line of a column that the database numbers.
func (c *creation) identity(x *ddlColumn, values map[string]string) string {
	i := &c.rules.Identity
	values = maps.Clone(values)
	values["sequence"] = c.quote(short("seq_" + c.Name + "_" + x.name))
	values["sequence_text"] = c.rules.text(values["sequence"])
	for _, s := range i.Before {
		start := ""
		if x.start != "" && strings.HasPrefix(s, "create sequence") {
			start = " start with " + x.start
		}
		c.before = append(c.before, fill(s, values)+start)
	}
	c.pkDone = c.pkDone || i.OnlyPrimaryKey
	for _, s := range i.AfterData {
		if !strings.Contains(s, "identity_insert") {
			c.after = append(c.after, fill(s, values))
		}
	}
	leads := func(key []string) bool { return len(key) > 0 && key[0] == x.name }
	if i.Key != "" && !leads(c.pk) && !slices.ContainsFunc(c.uniques, leads) {
		c.extra = append(c.extra, fill(i.Key, values))
	}
	if i.Note != "" && x.start == "" {
		c.note("%s: %s", x.name, i.Note)
	}
	return fill(i.Column, values)
}

// check allows only the values of enum.
func (c *creation) check(x *ddlColumn, name string) string {
	var all []string
	for _, v := range x.choices {
		if x.typ.isInteger() {
			all = append(all, c.value(v, x))
		} else {
			all = append(all, c.rules.text(v))
		}
	}
	check := name + " in (" + strings.Join(all, ", ") + ")"
	own := func() string { return c.quote(short("ck_" + c.Name + "_" + x.name)) }
	if c.rules.Keys.Check != "in_table" {
		c.after = append(c.after, "alter table "+c.table+" add constraint "+own()+" check "+check)
		return ""
	}
	if c.rules.Keys.CheckNamed {
		return " constraint " + own() + " check (" + check + ")"
	}
	return " check (" + check + ")"
}

func (c *creation) keys() {
	k := &c.rules.Keys
	generated := func(kind string, i int) string { return c.quote(short(fmt.Sprintf("%s_%s_%d", kind, c.Name, i))) }
	if len(c.pk) > 0 && k.PrimaryKey == "none" {
		c.note("the primary key is not checked")
	} else if len(c.pk) > 0 && !c.pkDone {
		c.lines = append(c.lines, "primary key ("+c.quoteAll(c.pk)+")")
	}
	for i, u := range c.uniques {
		names := c.quoteAll(u)
		full := !slices.ContainsFunc(u, func(n string) bool {
			x := c.ddlTable.column(n)
			return !slices.Contains(c.pk, n) && (x == nil || !x.required)
		})
		switch {
		case k.Unique == "none":
			c.note("no unique keys")
		case k.Unique == "ok" || full:
			c.lines = append(c.lines, "unique ("+names+")")
		default: // nulls would count as equal
			var some []string
			for _, n := range u {
				some = append(some, c.quote(n)+" is not null")
			}
			c.after = append(c.after, fmt.Sprintf("create unique index %s on %s (%s) where %s", generated("uq", i), c.table, names, strings.Join(some, " and ")))
		}
	}
	for i, x := range c.indexes {
		if k.Index == "none" {
			c.note("no indexes")
		} else {
			c.after = append(c.after, fmt.Sprintf("create index %s on %s (%s)", generated("ix", i), c.table, c.quoteAll(x)))
		}
	}
	for i, f := range c.foreignKeys {
		if k.ForeignKey == "none" {
			c.note("no foreign keys")
			continue
		}
		q := fmt.Sprintf("foreign key (%s) references %s (%s)", c.quoteAll(f.Columns), c.quote(f.Table), c.quoteAll(f.Target))
		if f.OnDelete != "" && f.OnDelete != "no action" {
			if slices.Contains(k.OnDelete, strings.ReplaceAll(f.OnDelete, " ", "-")) {
				q += " on delete " + f.OnDelete
			} else {
				c.note("no on delete %s", f.OnDelete)
			}
		}
		switch {
		case strings.HasPrefix(k.ForeignKey, "in_table"):
			c.lines = append(c.lines, q)
		case k.ForeignKeyNamed:
			c.foreignKeysOfTail = append(c.foreignKeysOfTail, "alter table "+c.table+" add constraint "+generated("fk", i)+" "+q)
		default:
			c.foreignKeysOfTail = append(c.foreignKeysOfTail, "alter table "+c.table+" add "+q)
		}
	}
}

// MatchesDialect says whether SQL written for a dialect is meant for a target. Versions count when both have one.
func MatchesDialect(written, target string) bool {
	a, b := strings.TrimPrefix(written[len(baseOf(written)):], "-"), strings.TrimPrefix(target[len(baseOf(target)):], "-")
	return baseOf(written) == baseOf(target) && (a == "" || b == "" || a == b)
}

// SQLFor gives the SQL written in the file for a database, in the order to run it: sql-pre-data, sql-post-data, then the
// queries of sql-dql, which are no part of loading. With keywords, only these lines. Scripts are read; nothing is run.
func (d *Doc) SQLFor(dialect string, keywords ...string) ([]string, error) {
	var out []string
	for _, k := range []string{"sql-pre-data", "sql-post-data", "sql-dql"} {
		if len(keywords) > 0 && !slices.Contains(keywords, k) {
			continue
		}
		for _, s := range d.SQL {
			if s.Keyword != k || !MatchesDialect(s.Dialect, dialect) {
				continue
			}
			text, err := d.statement(s)
			if err != nil {
				return nil, err
			}
			out = append(out, text)
		}
	}
	return out, nil
}

// statement gives the SQL of a line, or of the script it names.
func (d *Doc) statement(s *SQL) (string, error) {
	if s.Script == "" {
		return s.Statement, nil
	}
	data, err := d.ReadFile(s.Script)
	if err != nil {
		return "", refuse("line %d: the script %s cannot be read", s.Line, s.Script)
	}
	text, ok := mainText(data)
	if !ok {
		return "", refuse("line %d: the script %s is not UTF-8", s.Line, s.Script)
	}
	return strings.TrimSpace(text), nil
}

var createTable = regexp.MustCompile(`(?i)\Acreate\s+table\b`)

// Script makes the tables of a file in a database: postgres, mysql, or with a version, postgres-17. What the file has
// for this database takes its place: a CREATE TABLE of a person wins over a generated one. The error is an [*Error].
func (d *Doc) Script(dialect string) (*Script, error) {
	r, err := rulesFor(dialect)
	if err != nil {
		return nil, err
	}
	out := &Script{Dialect: dialect, doc: d}
	own, last := map[int][]string{}, []string(nil)
	for _, s := range d.SQL {
		if s.Keyword == "sql-dql" || !MatchesDialect(s.Dialect, dialect) {
			continue
		}
		sql, err := d.statement(s)
		if err != nil {
			return nil, err
		}
		sql = strings.TrimRight(sql, "; \n")
		switch {
		case s.Keyword == "sql-post-data":
			last = append(last, sql)
		case s.Table >= 0 && createTable.MatchString(sql):
			own[s.Table] = append(own[s.Table], sql)
		default:
			out.Before = append(out.Before, sql)
		}
	}
	var all []*ddlTable
	made := map[string]bool{}
	var unnamed []string
	for _, t := range d.Tables {
		sql, ok := own[t.Position]
		if t.Name != "" {
			all = append(all, newDDLTable(t))
			made[t.Name] = ok
		} else if ok {
			unnamed = append(unnamed, sql...)
		} else {
			return nil, refuse("table %d has no name: write # table name=…", t.Position)
		}
	}
	var foreignKeys []string
	for _, t := range r.ordered(all, made) {
		out.Order = append(out.Order, t.Name)
		if made[t.Name] {
			out.Before = append(out.Before, own[t.Position]...)
			out.Notes = append(out.Notes, t.Name+": made by the SQL in the file")
			continue
		}
		c, err := r.create(t, baseOf(dialect))
		if err != nil {
			return nil, err
		}
		out.Before = append(out.Before, c.before...)
		out.After = append(out.After, c.after...)
		foreignKeys = append(foreignKeys, c.foreignKeysOfTail...)
		slices.Sort(t.notes)
		for _, n := range slices.Compact(t.notes) {
			out.Notes = append(out.Notes, t.Name+": "+n)
		}
	}
	out.Before = append(out.Before, unnamed...)
	out.After = slices.Concat(out.After, foreignKeys, last)
	out.Notes = append(out.Notes, r.Warnings...)
	return out, nil
}

// Records, and bytes, of one INSERT.
const (
	insertRows  = 500
	insertBytes = 500_000
)

// Statements goes through all the SQL that makes the tables and fills them, in the order to run it, without the
// semicolons. One of them may be a script of the file, with several statements. After an error there are no more.
func (s *Script) Statements() iter.Seq2[string, error] {
	return func(yield func(string, error) bool) {
		r, err := rulesFor(s.Dialect)
		if err != nil || s.doc == nil {
			yield("", cmp.Or(err, refuse("a script that is not of Doc.Script")))
			return
		}
		for _, t := range s.doc.Tables {
			if t.Name == "" { // the SQL of the file makes it, but under which name
				yield("", refuse("the data of table %d has nowhere to go: write # table name=…", t.Position))
				return
			}
		}
		each := func(q string) bool { return yield(q, nil) }
		all := func(some []string) bool { return !slices.ContainsFunc(some, func(q string) bool { return !each(q) }) }
		if db := baseOf(s.Dialect); db == "mysql" || db == "mariadb" {
			// moments are written in UTC without saying so; a 0 stays a 0 in a numbered column; 0000-00-00 comes back as it was
			if !each("set time_zone = '+00:00'") || !each("set sql_mode = 'STRICT_ALL_TABLES,NO_AUTO_VALUE_ON_ZERO'") {
				return
			}
		}
		if !all(s.Before) {
			return
		}
		for _, n := range s.Order {
			t := s.doc.Table(n)
			if t == nil {
				continue
			}
			goOn, err := r.insert(t, baseOf(s.Dialect), each)
			if err != nil {
				yield("", err)
				return
			}
			if !goOn {
				return
			}
		}
		all(s.After)
	}
}

// insert fills a table; false when each does not want more.
func (r *rules) insert(t *Table, db string, each func(string) bool) (bool, error) {
	if !t.Read {
		return false, refuse("%s: the data in %s cannot be read", t.Name, t.Reference)
	}
	if len(t.Records) == 0 {
		return true, nil
	}
	table, err := r.quote(t.Name)
	if err != nil {
		return false, err
	}
	columns := newDDLTable(t).columns
	columns = slices.DeleteFunc(columns, func(c *ddlColumn) bool { return c.position >= t.Width })
	numbered := false
	var list []string
	for _, c := range columns {
		numbered = numbered || c.identity
		list = append(list, c.name)
	}
	names, err := r.quoteAll(list)
	if err != nil {
		return false, err
	}
	switches := func(all []string) bool {
		for _, q := range all {
			if numbered && strings.Contains(q, "identity_insert") && !each(fill(q, map[string]string{"table": table})) {
				return false
			}
		}
		return true
	}
	if !switches(r.Identity.BeforeData) {
		return false, nil
	}
	groups := [][]Record{t.Records}
	if r.Keys.ForeignKey == targetFirst {
		groups = t.levels()
	}
	head := "insert into " + table + " (" + names + ") values\n"
	for _, group := range groups {
		var sql strings.Builder
		sql.WriteString(head)
		count := 0
		for _, record := range group {
			row := "("
			for i, c := range columns {
				if i > 0 {
					row += ", "
				}
				s := "NULL"
				if v := record[c.position]; !v.Null {
					if s, err = r.value(v.Text, c, c.typ, db); err != nil {
						return false, err
					}
				}
				row += s
			}
			row += ")"
			if count == insertRows || count > 0 && sql.Len()+len(row) > insertBytes {
				if !each(sql.String()) {
					return false, nil
				}
				sql.Reset()
				sql.WriteString(head)
				count = 0
			}
			if count > 0 {
				sql.WriteString(",\n")
			}
			sql.WriteString(row)
			count++
		}
		if !each(sql.String()) {
			return false, nil
		}
	}
	return switches(r.Identity.AfterData), nil
}

// levels gives the records in groups: those that refer to records of the same table come in a later group than these.
func (t *Table) levels() [][]Record {
	type link struct{ from, to []int }
	var links []link
	for _, f := range t.ForeignKeys {
		from, ok1 := t.positions(f.Columns)
		to, ok2 := t.positions(f.Target)
		if f.Table == t.Name && ok1 && ok2 {
			links = append(links, link{from, to})
		}
	}
	if len(links) == 0 {
		return [][]Record{t.Records}
	}
	var out [][]Record
	left := t.Records
	for len(left) > 0 {
		there := make([]map[string]bool, len(links))
		for i, l := range links {
			there[i] = map[string]bool{}
			for _, r := range left {
				if k, ok := keyOf(r, l.to); ok {
					there[i][k] = true
				}
			}
		}
		var ready, later []Record
		for _, r := range left {
			waits := false
			for i, l := range links {
				k, ok := keyOf(r, l.from)
				waits = waits || ok && there[i][k]
			}
			if waits {
				later = append(later, r)
			} else {
				ready = append(ready, r)
			}
		}
		if len(ready) == 0 {
			return append(out, left) // a circle: the database will say so
		}
		out, left = append(out, ready), later
	}
	return out
}
