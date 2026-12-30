package txtab

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// block has the lines of a block that wait until the whole file is read.
type block struct {
	columns     []*Column
	foreignKeys []foreignKeyLine
	sets        []setLine
	labels      []labelLine
	meta        Map[string]
	extLines    []extLine
}

type foreignKeyLine struct {
	line    int
	columns []string
	// references is empty when it is not written.
	references, onDelete, onUpdate string
}

// setLine is a "# unique" or "# index" line.
type setLine struct {
	index   bool
	line    int
	columns []string
}

type labelLine struct {
	line                 int
	column, value, label string
}

// openTable is the table that is being read.
type openTable struct {
	*Table
	block        block
	delimWritten bool
	bound        bool
	page         *page
	afterPage    bool
}

type page struct{ last, line int }

type reading struct {
	doc        *Doc
	extensions []string
	first      Attrs // the first line
	file       block
	blocks     []block // of the tables that are finished
	names      map[string]bool
	above      []int // the record above each note, or -1
	cur        *openTable
	inData     bool
}

// parseCore reads the core. The keys and lines of the extensions are not reported as unknown.
func parseCore(data []byte, f files, extensions []string) *Doc {
	r := &reading{doc: &Doc{files: f}, extensions: extensions, names: map[string]bool{}}
	text := strings.TrimPrefix(string(data), bom)
	if !strings.HasPrefix(text, core().File.RecognizedBy) {
		return r.doc
	}
	r.doc.Recognized = true
	if err := r.read(text); err != nil {
		r.doc.Error = err
		r.doc.Diagnostics = append(r.doc.Diagnostics, err)
	}
	return r.doc
}

func (r *reading) read(text string) *Diagnostic {
	first, _, _ := strings.Cut(text, "\n")
	first = strings.TrimSuffix(first, "\r")
	if strings.ContainsFunc(first, func(c rune) bool { return c >= utf8.RuneSelf }) {
		return failure("first-line-not-ascii", 1, "")
	}
	if !utf8.ValidString(text) || strings.Contains(text, "\x00") {
		at := 0
		for i, c := range text {
			if _, n := utf8.DecodeRuneInString(text[i:]); c == 0 || c == utf8.RuneError && n == 1 {
				at = i
				break
			}
		}
		return failure("encoding-invalid-bytes", strings.Count(text[:at], "\n")+1, "")
	}
	if err := r.firstLine(first[2:]); err != nil {
		return err
	}
	line := 1
	for s := range strings.SplitSeq(strings.TrimSuffix(text, "\n"), "\n") {
		if line > 1 {
			if err := r.line(strings.TrimSuffix(s, "\r"), line); err != nil {
				return err
			}
		}
		line++
	}
	if err := r.finish(); err != nil {
		return err
	}
	r.doc.Meta, r.doc.extLines = r.file.meta, r.file.extLines
	if claim, ok := r.first.Lookup("tables"); ok && number(claim) != len(r.doc.Tables) {
		r.doc.report("tables-mismatch", 1, fmt.Sprintf("tables=%s, found %d", claim, len(r.doc.Tables)))
	}
	r.resolveKeys()
	checkPrimaryKeys(r.doc)
	checkValues(r.doc)
	r.resolveNotes()
	return nil
}

func (r *reading) firstLine(payload string) *Diagnostic {
	found, err := r.tokens("first line", payload, 1)
	if err != nil {
		return err
	}
	if r.doc.Version = found.Get("texttables"); r.doc.Version != "1" {
		r.doc.report("version-unknown", 1, r.doc.Version)
	}
	if r.first, err = r.checkKeys("first line", &found, 1); err != nil {
		return err
	}
	for k, v := range r.first.All() {
		if k != "texttables" && core().Lines["first line"].Keys.Has(k) {
			r.doc.FirstLine.Set(k, v...)
		}
	}
	return nil
}

// tokens gives the tokens of a line as keys and values; a repeated key is reported.
func (r *reading) tokens(kind, payload string, line int) (out Attrs, err *Diagnostic) {
	all, err := tokens(payload, line)
	for _, t := range all {
		if isList(kind, t.key) {
			out.Add(t.key, t.value)
			continue
		}
		if out.Has(t.key) && !isCustom(t.key) {
			r.doc.report("key-duplicate", line, t.key)
		}
		out.Set(t.key, t.value)
	}
	return out, err
}

// checkKeys gives the keys that count.
func (r *reading) checkKeys(kind string, a *Attrs, line int) (out Attrs, err *Diagnostic) {
	spec := core().Lines[kind]
	for k, all := range a.All() {
		if isCustom(k) {
			out.Set(k, all...)
			continue
		}
		if slices.Contains(spec.MisplacedKeys, k) {
			r.doc.report("key-misplaced", line, k)
			continue
		}
		d := spec.Keys.Get(k)
		if d == nil {
			if !r.knowsKey(kind, k) {
				r.doc.report(orElse(spec.UnknownKey, "key-unknown"), line, k)
			}
			out.Set(k, all...)
			continue
		}
		var good []string
		for _, v := range all {
			if fits(d.Kind, v) {
				good = append(good, v)
			}
		}
		if len(good) < len(all) {
			wrong := &Diagnostic{orElse(d.Invalid, "value-invalid"), line, k + "=" + strings.Join(all, ", ")}
			if wrong.Severity() == Fail {
				return out, wrong
			}
			r.doc.Diagnostics = append(r.doc.Diagnostics, wrong)
			if !d.List {
				good = all // kept as written
			}
		}
		if d.Unsafe != "" && unsafePath(all[0]) {
			return out, failure(d.Unsafe, line, all[0])
		}
		if d.OnlyWith != "" && !a.Has(d.OnlyWith) {
			r.doc.report("key-misplaced", line, k)
			continue
		}
		out.Set(k, good...)
	}
	return out, nil
}

// keys reads and checks a line.
func (r *reading) keys(kind, payload string, line int) (Attrs, *Diagnostic) {
	a, err := r.tokens(kind, payload, line)
	if err != nil {
		return a, err
	}
	return r.checkKeys(kind, &a, line)
}

func orElse(s, other string) string {
	if s != "" {
		return s
	}
	return other
}

func (r *reading) knowsKey(line, key string) bool {
	return slices.ContainsFunc(r.extensions, func(name string) bool {
		x := extensions().Get(name)
		return line == "table" && x.Table.Has(key) || line == "column" && x.Column.Has(key)
	})
}

func (r *reading) knowsLine(keyword string) bool {
	return slices.ContainsFunc(r.extensions, func(name string) bool {
		for k := range extensions().Get(name).Lines {
			if prefix, ok := strings.CutSuffix(k, "*"); ok && strings.HasPrefix(keyword, prefix) || keyword == k {
				return true
			}
		}
		return false
	})
}

// line reads any line but the first.
func (r *reading) line(s string, line int) *Diagnostic {
	if isSystem(s) {
		return r.systemLine(s, line)
	}
	if s == "" && !r.inData {
		return nil
	}
	if r.cur == nil {
		// the table of a file without "# table" lines: what was the file block is its block
		b := r.file
		r.file = block{meta: b.meta}
		t := &Table{Implicit: true, Header: true, Rows: -1}
		if err := r.open(t, b, line); err != nil {
			return err
		}
	}
	t := r.cur
	if t.Reference != "" {
		return failure("data-in-reference-table", line, "")
	}
	if t.Width < 0 && !t.delimWritten && !(t.Quote != 0 && first(s) == t.Quote) && !strings.ContainsRune(s, t.Delim) &&
		strings.ContainsAny(s, core().Native.suspects) {
		r.doc.report("delim-missing", line, "")
	}
	r.inData, t.afterPage = true, false
	fields, err := splitLine(s, t.Delim, t.Quote, line)
	if err != nil {
		return err
	}
	return r.record(fields, line)
}

func (r *reading) systemLine(s string, line int) *Diagnostic {
	if strings.TrimRight(s, " ") == "#" {
		return nil
	}
	kw, payload, _ := strings.Cut(s[2:], " ")
	if kw == "--" || isCustom(kw) {
		return nil
	}
	t := r.cur
	if kw == "table" {
		if r.inData && t.Implicit {
			return failure("data-in-file-block", line, "")
		}
		if f := &r.file; t == nil && len(f.columns)+len(f.foreignKeys)+len(f.sets)+len(f.labels) > 0 {
			return failure("column-in-file-block", line, "")
		}
		if err := r.finish(); err != nil {
			return err
		}
		return r.newTable(payload, line)
	}
	if t == nil {
		return r.directive(kw, payload, line)
	}
	// without a header row a page may start before the first record
	if kw == "page" && (r.inData || !t.Header && t.Reference == "") {
		r.inData = true
		return r.page(payload, line)
	}
	if r.inData && kw == "note" {
		r.note(payload, line, t.Position, len(t.Records)-1)
		return nil
	}
	afterPage := t.afterPage
	t.afterPage = false
	if r.inData && kw == "header" {
		cells, err := splitLine(payload, t.Delim, t.Quote, line)
		if err != nil {
			return err
		}
		if !afterPage || !t.Header || !slices.Equal(cells, t.HeaderCells) {
			r.doc.report("page-mismatch", line, "")
		}
		return nil
	}
	if r.inData {
		return failure("directive-after-data", line, kw)
	}
	return r.directive(kw, payload, line)
}

var labelPattern = regexp.MustCompile(`\A *col=([^ ]+) +("(?:[^"]|"")*"|[^" ][^ ]*) +([^ ].*)\z`)

// directive reads a line of the file block, or of the block of a table.
func (r *reading) directive(kw, payload string, line int) *Diagnostic {
	v := core()
	if !v.File.KeywordPattern.MatchString(kw) {
		return failure("keyword-malformed", line, kw)
	}
	b, position, header := &r.file, -1, true
	if r.cur != nil {
		b, position, header = &r.cur.block, r.cur.Position, r.cur.Header
	}
	switch kw {
	case "column":
		return r.column(payload, line, header, b)
	case "foreign-key":
		a, err := r.keys(kw, payload, line)
		if err != nil {
			return err
		}
		b.foreignKeys = append(b.foreignKeys, foreignKeyLine{line, list(&a, "columns"), a.Get("references"), a.Get("on-delete"), a.Get("on-update")})
	case "unique", "index":
		a, err := r.keys(kw, payload, line)
		if err != nil {
			return err
		}
		b.sets = append(b.sets, setLine{kw == "index", line, list(&a, "columns")})
	case "value":
		m := labelPattern.FindStringSubmatch(strings.TrimRight(payload, " "))
		if m == nil || !fits("identifier", m[1]) {
			r.doc.report("label-malformed", line, "")
			return nil
		}
		b.labels = append(b.labels, labelLine{line, m[1], bare(m[2]), m[3]})
	case "note":
		r.note(payload, line, position, -1)
	case "page", "header":
		r.doc.report("page-mismatch", line, "")
	case "sql-pre-data", "sql-post-data", "sql-dql":
		return r.sql(kw, payload, line, position)
	default:
		if key, ok := strings.CutPrefix(kw, "meta-"); ok {
			if b.meta.Has(key) {
				r.doc.report("meta-duplicate", line, key)
			}
			b.meta.Set(key, strings.Trim(payload, " \t"))
		} else if r.knowsLine(kw) {
			b.extLines = append(b.extLines, extLine{kw, payload, line})
		} else {
			r.doc.report("keyword-unknown", line, kw)
		}
	}
	return nil
}

// list reads names that are separated by commas; nil when the key is not there.
func list(a *Attrs, key string) []string {
	if v, ok := a.Lookup(key); ok {
		return strings.Split(v, ",")
	}
	return nil
}

func (r *reading) column(payload string, line int, header bool, b *block) *Diagnostic {
	a, err := r.keys("column", payload, line)
	if err != nil {
		return err
	}
	if header && !a.Has("name") {
		return failure("column-missing-name", line, "")
	}
	if !header && !a.Has("index") {
		return failure("column-missing-index", line, "")
	}
	if a.Get("type") == "boolean" {
		t, _ := typeOf(&a)
		yes, no := t.tokens(&a)
		if slices.ContainsFunc(yes, func(x string) bool { return slices.Contains(no, x) }) {
			return failure("value-invalid", line, "true and false have a token in common")
		}
	}
	keys := &core().Lines["column"].Keys
	written := func(k string) bool {
		d := keys.Get(k)
		return d != nil && a.Has(k) && !(d.Kind == "flag" && a.Get(k) == "0")
	}
	for _, k := range a.Keys() {
		if written(k) && slices.ContainsFunc(keys.Get(k).Excludes, written) {
			return failure("value-invalid", line, k+" with another default")
		}
	}
	for _, x := range a.Values("sql-type") {
		if dialect, _, _ := strings.Cut(x, " "); !isDialect(dialect) {
			r.doc.report("sql-dialect-unknown", line, x)
		}
	}
	c := &Column{Attrs: a, Line: line, Position: -1, index: -1}
	if !header {
		c.index = number(a.Get("index"))
	}
	before := len(b.columns)
	b.columns = slices.DeleteFunc(b.columns, func(o *Column) bool {
		return a.Has("name") && o.Name() == c.Name() || c.index >= 0 && o.index == c.index
	})
	if len(b.columns) < before {
		r.doc.report("column-duplicate", line, c.label())
	}
	b.columns = append(b.columns, c)
	return nil
}

func (r *reading) note(payload string, line, table, above int) {
	keys, text, again := noteOf(payload)
	for range again {
		r.doc.report("key-duplicate", line, "")
	}
	r.doc.Notes = append(r.doc.Notes, &Note{Table: table, Row: -1, Keys: keys, Text: text, Line: line})
	r.above = append(r.above, above)
}

func (r *reading) sql(kw, payload string, line, table int) *Diagnostic {
	spec := &core().SQL
	dialect, statement, _ := strings.Cut(strings.Trim(payload, " "), " ")
	statement = strings.Trim(statement, " ")
	if statement == "" || !spec.DialectPattern.MatchString(dialect) {
		r.doc.report("sql-malformed", line, "")
		return nil
	}
	s := &SQL{Table: table, Keyword: kw, Dialect: dialect, Statement: statement, Line: line}
	if strings.HasPrefix(statement, spec.ScriptKey+"=") {
		all, err := tokens(statement, line)
		if err != nil || len(all) != 1 || all[0].value == "" {
			r.doc.report("sql-malformed", line, "")
			return nil
		}
		s.Statement, s.Script = "", all[0].value
		if unsafePath(s.Script) {
			return failure("reference-escapes-dir", line, s.Script)
		}
	}
	if !isDialect(dialect) {
		r.doc.report("sql-dialect-unknown", line, dialect)
	}
	r.doc.SQL = append(r.doc.SQL, s)
	return nil
}

// baseOf gives a dialect without its version.
func baseOf(dialect string) string {
	base, _, _ := strings.Cut(dialect, "-")
	return base
}

func isDialect(name string) bool {
	_, ok := core().SQL.Dialects[baseOf(name)]
	return ok
}

func (r *reading) newTable(payload string, line int) *Diagnostic {
	keys, err := r.keys("table", payload, line)
	if err != nil {
		return err
	}
	name := keys.Get("name")
	if name != "" && r.names[name] {
		return failure("table-name-duplicate", line, name)
	}
	r.names[name] = true
	t := &Table{
		Name: name, Line: line, Position: len(r.doc.Tables), Rows: -1, Header: keys.Get("header") != "0",
		PrimaryKey: list(&keys, "primary-key"), Reference: keys.Get("reference"), Keys: keys,
	}
	if rows, ok := keys.Lookup("rows"); ok {
		t.Rows = number(rows)
	}
	return r.open(t, block{}, line)
}

// open starts a table.
func (r *reading) open(t *Table, b block, line int) *Diagnostic {
	kind := &core().Native
	if t.Reference != "" {
		kind = &core().Described
	}
	own := func(k string) (string, bool) {
		if v, ok := t.Keys.Lookup(k); ok {
			return v, true
		}
		return r.first.Lookup(k)
	}
	char := func(name string, known *Map[char]) rune {
		if c, ok := known.Lookup(name); ok {
			return rune(c)
		}
		return first(name)
	}
	delim, delimWritten := own("delim")
	if !delimWritten {
		delim = kind.Delim
	}
	quote, ok := own("quote")
	if !ok {
		quote = kind.Quote
	}
	t.Delim, t.Quote = char(delim, &core().Names.Delim), char(quote, &core().Names.Quote)
	if t.Delim == t.Quote {
		return failure("value-invalid", line, "delim equals quote")
	}
	if t.Reference != "" && !delimWritten && !strings.HasSuffix(t.Reference, "/") {
		r.doc.report("delim-missing", line, t.Reference)
	}
	t.markers = r.first.Values("null")
	if t.Keys.Has("null") {
		t.markers = t.Keys.Values("null")
	}
	t.Read, t.Width = true, -1
	r.cur, r.inData = &openTable{Table: t, block: b, delimWritten: delimWritten}, false
	return nil
}

// bind finds the described columns in the data, once the header row or the first record is known.
func (r *reading) bind(t *openTable) {
	t.bound = true
	t.Columns = t.block.columns
	taken := map[int]*Column{}
	cells := map[string]int{}
	for i, h := range t.HeaderCells {
		if _, ok := cells[h]; !ok {
			cells[h] = i
		}
	}
	for _, c := range t.Columns {
		if !t.Header {
			if t.Width < 0 || c.index < t.Width {
				c.Position = c.index
				taken[c.index] = c
			}
			continue
		}
		cell, _ := t.cellOf(c)
		at, ok := cells[cell]
		if !ok {
			continue
		}
		if taken[at] != nil {
			r.doc.report("column-duplicate", c.Line, c.label())
			continue
		}
		taken[at] = c
		c.Position = at
	}
	t.readers = make([]fieldReader, max(t.Width, 0))
	for p := range t.readers {
		reader := &t.readers[p]
		reader.nulls = slices.Clone(t.markers)
		c := taken[p]
		if c == nil {
			continue
		}
		reader.nulls = append(reader.nulls, c.Attrs.Values("null")...)
		reader.escaped = c.Attrs.Get("escape") == "backslash"
		typ, ok := c.Type()
		if !ok {
			continue
		}
		if !typ.hasEmpty() {
			reader.nulls = append(reader.nulls, "") // there is no empty number or date
		}
		if typ.Name == "boolean" && !typ.Array {
			yes, no := typ.tokens(&c.Attrs)
			reader.nulls = slices.DeleteFunc(reader.nulls, func(n string) bool { return slices.Contains(yes, n) || slices.Contains(no, n) })
		}
	}
}

// cellOf gives the text of the header cell that a column binds to, and whether it is the title.
func (t *Table) cellOf(c *Column) (string, bool) {
	if title, ok := c.Attrs.Lookup("title"); ok && !t.byName {
		return title, true
	}
	return c.Name(), false
}

func (r *reading) record(fields []string, line int) *Diagnostic {
	t := r.cur
	if t.Width < 0 {
		t.Width = len(fields)
		if t.Header {
			t.HeaderCells = slices.Clone(fields)
		}
		r.bind(t)
		if t.Header {
			return nil
		}
	}
	if len(fields) != t.Width {
		place := ""
		if t.Reference != "" {
			place = ", in " + t.Reference
		}
		return failure("record-arity-mismatch", line, fmt.Sprintf("%d instead of %d%s", len(fields), t.Width, place))
	}
	values := make(Record, len(fields))
	for i, f := range fields {
		values[i] = t.readers[i].read(f)
	}
	t.Records = append(t.Records, values)
	return nil
}

func (r *reading) page(payload string, line int) *Diagnostic {
	t := r.cur
	r.closePage(t)
	a, err := r.keys("page", payload, line)
	if err != nil {
		return err
	}
	t.afterPage = true
	rows, ok := a.Lookup("rows")
	from, to := pageRange(rows)
	if table, named := a.Lookup("table"); !ok || from != len(t.Records) || named && table != orElse(t.Name, strconv.Itoa(t.Position)) {
		r.doc.report("page-mismatch", line, "")
		return nil
	}
	t.page = &page{to, line}
	return nil
}

func (r *reading) closePage(t *openTable) {
	if p := t.page; p != nil && (p.last == math.MaxInt || p.last+1 != len(t.Records)) {
		r.doc.report("page-mismatch", p.line, "")
	}
	t.page = nil
}

func (r *reading) readReference(t *openTable) *Diagnostic {
	if slices.Contains(r.extensions, "archive") {
		records, stored, err := readColumns(r.doc, t.Table)
		for _, x := range records {
			if err == nil {
				err = r.record(x, 0)
			}
		}
		if stored || err != nil {
			return err
		}
	}
	t.Read = false
	raw, ok := openFile(r.doc.files, t.Reference)
	if !ok {
		r.doc.report("reference-not-found", t.Line, t.Reference)
		return nil
	}
	body, known, err := decodeFor(t.Table, raw)
	if err != nil {
		return err
	}
	if !known {
		r.doc.report("encoding-unsupported", t.Line, t.Keys.Get("encoding"))
		return nil
	}
	t.Read = true
	return csvRecords(body, t.Delim, t.Quote, func(line int, fields []string) *Diagnostic { return r.record(fields, line) })
}

// finish ends the table that is open, if any.
func (r *reading) finish() *Diagnostic {
	t := r.cur
	if t == nil {
		return nil
	}
	if t.Reference != "" {
		if err := r.readReference(t); err != nil {
			return err
		}
	}
	r.closePage(t)
	if !t.bound {
		r.bind(t)
	}
	if t.Read {
		for _, c := range t.Columns {
			if t.HeaderCells != nil {
				if cell, title := t.cellOf(c); !slices.Contains(t.HeaderCells, cell) {
					code := "column-name-header-mismatch"
					if title {
						code = "column-title-header-mismatch"
					}
					r.doc.report(code, c.Line, cell)
				}
			} else if t.Width >= 0 && c.index >= t.Width {
				r.doc.report("column-count-mismatch", c.Line, strconv.Itoa(c.index))
			}
		}
		if t.Rows >= 0 && t.Rows != len(t.Records) {
			r.doc.report("rows-mismatch", t.Line, fmt.Sprintf("rows=%d, records %d", t.Rows, len(t.Records)))
		}
	}
	for _, c := range t.Columns {
		if u, ok := strings.CutPrefix(c.Attrs.Get("unit"), "@"); ok && t.Column(u) == nil {
			return failure("unit-unknown-column", c.Line, "@"+u)
		}
	}
	t.Meta, t.extLines = t.block.meta, t.block.extLines
	if t.Implicit {
		t.Meta = t.block.meta.Clone()
	}
	r.doc.Tables = append(r.doc.Tables, t.Table)
	r.blocks = append(r.blocks, t.block)
	r.cur = nil
	return nil
}

func (r *reading) resolveNotes() {
	for i, n := range r.doc.Notes {
		row, byRow := n.Keys.Lookup("row")
		col, byCol := n.Keys.Lookup("col")
		key := n.Keys.Values("key")
		if !byRow && len(key) == 0 {
			n.Row = r.above[i]
			if !byCol {
				continue
			}
		}
		if len(r.doc.Tables) == 1 && r.doc.Tables[0].Implicit {
			n.Table = 0
		}
		good := false
		if n.Table >= 0 {
			t := r.doc.Tables[n.Table]
			if !t.Read {
				continue
			}
			good = !byRow || len(key) == 0
			if byCol && good {
				_, good = t.address(col)
			}
			if good && byRow {
				n.Row = index(row, len(t.Records))
				good = n.Row >= 0
			} else if good && len(key) > 0 {
				n.Row = t.find(key)
				good = n.Row >= 0
			}
		}
		if !good {
			r.doc.report("note-unresolved", n.Line, shorten(n.Text))
		}
	}
}

// shorten gives the beginning of a text, for a message.
func shorten(s string) string {
	n := 0
	for i := range s {
		if n++; n > 40 {
			return s[:i]
		}
	}
	return s
}

func (r *reading) resolveKeys() {
	for _, t := range r.doc.Tables {
		if !t.describes(t.PrimaryKey) {
			r.doc.report("primary-key-unresolved", t.Line, strings.Join(t.PrimaryKey, ","))
			t.PrimaryKey = nil
		}
	}
	for i, b := range r.blocks {
		t := r.doc.Tables[i]
		for _, l := range b.labels {
			if t.Column(l.column) == nil {
				r.doc.report("columns-unresolved", l.line, l.column)
				continue
			}
			labels := t.Labels.Get(l.column)
			if labels == nil {
				labels = &Map[string]{}
				t.Labels.Set(l.column, labels)
			}
			if labels.Has(l.value) {
				r.doc.report("key-duplicate", l.line, l.value)
			}
			labels.Set(l.value, l.label)
		}
		t.setLines = map[string]int{}
		for _, s := range b.sets {
			if s.columns == nil || !t.describes(s.columns) {
				r.doc.report("columns-unresolved", s.line, strings.Join(s.columns, ","))
				continue
			}
			t.setLines[strings.Join(s.columns, ",")] = s.line
			if s.index {
				t.Index = append(t.Index, s.columns)
			} else {
				t.Unique = append(t.Unique, s.columns)
			}
		}
		var keys []foreignKeyLine
		for _, c := range t.Columns {
			if to, ok := c.Attrs.Lookup("references"); ok {
				if c.Name() == "" {
					r.doc.report("references-unresolved", c.Line, to)
					continue
				}
				keys = append(keys, foreignKeyLine{c.Line, []string{c.Name()}, to, "", ""})
			}
		}
		for _, f := range append(keys, b.foreignKeys...) {
			name, columns, listed := strings.Cut(f.references, ".")
			to := r.doc.Table(name)
			var target []string
			if listed {
				target = strings.Split(columns, ",")
			} else if to != nil {
				target = to.PrimaryKey
			}
			if to == nil || !to.describes(target) || len(target) == 0 || len(target) != len(f.columns) || !t.describes(f.columns) {
				r.doc.report("references-unresolved", f.line, name)
				continue
			}
			t.ForeignKeys = append(t.ForeignKeys, &ForeignKey{f.columns, name, slices.Clone(target), f.onDelete, f.onUpdate})
		}
	}
}
