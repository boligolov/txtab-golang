package txtab

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The extensions on top of the core: constraints, formats, analytics, sizes, links. An extension reports, and adds
// Parsed of a column, Links and Aggregates of a table; it never changes the records.

type column struct {
	*Column
	typ *simple // nil: none
	// hasValues is false when the column is not in the data, or the data was not read.
	hasValues bool
	format    *format // nil: none
	separator string
	skipEmpty bool // with parse-as the empty values count as nulls
}

func newColumn(t *Table, c *Column, f *format) *column {
	out := &column{Column: c, format: f, hasValues: t.Read && t.Width >= 0 && c.Position >= 0}
	if f != nil {
		out.typ, out.separator, out.skipEmpty = f.typ, c.Attrs.Get("separator"), f.typ != nil
	}
	if out.typ == nil {
		out.typ = simpleOf(&c.Attrs)
	}
	return out
}

// skips says whether a value counts as a null.
func (c *column) skips(v Value) bool { return v.Null || c.skipEmpty && v.Text == "" }

// each goes through the values that are not null, until one of them gives false.
func (c *column) each(t *Table, f func(string) bool) bool {
	if c.hasValues {
		for _, r := range t.Records {
			if v := r[c.Position]; !c.skips(v) && !f(v.Text) {
				return false
			}
		}
	}
	return true
}

func (c *column) split(v string) []string {
	if c.separator == "" {
		return []string{v}
	}
	return strings.Split(v, c.separator)
}

// read gives a value to compare; false when it cannot be read.
func (c *column) read(s string) (datum, bool) {
	if c.typ == nil {
		return datum{}, false
	}
	if c.format != nil {
		var ok bool
		if s, ok = c.format.read(s); !ok {
			return datum{}, false
		}
	}
	return c.typ.read(s)
}

// applyExtensions adds the results of the extensions to a file that was read.
func applyExtensions(d *Doc, names []string) {
	on := func(x string) bool { return slices.Contains(names, x) }
	if len(d.Tables) > 0 {
		for _, l := range d.extLines {
			code := "agg-misplaced"
			if l.keyword == "link" {
				code = "link-unresolved"
			}
			d.report(code, l.line, l.keyword)
		}
	}
	for _, t := range d.Tables {
		if on("links") {
			checkLinks(d, t)
		}
		var columns []*column
		for _, c := range t.Columns {
			var f *format
			if on("formats") {
				var ok bool
				if f, ok = formatOf(&c.Attrs); !ok {
					d.report("format-invalid", c.Line, c.label())
					f = nil
				}
			}
			x := newColumn(t, c, f)
			c.Parsed = x.parse(d, t)
			columns = append(columns, x)
		}
		if on("sizes") {
			checkSizes(d, t)
		}
		if on("constraints") {
			for _, c := range columns {
				checkConstraints(d, t, c)
			}
		}
		if on("analytics") {
			for _, c := range columns {
				checkAnalytics(d, t, c)
			}
			checkAggregates(d, t, columns)
		}
	}
}

func (c *column) parse(d *Doc, t *Table) []Parsed {
	if c.format == nil || !c.hasValues {
		return nil
	}
	out := make([]Parsed, len(t.Records))
	reported := false
	for i, r := range t.Records {
		out[i].Value = Null()
		v := r[c.Position]
		if c.skips(v) {
			continue
		}
		for _, x := range c.split(v.Text) {
			part := Null()
			if s, ok := c.format.read(x); ok {
				part = Text(s)
			} else if !reported {
				reported = true
				d.report("format-mismatch", c.Line, fmt.Sprintf("%s has %q", c.label(), v.Text))
			}
			if c.separator == "" {
				out[i].Value = part
			} else {
				out[i].Parts = append(out[i].Parts, part)
			}
		}
	}
	return out
}

func checkSizes(d *Doc, t *Table) {
	for k := range extensions().Get("sizes").Table.All() {
		v, ok := t.Keys.Lookup(k)
		if ok && !fits("uint", v) {
			d.report("size-invalid", t.Line, k)
		} else if ok && k == "columns" && t.Width >= 0 && t.Width != number(v) {
			d.report("columns-mismatch", t.Line, fmt.Sprintf("columns=%s, found %d", v, t.Width))
		}
	}
	for _, c := range t.Columns {
		v, ok := c.Attrs.Lookup("max-value-length")
		if ok && !fits("uint", v) {
			d.report("size-invalid", c.Line, c.label())
			continue
		}
		if !ok || c.Position < 0 || !t.Read || t.Width < 0 {
			continue
		}
		longest := 0
		for _, r := range t.Records {
			longest = max(longest, utf8.RuneCountInString(r[c.Position].Text))
		}
		if longest != number(v) {
			d.report("max-value-length-mismatch", c.Line, fmt.Sprintf("%s: the longest value has %d", c.label(), longest))
		}
	}
}

// limit is the value of a constraint that makes sense.
type limit struct {
	key    string
	bound  datum
	length int
	regex  *regexp.Regexp
}

func (c *column) limit(k string, d *keyDef) (out limit, ok bool) {
	v := c.Attrs.Get(k)
	if !fitsIn("constraints", d.Kind, v) || !allowed(d.Types, c.typ) {
		return out, false
	}
	out.key = k
	switch d.Kind {
	case "bound":
		out.bound, ok = c.typ.read(v)
		return out, ok && !out.bound.nan
	case "uint":
		out.length = number(v)
		return out, true
	}
	var err error
	out.regex, err = whole(v)
	return out, err == nil
}

func checkConstraints(d *Doc, t *Table, c *column) {
	var good []limit
	for k, def := range extensions().Get("constraints").Column.All() {
		if !c.Attrs.Has(k) {
			continue
		}
		x, ok := c.limit(k, def)
		for _, low := range good {
			if low.key == def.NotLessThan && (x.bound.compare(low.bound) < 0 || x.length < low.length) {
				ok = false
			}
		}
		if !ok {
			d.report(orElse(def.Invalid, "constraint-invalid"), c.Line, k+", "+c.label())
			continue
		}
		good = append(good, x)
		if c.Limits == nil {
			c.Limits = map[string]string{}
		}
		c.Limits[k] = c.Attrs.Get(k)
	}
	for _, x := range good {
		keeps := func(v string) bool {
			switch x.key {
			case "min", "max":
				a, ok := c.read(v)
				if !ok || a.nan {
					return false
				}
				if x.key == "min" {
					return a.compare(x.bound) >= 0
				}
				return a.compare(x.bound) <= 0
			case "len-min":
				return utf8.RuneCountInString(v) >= x.length
			case "len-max":
				return utf8.RuneCountInString(v) <= x.length
			}
			return x.regex.MatchString(v)
		}
		c.each(t, func(v string) bool {
			for _, part := range c.split(v) {
				if !keeps(part) {
					d.report("constraint-violation", c.Line, fmt.Sprintf("%s, %s has %q", x.key, c.label(), part))
					return false
				}
			}
			return true
		})
	}
}

func checkAnalytics(d *Doc, t *Table, c *column) {
	for k, def := range extensions().Get("analytics").Column.All() {
		v, ok := c.Attrs.Lookup(k)
		if !ok {
			continue
		}
		if !fitsIn("analytics", def.Kind, v) {
			d.report(orElse(def.Invalid, "analytics-invalid"), c.Line, k+"="+v)
			continue
		}
		if k != "order" {
			continue
		}
		typed := c.typ != nil && (c.typ.isTime() || c.typ.isNumber())
		var last *datum
		sorted := c.each(t, func(s string) bool {
			next, ok := datum{text: s}, true
			if typed {
				next, ok = c.read(s)
			}
			if !ok || next.nan {
				return ok
			}
			order := 0
			if last != nil {
				order = last.compare(next)
			}
			last = &next
			return order == 0 || (order > 0) == (v == "desc")
		})
		if !sorted {
			d.report("order-mismatch", c.Line, c.label())
		}
	}
}

func checkAggregates(d *Doc, t *Table, columns []*column) {
	var found Map[extLine]
	for _, l := range t.extLines {
		name, ok := strings.CutPrefix(l.keyword, "agg-")
		if !ok {
			continue
		}
		if _, known := aggregates()[name]; !known {
			d.report("agg-unknown", l.line, l.keyword)
			continue
		}
		if found.Has(name) {
			d.report("agg-duplicate", l.line, l.keyword)
		}
		found.Set(name, l)
	}
	at := map[int]*column{}
	for _, c := range columns {
		if c.hasValues {
			at[c.Position] = c
		}
	}
	for name, l := range found.All() {
		cells, err := splitLine(l.payload, t.Delim, t.Quote, 0)
		if err != nil {
			d.report("analytics-invalid", l.line, l.keyword)
			continue
		}
		if t.Width < 0 {
			continue
		}
		claims, ok := claimsOf(aggregates()[name], cells, t.Width, at)
		if !ok {
			d.report("analytics-invalid", l.line, l.keyword)
			continue
		}
		t.Aggregates.Set(name, cells)
		if !t.Read {
			continue
		}
		for p, cell := range cells {
			claim, ok := claims[p]
			c := at[p]
			if !ok || name == "avg" || name == "sum" && c.typ.isFloat() {
				continue
			}
			if is, ok := aggregate(t, name, p, c); !ok || claim.nan || is != claim {
				d.report("agg-mismatch", l.line, l.keyword+": not "+cell)
				break
			}
		}
	}
}

// claimsOf reads the values of an aggregate line in the types of their results; false when the line makes no sense.
func claimsOf(def aggregateDef, cells []string, width int, at map[int]*column) (map[int]datum, bool) {
	out := map[int]datum{}
	for p, s := range cells {
		if p >= width {
			return nil, false
		}
		if s == "" {
			continue
		}
		var typ *simple
		if c := at[p]; c != nil {
			typ = c.typ
		}
		if !allowed(def.Types, typ) {
			return nil, false
		}
		switch def.Result {
		case "uint":
			typ = simpleNamed("long")
		case "number":
			typ = simpleNamed("double")
		}
		claim, ok := typ.read(s)
		if !ok || def.Result == "uint" && claim.number.negative {
			return nil, false
		}
		out[p] = claim
	}
	return out, true
}

// aggregate computes what a line claims; false when there is nothing to compute from, or a value cannot be read.
func aggregate(t *Table, name string, p int, c *column) (datum, bool) {
	some, distinct := 0, map[string]bool{}
	var out *datum
	for _, r := range t.Records {
		v := r[p]
		if v.Null {
			continue
		}
		some++
		switch name {
		case "count-nonnull", "count-null":
			continue
		case "count-distinct":
			distinct[v.Text] = true
			continue
		}
		x, ok := c.read(v.Text)
		switch {
		case !ok:
			return datum{}, false
		case x.nan:
		case out == nil:
			out = &x
		case name == "sum":
			out.number = out.number.add(x.number)
		case name == "min" && x.compare(*out) < 0, name == "max" && x.compare(*out) > 0:
			out = &x
		}
	}
	count := func(n int) (datum, bool) { return datum{number: decimalOf(n)}, true }
	switch name {
	case "count-nonnull":
		return count(some)
	case "count-null":
		return count(len(t.Records) - some)
	case "count-distinct":
		return count(len(distinct))
	}
	if out == nil {
		return datum{}, false
	}
	return *out, true
}

func isURL(s string) bool { return fitsIn("links", "link-url", s) }

func linkKeys() *Map[*keyDef] { return &extensions().Get("links").Lines["link"].Keys }

var placeholder = regexp.MustCompile(`\{\{|\{([^{}]+)\}`)

// template is link= of a column: literal texts, and columns between them.
type template struct {
	texts     []string // one more than positions
	positions []int
}

// newTemplate is false when a placeholder names no column.
func newTemplate(s string, t *Table, c *Column) (out template, ok bool) {
	text := ""
	for {
		m := placeholder.FindStringSubmatchIndex(s)
		if m == nil {
			out.texts = append(out.texts, text+s)
			return out, true
		}
		text += s[:m[0]]
		if m[2] < 0 {
			text += "{"
		} else {
			p := c.Position
			if name := s[m[2]:m[3]]; name != "$" {
				if p, ok = t.address(name); !ok {
					return out, false
				}
			}
			out.texts, out.positions = append(out.texts, text), append(out.positions, p)
			text = ""
		}
		s = s[m[1]:]
	}
}

func (x *template) url(r Record) Value {
	for _, p := range x.positions {
		if p < 0 || r[p].Text == "" {
			return Null()
		}
	}
	if len(x.positions) == 1 && x.texts[0] == "" && x.texts[1] == "" {
		return r[x.positions[0]] // the value is the URL
	}
	var out strings.Builder
	for i, s := range x.texts {
		out.WriteString(s)
		if i < len(x.positions) {
			percentEncode(&out, r[x.positions[i]].Text)
		}
	}
	return Text(out.String())
}

func percentEncode(out *strings.Builder, v string) {
	for _, b := range []byte(v) {
		if isDigit(b) || 'a' <= b|0x20 && b|0x20 <= 'z' || strings.IndexByte("-._~", b) >= 0 {
			out.WriteByte(b)
		} else {
			fmt.Fprintf(out, "%%%02X", b)
		}
	}
}

func checkLinks(d *Doc, t *Table) {
	var order []int
	urls := map[int][]Value{}
	for _, c := range t.Columns {
		s, ok := c.Attrs.Lookup("link")
		if !ok {
			continue
		}
		if !fitsIn("links", "url-template", s) {
			d.report("link-invalid", c.Line, s)
			continue
		}
		if !t.Read || t.Width < 0 {
			continue
		}
		x, ok := newTemplate(s, t, c)
		if !ok {
			d.report("link-invalid", c.Line, s)
			continue
		}
		if c.Position < 0 {
			continue
		}
		made, reported := make([]Value, len(t.Records)), false
		for i, r := range t.Records {
			made[i] = x.url(r)
			if !made[i].Null && !isURL(made[i].Text) {
				if !reported {
					d.report("link-unsafe", c.Line, made[i].Text)
				}
				made[i], reported = Null(), true
			}
		}
		urls[c.Position] = made
		order = append(order, c.Position)
	}
	seen := map[[2]int]bool{}
	for _, l := range t.extLines {
		if l.keyword != "link" {
			continue
		}
		keys, url, again := leading(l.payload, linkKeys())
		for range again {
			d.report("key-duplicate", l.line, l.payload)
		}
		if !keys.Has("col") || keys.Has("row") == keys.Has("key") || url == "" || strings.Contains(url, " ") {
			d.report("link-invalid", l.line, l.payload)
			continue
		}
		safe := isURL(url)
		if !safe {
			d.report("link-unsafe", l.line, l.payload)
		}
		if !t.Read {
			continue
		}
		row := -1
		if r, ok := keys.Lookup("row"); ok {
			row = index(r, len(t.Records))
		} else {
			row = t.find(keys.Values("key"))
		}
		p, _ := t.address(keys.Get("col"))
		if row < 0 || p < 0 {
			d.report("link-unresolved", l.line, l.payload)
			continue
		}
		if seen[[2]int{p, row}] {
			d.report("link-duplicate", l.line, l.payload)
		}
		seen[[2]int{p, row}] = true
		if urls[p] == nil {
			urls[p] = slices.Repeat([]Value{Null()}, len(t.Records))
			order = append(order, p)
		}
		urls[p][row] = Null()
		if safe {
			urls[p][row] = Text(url)
		}
	}
	for _, p := range order {
		name := strconv.Itoa(p)
		if c := t.ColumnAt(p); c != nil && c.Name() != "" {
			name = c.Name()
		} else if t.HeaderCells != nil {
			name = t.HeaderCells[p]
		}
		t.Links.Set(name, urls[p])
	}
}
