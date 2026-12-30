package txtab

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Editor changes a file and keeps everything else in it: comments, notes, unknown lines, the way values are written.
//
// A comment between the records moves with the record above it, and goes only with it; a note or a link goes with the
// record it is about. What the file claims about its data (rows=, aggregates, order=, sizes) is corrected or dropped.
// A file that is not changed comes out byte for byte the same.
type Editor struct {
	Tables []*EditTable

	data    []byte
	files   files
	newline string
	head    []string // the lines of the file block
}

// EditTable is a table to change.
type EditTable struct {
	// Table as it was read.
	Table *Table
	// Rows are the records. Sort them, remove them, change their values; new ones come from [EditTable.Add].
	Rows []*Row

	head  []string         // the system lines and comments above the data
	top   []string         // the header row, and what stands between it and the first record
	notes map[int][]string // below each record that was read
}

// Row is a record.
type Row struct {
	// Values in the order of the data.
	Values Record

	table *EditTable // nil: it is new
	index int        // which record of the table it was
	line  string
	lines []string // below it
}

// NewEditor opens the bytes of a .txtab. fsys has the files it refers to; without it, when it is nil, they are not read
// and so not checked.
func NewEditor(data []byte, fsys fs.FS) (*Editor, error) {
	e := &Editor{data: slices.Clone(data), files: directory{fsys}, newline: "\n"}
	d := new(Reader).parse(data, e.files)
	if !d.Recognized {
		return nil, ErrNotTextTables
	}
	if d.Error != nil {
		return nil, d.Error
	}
	text, _ := mainText(data)
	if first, _, _ := strings.Cut(text, "\n"); strings.HasSuffix(first, "\r") {
		e.newline = "\r\n"
	}
	for _, t := range d.Tables {
		e.Tables = append(e.Tables, &EditTable{Table: t, notes: map[int][]string{}})
	}
	e.split(lines(text))
	return e, nil
}

// OpenEditor opens a .txtab on a disk. To save it, write what [Editor.Bytes] gives.
func OpenEditor(path string) (*Editor, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return NewEditor(data, os.DirFS(filepath.Dir(path)))
}

// Table gives the table of this name, or nil.
func (e *Editor) Table(name string) *EditTable {
	for _, t := range e.Tables {
		if name != "" && t.Table.Name == name {
			return t
		}
	}
	return nil
}

// split gives every line to its place.
func (e *Editor) split(all []string) {
	var t *EditTable
	place, data, next := &e.head, false, 0
	for _, s := range all {
		if isTable(s) {
			var own []string
			if !data { // comments right above the line belong to it
				from := len(*place)
				for from > 0 && isComment((*place)[from-1]) {
					from--
				}
				own = slices.Clone((*place)[from:])
				*place = (*place)[:from]
			}
			t = e.Tables[next]
			next++
			t.head = append(own, s)
			place, data = &t.head, false
			continue
		}
		if isSystem(s) || s == "" && !data {
			if data && len(t.Rows) > 0 && strings.HasPrefix(s, "# note ") {
				t.notes[len(t.Rows)-1] = append(t.notes[len(t.Rows)-1], s)
			}
			*place = append(*place, s)
			continue
		}
		if t == nil { // the first record of a file without "# table" lines
			t = e.Tables[0]
			t.head, e.head = e.head, nil
		}
		if t.Table.Header && !data {
			t.top = append(t.top, s)
			place = &t.top
		} else {
			i := len(t.Rows)
			r := &Row{Values: slices.Clone(t.Table.Records[i]), table: t, index: i, line: s}
			t.Rows = append(t.Rows, r)
			place = &r.lines
		}
		data = true
	}
}

func isComment(s string) bool { return s == "#" || strings.HasPrefix(s, "# --") }

func isPage(s string) bool {
	return s == "# page" || strings.HasPrefix(s, "# page ") || strings.HasPrefix(s, "# header ")
}

var editToken = regexp.MustCompile(` *([^ =]+)=("(?:[^"]|"")*"|[^ ]*)`)

// withKey changes a key of a system line in place, adds it at the end, or takes it out when there are no values.
func withKey(line, key string, values ...string) (string, error) {
	var tokens []string
	for _, v := range values {
		s, err := keyValue(key, v)
		if err != nil {
			return "", err
		}
		tokens = append(tokens, s)
	}
	head, rest := line, ""
	if i := strings.IndexByte(line[2:], ' '); i >= 0 {
		head, rest = line[:i+2], line[i+2:]
	}
	out, done := []string{head}, false
	for _, m := range editToken.FindAllStringSubmatch(rest, -1) {
		if m[1] != key {
			out = append(out, strings.Trim(m[0], " "))
		} else if !done {
			done = true
			out = append(out, tokens...)
		}
	}
	if !done {
		out = append(out, tokens...)
	}
	return strings.Join(out, " "), nil
}

// rawFields gives the fields of a record that was read, with their quotes.
func rawFields(line string, delim, quote rune) []string {
	var out []string
	d, q := string(delim), string(quote)
	for {
		end := 0
		if quote != 0 && strings.HasPrefix(line, q) {
			_, rest, _ := unquote(line[len(q):], quote)
			end = len(line) - len(rest)
		}
		i := strings.Index(line[end:], d)
		if i < 0 {
			return append(out, line)
		}
		out = append(out, line[:end+i])
		line = line[end+i+len(d):]
	}
}

func (t *EditTable) refuse(why string, args ...any) error {
	return refuse("%s: "+why, append([]any{t.Table.Label()}, args...)...)
}

func (t *EditTable) at(row int, column string) (*Value, error) {
	p := t.Table.Find(column)
	if p < 0 {
		return nil, t.refuse("no column %s in the data", column)
	}
	if row < 0 || row >= len(t.Rows) || p >= len(t.Rows[row].Values) {
		return nil, t.refuse("no record %d", row)
	}
	return &t.Rows[row].Values[p], nil
}

// Value gives the value of a column in the record at an index of Rows.
func (t *EditTable) Value(row int, column string) (Value, error) {
	v, err := t.at(row, column)
	if err != nil {
		return Null(), err
	}
	return *v, nil
}

// SetValue changes one value.
func (t *EditTable) SetValue(row int, column string, v Value) error {
	at, err := t.at(row, column)
	if err == nil {
		*at = v
	}
	return err
}

// Add adds a record at the end of Rows, where it can be moved. Columns that are not given are null.
func (t *EditTable) Add(values map[string]Value) (*Row, error) {
	if t.Table.Reference != "" {
		return nil, t.refuse("the data is in %s", t.Table.Reference)
	}
	if t.Table.Width < 0 {
		return nil, t.refuse("no header row")
	}
	r := &Row{Values: slices.Repeat(Record{Null()}, t.Table.Width)}
	for c, v := range values {
		p := t.Table.Find(c)
		if p < 0 {
			return nil, t.refuse("no column %s in the data", c)
		}
		r.Values[p] = v
	}
	t.Rows = append(t.Rows, r)
	return r, nil
}

// Set changes a key of the "# table" line. Several values repeat the key, and without values it goes.
func (t *EditTable) Set(key string, values ...string) error {
	i := slices.IndexFunc(t.head, isTable)
	if i < 0 {
		return refuse("the file has no # table line")
	}
	return change(&t.head[i], key, values...)
}

// SetColumn changes a key of the "# column" line of a column, as [EditTable.Set] does, or adds such a line.
func (t *EditTable) SetColumn(name, key string, values ...string) error {
	last := -1
	for i, s := range t.head {
		if !strings.HasPrefix(s, "# column ") {
			continue
		}
		last = i
		found := ""
		for _, m := range editToken.FindAllStringSubmatch(s[len("# column"):], -1) {
			if m[1] == "name" {
				found = bare(m[2])
			}
		}
		if found == name {
			return change(&t.head[i], key, values...)
		}
	}
	if last < 0 {
		last = slices.IndexFunc(t.head, func(s string) bool { return isTable(s) || strings.HasPrefix(s, core().File.RecognizedBy) })
	}
	line, err := withKey("# column", "name", name)
	if err == nil {
		err = change(&line, key, values...)
	}
	if err == nil {
		t.head = slices.Insert(t.head, last+1, line)
	}
	return err
}

func change(line *string, key string, values ...string) error {
	s, err := withKey(*line, key, values...)
	if err == nil {
		*line = s
	}
	return err
}

func (t *EditTable) isChanged() bool {
	if len(t.Rows) != len(t.Table.Records) {
		return true
	}
	for i, r := range t.Rows {
		if r.table != t || r.index != i || !slices.Equal(r.Values, t.Table.Records[i]) {
			return true
		}
	}
	return false
}

// record gives the line of a record: as it was when no value changed.
func (t *EditTable) record(r *Row) (string, error) {
	if len(r.Values) != t.Table.Width {
		return "", t.refuse("a record with %d values", len(r.Values))
	}
	var was Record
	var raw []string
	if r.table == t {
		if was = t.Table.Records[r.index]; slices.Equal(was, r.Values) {
			return r.line, nil
		}
		raw = rawFields(r.line, t.Table.Delim, t.Table.Quote)
	}
	out := make([]string, len(r.Values))
	for i, v := range r.Values {
		if was != nil && was[i] == v {
			out[i] = raw[i]
			continue
		}
		s, err := t.text(i, v)
		if err == nil {
			s, err = fieldOf(s, len(out) == 1, t.Table.Delim, t.Table.Quote)
		}
		if err != nil {
			return "", err
		}
		out[i] = s
	}
	return strings.Join(out, string(t.Table.Delim)), nil
}

// text gives the text of a field, before quotes.
func (t *EditTable) text(i int, v Value) (string, error) {
	name, a, reader := strconv.Itoa(i), new(Attrs), &t.Table.readers[i]
	if c := t.Table.ColumnAt(i); c != nil {
		a, name = &c.Attrs, orElse(c.Name(), name)
	}
	if v.Null {
		markers := append([]string{""}, a.Values("null")...)
		for _, m := range append(markers, slices.Sorted(slices.Values(t.Table.markers))...) {
			if reader.read(m).Null {
				return m, nil
			}
		}
		return "", t.refuse("column %s: no marker for a null; set null= first", name)
	}
	s := v.Text
	if reader.escaped {
		s = escapes.Replace(s)
	}
	if reader.read(s) != v {
		return "", t.refuse("column %s: %q would be read as a null", name, shorten(v.Text))
	}
	return s, nil
}

// changed is a table whose records are others now, or in another order.
type changed struct {
	*EditTable
	at      map[int]int // index of a record in the file: its index now
	key     []int       // positions of the primary key; empty when there is none
	keys    map[string]int
	newKeys map[string]bool
}

func newChanged(t *EditTable) *changed {
	c := &changed{EditTable: t, at: map[int]int{}, keys: map[string]int{}, newKeys: map[string]bool{}}
	c.key, _ = t.Table.positions(t.Table.PrimaryKey)
	for i, r := range t.Rows {
		if r.table == t {
			c.at[r.index] = i
		}
	}
	if len(c.key) == 0 {
		return c
	}
	for i, r := range t.Table.Records {
		if k, ok := keyOf(r, c.key); ok {
			if _, there := c.keys[k]; !there {
				c.keys[k] = i
			}
		}
	}
	for _, r := range t.Rows {
		if k, ok := keyOf(r.Values, c.key); ok {
			c.newKeys[k] = true
		}
	}
	return c
}

// addressed joins the key= values of a line as keyOf does.
func addressed(address *Attrs) string {
	var r Record
	var at []int
	for i, v := range address.Values("key") {
		r, at = append(r, Text(v)), append(at, i)
	}
	k, _ := keyOf(r, at)
	return k
}

// target is the record that a line is about, by its index in the file; -1: it names no record, or one that is not there.
func (c *changed) target(address *Attrs) int {
	if r, ok := address.Lookup("row"); ok {
		return index(r, len(c.Table.Records))
	}
	if i, ok := c.keys[addressed(address)]; ok {
		return i
	}
	return -1
}

var (
	rowToken = regexp.MustCompile(` row=[0-9]+`)
	keyToken = regexp.MustCompile(` key=("(?:[^"]|"")*"|[^ ]*)`)
)

// moved gives a "# note" or "# link" line with its address corrected; false when its record is gone.
func (c *changed) moved(s string) (string, bool, error) {
	payload := s[len("# note "):]
	address, _, _ := noteOf(payload)
	if strings.HasPrefix(s, "# link ") {
		address, _, _ = leading(payload, linkKeys())
	}
	old := c.target(&address)
	if old < 0 {
		return s, true, nil
	}
	now, there := c.at[old]
	if address.Has("row") {
		if m := rowToken.FindStringIndex(s); there && m != nil {
			s = s[:m[0]] + " row=" + strconv.Itoa(now) + s[m[1]:]
		}
		return s, there, nil
	}
	if c.newKeys[addressed(&address)] {
		return s, true, nil
	}
	if !there {
		return "", false, nil
	}
	// its key was changed
	n := 0
	var err error
	s = keyToken.ReplaceAllStringFunc(s, func(was string) string {
		if n >= len(c.key) {
			return was
		}
		v := c.Rows[now].Values[c.key[n]]
		n++
		if v.Null {
			err = c.refuse("a null in the primary key")
			return was
		}
		token, wrong := keyValue("key", v.Text)
		if wrong != nil {
			err = wrong
		}
		return " " + token
	})
	return s, true, err
}

// attached gives lines between the records, without pages: these count the records.
func (c *changed) attached(out, lines []string) ([]string, error) {
	for _, s := range lines {
		if isPage(s) {
			continue
		}
		if strings.HasPrefix(s, "# note ") {
			moved, there, err := c.moved(s)
			if err != nil {
				return nil, err
			}
			if !there {
				continue
			}
			s = moved
		}
		out = append(out, s)
	}
	return out, nil
}

// sameRecords says whether the records are those of the file, in any order.
func (t *EditTable) sameRecords() bool {
	count := map[string]int{}
	key := func(r Record) string {
		var b strings.Builder
		for _, v := range r {
			b.WriteString(strconv.Quote(v.Text))
			b.WriteString(strconv.FormatBool(v.Null))
		}
		return b.String()
	}
	for _, r := range t.Table.Records {
		count[key(r)]++
	}
	for _, r := range t.Rows {
		k := key(r.Values)
		if count[k]--; count[k] < 0 {
			return false
		}
	}
	return len(t.Rows) == len(t.Table.Records)
}

func (c *changed) lines() ([]string, error) {
	same := c.sameRecords()
	var out []string
	var err error
	for _, s := range c.head {
		there := true
		switch {
		case strings.HasPrefix(s, "# table ") && c.Table.Rows >= 0:
			s, err = withKey(s, "rows", strconv.Itoa(len(c.Rows)))
		case strings.HasPrefix(s, "# agg-"):
			there = same
		case strings.HasPrefix(s, "# note "), strings.HasPrefix(s, "# link "):
			s, there, err = c.moved(s)
		}
		if err != nil {
			return nil, err
		}
		if there {
			out = append(out, s)
			continue
		}
		for len(out) > 0 && isComment(out[len(out)-1]) {
			out = out[:len(out)-1] // a comment goes with its line
		}
	}
	if out, err = c.attached(out, c.top); err != nil {
		return nil, err
	}
	// notes below a record that is gone, but about another one
	orphans := map[int][]string{}
	for i := range c.Table.Records {
		if _, there := c.at[i]; there {
			continue
		}
		for _, s := range c.notes[i] {
			address, _, _ := noteOf(s[len("# note "):])
			if now, there := c.at[c.target(&address)]; there {
				orphans[now] = append(orphans[now], s)
			}
		}
	}
	for i, r := range c.Rows {
		line, err := c.record(r)
		if err != nil {
			return nil, err
		}
		if out, err = c.attached(append(out, line), r.lines); err != nil {
			return nil, err
		}
		if out, err = c.attached(out, orphans[i]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// lines gives the lines of the table.
func (t *EditTable) lines() ([]string, error) {
	if t.isChanged() {
		return newChanged(t).lines()
	}
	out := slices.Concat(t.head, t.top)
	for _, r := range t.Rows {
		out = append(append(out, r.line), r.lines...)
	}
	return out, nil
}

// Bytes gives the file with the changes. It is an error when they do not make a readable file.
func (e *Editor) Bytes() ([]byte, error) {
	out := slices.Clone(e.head)
	anyChanged := false
	for _, t := range e.Tables {
		if t.Table.Reference != "" {
			if len(t.Rows) > 0 {
				return nil, t.refuse("the data is in %s", t.Table.Reference)
			}
			out = append(append(out, t.head...), t.top...)
			continue
		}
		anyChanged = anyChanged || t.isChanged()
		all, err := t.lines()
		if err != nil {
			return nil, err
		}
		out = append(out, all...)
	}
	if text, _ := mainText(e.data); slices.Equal(out, lines(text)) {
		return slices.Clone(e.data), nil // also when its lines end in different ways
	}
	data := e.join(out)
	if !utf8.Valid(data) {
		return nil, refuse("a text that is not valid UTF-8")
	}
	d := new(Reader).parse(data, e.files)
	if anyChanged && d.OK() {
		dropped, err := dropClaims(d, out)
		if err != nil {
			return nil, err
		}
		if dropped != nil {
			data = e.join(dropped)
			d = new(Reader).parse(data, e.files)
		}
	}
	if d.Error != nil {
		return nil, d.Error
	}
	return data, nil
}

// dropClaims takes out what a file claims about its data and is not true any more; nil when there is nothing like that.
func dropClaims(d *Doc, lines []string) ([]string, error) {
	keys := map[string]string{"order-mismatch": "order", "max-value-length-mismatch": "max-value-length"}
	gone := map[int]bool{}
	found := false
	for _, x := range d.Diagnostics {
		var err error
		if key := keys[x.Code]; key != "" {
			err = change(&lines[x.Line-1], key)
		} else if x.Code == "agg-mismatch" {
			gone[x.Line-1] = true
		} else {
			continue
		}
		if found = true; err != nil {
			return nil, err
		}
	}
	if !found {
		return nil, nil
	}
	var out []string
	for i, s := range lines {
		if !gone[i] {
			out = append(out, s)
		}
	}
	return out, nil
}

func (e *Editor) join(lines []string) []byte {
	out := strings.Join(lines, e.newline)
	if strings.HasPrefix(string(e.data), bom) {
		out = bom + out
	}
	if strings.HasSuffix(string(e.data), "\n") {
		out += e.newline
	}
	return []byte(out)
}
