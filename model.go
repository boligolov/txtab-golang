package txtab

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"iter"
	"slices"
	"strconv"
	"strings"
)

// Value is a field of a record: a text as it is written, or a null. Values can be compared with ==.
type Value struct {
	// Text is empty for a null.
	Text string
	Null bool
}

// Text makes a value that is not null.
func Text(s string) Value { return Value{Text: s} }

// Null makes a null.
func Null() Value { return Value{Null: true} }

// String gives the text; a null is "".
func (v Value) String() string { return v.Text }

// MarshalJSON writes a string or null.
func (v Value) MarshalJSON() ([]byte, error) {
	if v.Null {
		return []byte("null"), nil
	}
	return json.Marshal(v.Text)
}

// UnmarshalJSON reads a string or null.
func (v *Value) UnmarshalJSON(data []byte) error {
	*v = Value{Null: string(data) == "null"}
	return json.Unmarshal(data, &v.Text)
}

// Record has the values of one record in the order of the data.
type Record []Value

// Doc is a file that was read. Start with [Doc.OK].
type Doc struct {
	// Recognized: it is a Text Tables file, one that starts with "# texttables=".
	Recognized bool
	// Error is what ended the reading; nil when the file was read to its end.
	Error *Diagnostic
	// Diagnostics is everything reported, Error included, and what only a validator reports.
	Diagnostics []*Diagnostic
	Version     string
	// FirstLine has delim, quote, null and tables of the first line.
	FirstLine Attrs
	// Meta has the "# meta-" lines of the file, without "meta-".
	Meta   Map[string]
	Tables []*Table
	Notes  []*Note
	// SQL has the "# sql-" lines. Nothing here runs them.
	SQL []*SQL

	files    files
	extLines []extLine
}

// OK says whether the file was read to its end.
func (d *Doc) OK() bool { return d.Recognized && d.Error == nil }

// Verified says whether the file is readable and nothing in it breaks its own description.
func (d *Doc) Verified() bool {
	return d.OK() && !slices.ContainsFunc(d.Diagnostics, (*Diagnostic).FailsVerify)
}

// Warnings gives what is wrong though the file is readable, without the findings of a validator.
func (d *Doc) Warnings() []*Diagnostic {
	var out []*Diagnostic
	for _, x := range d.Diagnostics {
		if x.Severity() == Warn {
			out = append(out, x)
		}
	}
	return out
}

// Table gives the table of this name, or nil.
func (d *Doc) Table(name string) *Table {
	for _, t := range d.Tables {
		if name != "" && t.Name == name {
			return t
		}
	}
	return nil
}

func (d *Doc) report(code string, line int, detail string) {
	d.Diagnostics = append(d.Diagnostics, &Diagnostic{code, line, detail})
}

// References gives the files the document refers to, each once: data, column files, SQL scripts.
func (d *Doc) References() []string {
	var out []string
	add := func(path string) {
		if !slices.Contains(out, path) {
			out = append(out, path)
		}
	}
	for _, t := range d.Tables {
		if t.Reference == "" {
			continue
		}
		path := resolve(t.Reference)
		if !storageOf(&t.Keys).columns {
			add(path)
			continue
		}
		for _, n := range d.files.list(path) {
			if strings.HasSuffix(n, ".col") {
				add(join(path, n))
			}
		}
	}
	for _, s := range d.SQL {
		if s.Script != "" {
			add(resolve(s.Script))
		}
	}
	return out
}

func join(directory, name string) string {
	if directory == "" {
		return name
	}
	return directory + "/" + name
}

// ReadFile reads a file the document refers to, such as the script of a "# sql-" line.
func (d *Doc) ReadFile(reference string) ([]byte, error) {
	if d.files != nil {
		if data, ok := openFile(d.files, reference); ok {
			return data, nil
		}
	}
	return nil, &fs.PathError{Op: "open", Path: reference, Err: fs.ErrNotExist}
}

// Table is a table with its description and its records.
type Table struct {
	// Name is empty when there is none.
	Name string
	// Keys of the "# table" line.
	Keys Attrs
	Line int
	// Position among the tables, from 0.
	Position int
	// Implicit: the one table of a file without "# table" lines.
	Implicit bool
	// Rows is the number of records the file claims with rows=; -1 when it does not.
	Rows int
	// Header: the first record is the header row.
	Header bool
	// Reference is the file that holds the data; empty when the data is here.
	Reference string
	Delim     rune
	// Quote is 0 when nothing is quoted.
	Quote rune
	Meta  Map[string]
	// Columns that are described, in the order of their lines.
	Columns []*Column
	// HeaderCells is nil without a header row.
	HeaderCells []string
	Records     []Record
	// Read is false when the data is in another file, and it could not be read.
	Read bool
	// Width is the number of fields in a record; -1 when it is not known.
	Width       int
	PrimaryKey  []string
	Unique      [][]string
	Index       [][]string
	ForeignKeys []*ForeignKey
	// Labels say what values mean: column, value, label.
	Labels Map[*Map[string]]
	// Aggregates are the "# agg-" lines that make sense: a name, and a value per column of the data.
	Aggregates Map[[]string]
	// Links has the URL of each cell of the columns that have links, by name, or by position when there is no name.
	// A null: the cell has no link.
	Links Map[[]Value]

	byName   bool
	markers  []string
	readers  []fieldReader
	extLines []extLine
	setLines map[string]int // of the "# unique" lines in Unique
}

// Column is a "# column" line.
type Column struct {
	Attrs Attrs
	Line  int
	// Position in the data; -1: described, but not in the data.
	Position int
	// Parsed has the values in core notation, one for each record, when the column has parse-as or separator.
	Parsed []Parsed
	// Limits has the constraints that make sense, as written: min, max, len-min, len-max, pattern.
	Limits map[string]string

	index int // index= of a table without a header row, or -1
}

// Parsed is a text that was read by the formats extension.
type Parsed struct {
	// Value is a null when the field is a null or cannot be read, and when there are Parts.
	Value Value
	// Parts of a field with separator; nil when the field is a null.
	Parts []Value
}

// ForeignKey says that the values of Columns are those of Target in a record of Table.
type ForeignKey struct {
	Columns []string
	Table   string
	Target  []string
	// OnDelete is cascade, set-null and so on, when it is written.
	OnDelete string
	// OnUpdate is the same for a change of the key it refers to.
	OnUpdate string
}

// Note is a "# note" line.
type Note struct {
	// Table is a position; -1: the note is about the file.
	Table int
	// Row is the index of the record it is about, or -1.
	Row int
	// Keys col, row, key, author, created as they are written.
	Keys Attrs
	Text string
	Line int
}

// SQL is a "# sql-" line.
type SQL struct {
	// Table is the position of the table whose block it stands in; -1: that of the file.
	Table int
	// Keyword is sql-pre-data, sql-post-data or sql-dql.
	Keyword string
	// Dialect is postgres, mysql-8 and so on.
	Dialect string
	// Statement is empty when the line names a script.
	Statement string
	// Script is a path: see [Doc.ReadFile].
	Script string
	Line   int
}

// extLine is a line of an extension.
type extLine struct {
	keyword, payload string
	line             int
}

// fieldReader is how a field of one column becomes its value.
type fieldReader struct {
	nulls   []string
	escaped bool
}

func (r *fieldReader) read(field string) Value {
	if slices.Contains(r.nulls, field) {
		return Null()
	}
	if r.escaped {
		field = unescape(field)
	}
	return Text(field)
}

// Label is the name, or "table 0".
func (t *Table) Label() string {
	if t.Name != "" {
		return t.Name
	}
	return fmt.Sprintf("table %d", t.Position)
}

// Column gives the description of a column by its name, or nil.
func (t *Table) Column(name string) *Column {
	for _, c := range t.Columns {
		if n, ok := c.Attrs.Lookup("name"); ok && n == name {
			return c
		}
	}
	return nil
}

// ColumnAt gives the description of the column at a position of the data, or nil.
func (t *Table) ColumnAt(position int) *Column {
	for _, c := range t.Columns {
		if position >= 0 && c.Position == position {
			return c
		}
	}
	return nil
}

// Find gives the position of a column in the records, by its name, else by the text of the header cell; or -1.
func (t *Table) Find(name string) int {
	if c := t.Column(name); c != nil && c.Position >= 0 {
		return c.Position
	}
	return slices.Index(t.HeaderCells, name)
}

// Values goes through the values of a column, with the index of their record. A column that is not in the data has none:
// see [Table.Find].
func (t *Table) Values(name string) iter.Seq2[int, Value] {
	p := t.Find(name)
	return func(yield func(int, Value) bool) {
		if p < 0 {
			return
		}
		for i, r := range t.Records {
			if !yield(i, r[p]) {
				return
			}
		}
	}
}

// positions of described columns; false when one of them is not in the data.
func (t *Table) positions(names []string) ([]int, bool) {
	out := make([]int, len(names))
	for i, n := range names {
		c := t.Column(n)
		if c == nil || c.Position < 0 {
			return nil, false
		}
		out[i] = c.Position
	}
	return out, true
}

func (t *Table) describes(names []string) bool {
	for _, n := range names {
		if t.Column(n) == nil {
			return false
		}
	}
	return true
}

// find gives the index of the first record with this primary key, or -1.
func (t *Table) find(key []string) int {
	at, ok := t.positions(t.PrimaryKey)
	if !ok || len(at) == 0 || len(at) != len(key) {
		return -1
	}
	return slices.IndexFunc(t.Records, func(r Record) bool {
		for i, p := range at {
			if r[p] != Text(key[i]) {
				return false
			}
		}
		return true
	})
}

// address is the column that col= of a note or a link, or a placeholder names. Its position is -1 when the column is
// described but not in the data. False: there is no such column.
func (t *Table) address(col string) (int, bool) {
	if c := t.Column(col); c != nil {
		return c.Position, true
	}
	p := -1
	if t.Header {
		p = slices.Index(t.HeaderCells, col)
	} else {
		p = index(col, t.Width)
	}
	return p, p >= 0
}

// Name is empty when there is none.
func (c *Column) Name() string { return c.Attrs.Get("name") }

// Type is false when the column has no type, or an unknown one.
func (c *Column) Type() (Type, bool) { return typeOf(&c.Attrs) }

// label is for messages.
func (c *Column) label() string {
	if n := c.Name(); n != "" {
		return n
	}
	return "column " + c.Attrs.Get("index")
}

// keyOf joins some values of a record into one that can be compared; false when one of them is a null.
func keyOf(r Record, at []int) (string, bool) {
	var b strings.Builder
	for _, p := range at {
		if p >= len(r) || r[p].Null {
			return "", false
		}
		b.WriteString(strconv.Itoa(len(r[p].Text)))
		b.WriteByte(':')
		b.WriteString(r[p].Text)
	}
	return b.String(), true
}
