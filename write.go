package txtab

import (
	"archive/zip"
	"bufio"
	"fmt"
	"io"
	"iter"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// NewTable is a table to write.
type NewTable struct {
	Name string
	// Columns have the attributes of the "# column" lines, name among them. null and escape are chosen by the data. A
	// default is given as it is meant: it is escaped when it is written.
	Columns []Attrs
	// Keys of the "# table" line. name and rows are added, and those that say how the data is written are refused.
	Keys Attrs
	// Lines are system lines after the columns, without the "# ".
	Lines []string
	// Rows goes through the records. It is called more than once, first to see what the data needs, and has to give the
	// same records each time. An error of it ends the writing. See [Records] for data in memory.
	Rows iter.Seq2[Record, error]
	// Downgrade, when it is there, is called with a value that does not fit the type of its column. It changes the
	// attributes (and what Rows gives, if it needs to) and returns true; or it returns false, and the table is refused.
	Downgrade func(column int, value string, a *Attrs) bool
}

// Records makes the Rows of a [NewTable] from records in memory.
func Records(all []Record) iter.Seq2[Record, error] {
	return func(yield func(Record, error) bool) {
		for _, r := range all {
			if !yield(r, nil) {
				return
			}
		}
	}
}

// keyValue makes key=value of a system line.
func keyValue(key, value string) (string, error) {
	if strings.ContainsAny(value, "\r\n") {
		return "", refuse("%s: a line break in %q", key, shorten(value))
	}
	if value == "" || strings.Contains(value, " ") || value[0] == '"' {
		value = quoted(value, '"')
	}
	return key + "=" + value, nil
}

func quoted(v string, quote rune) string {
	q := string(quote)
	return q + strings.ReplaceAll(v, q, q+q) + q
}

var escapes = strings.NewReplacer(`\`, `\\`, "\n", `\n`, "\r", `\r`, "\t", `\t`)

// isSpace: the separators of ASCII count as spaces in some languages.
func isSpace(c rune) bool { return unicode.IsSpace(c) || '\x1c' <= c && c <= '\x1f' }

// fieldOf writes a field by the core's rules for writers. alone: the only one of its record.
func fieldOf(v string, alone bool, delim, quote rune) (string, error) {
	if strings.ContainsAny(v, "\r\n") {
		return "", refuse("a line break in %q: the column needs escape=backslash", shorten(v))
	}
	needed := alone && v == "" || strings.ContainsRune(v, delim)
	if !needed && !strings.Contains(v, "#") && strings.TrimFunc(v, isSpace) == v && (quote == 0 || !strings.HasPrefix(v, string(quote))) {
		return v, nil
	}
	if quote != 0 {
		return quoted(v, quote), nil
	}
	if needed || strings.HasPrefix(strings.TrimLeft(v, " \t"), "#") {
		return "", refuse("%q needs quotes, and the table has quote=none", shorten(v))
	}
	return v, nil
}

// plan is what the data of a column needs.
type plan struct {
	nulls, empty, breaks bool
	markers              map[string]bool // values that a null marker must not be
	null                 string
}

// look gives the number of records, and how each column is written. It changes the attributes of the columns.
func (t *NewTable) look() (int, []plan, error) {
	for {
		count, plans, misfit, err := t.scan()
		if misfit != nil && t.Downgrade != nil && t.Downgrade(misfit.column, misfit.value, &t.Columns[misfit.column]) {
			continue
		}
		if err != nil {
			return 0, nil, err
		}
		for i := range plans {
			plans[i].apply(&t.Columns[i])
		}
		return count, plans, nil
	}
}

type misfit struct {
	column int
	value  string
}

func (t *NewTable) scan() (int, []plan, *misfit, error) {
	plans := make([]plan, len(t.Columns))
	fits := make([]func(string) bool, len(t.Columns))
	for i := range t.Columns {
		a := &t.Columns[i]
		plans[i].markers = map[string]bool{}
		if typ, ok := typeOf(a); ok && a.Get("type") != "string" {
			fits[i] = typ.fitter(a)
		}
	}
	count := 0
	for r, err := range t.Rows {
		if err != nil {
			return 0, nil, nil, err
		}
		count++
		if len(r) != len(plans) {
			return 0, nil, nil, refuse("%s: a record with %d values instead of %d", t.Name, len(r), len(plans))
		}
		for i, v := range r {
			p := &plans[i]
			if v.Null {
				p.nulls = true
				continue
			}
			p.empty = p.empty || v.Text == ""
			p.breaks = p.breaks || strings.ContainsAny(v.Text, "\r\n")
			label := func() string { return t.Name + "." + t.Columns[i].Get("name") }
			if strings.Contains(v.Text, "\x00") {
				return 0, nil, nil, refuse("%s: a value with U+0000, which no text file can hold", label())
			}
			if !utf8.ValidString(v.Text) {
				return 0, nil, nil, refuse("%s: %q is not UTF-8: write bytes as Base64, with type=binary", label(), shorten(v.Text))
			}
			if strings.HasPrefix(v.Text, `\N`) {
				p.markers[v.Text] = true
			}
			if fits[i] != nil && !fits[i](v.Text) {
				return 0, nil, &misfit{i, v.Text}, refuse("%s: %q is not a %s", label(), shorten(v.Text), t.Columns[i].Get("type"))
			}
		}
	}
	return count, plans, nil, nil
}

func (p *plan) apply(a *Attrs) {
	a.Delete("null")
	if typ, ok := typeOf(a); p.nulls && (!ok || typ.hasEmpty()) {
		if p.empty {
			for p.null = `\N`; p.markers[p.null]; {
				p.null += "N"
			}
		}
		a.Set("null", p.null)
	}
	d, ok := a.Lookup("default")
	if p.breaks = p.breaks || a.Get("escape") == "backslash" || strings.ContainsAny(d, "\r\n"); p.breaks {
		a.Set("escape", "backslash")
		if ok {
			a.Set("default", escapes.Replace(d))
		}
	}
}

// columnOrder is the order of attributes on a column line; the others follow as they are given.
var columnOrder = []string{
	"name", "title", "sql-name", "type", "unsigned", "required", "unique", "null", "escape", "enum", "default", "default-by", "identity", sqlType, "unit", "description",
}

// writersKeys say how the data is written, which is up to the writer.
var writersKeys = []string{"name", "rows", "header", "delim", "quote", "null", "reference", "encoding", "storage"}

type writer struct{ *bufio.Writer }

func (w writer) system(s string) error {
	if strings.ContainsAny(s, "\r\n") || !utf8.ValidString(s) {
		return refuse("a line break, or bytes that are not UTF-8, in a system line: %q", shorten(s))
	}
	_, err := w.WriteString("# " + s + "\n")
	return err
}

func (w writer) keys(keyword string, a *Attrs) error {
	s, err := systemLine(keyword, a)
	if err != nil {
		return err
	}
	return w.system(s[len("# "):])
}

// systemLine makes a line with key=value tokens.
func systemLine(keyword string, a *Attrs) (string, error) {
	out := "# " + keyword
	for k, all := range a.All() {
		for _, v := range all {
			s, err := keyValue(k, v)
			if err != nil {
				return "", err
			}
			out += " " + s
		}
	}
	return out, nil
}

// Write writes a file. The lines are system lines of the file block, without the "# ". It gives the number of records
// of each table. What cannot be written is refused with an [*Error].
func Write(out io.Writer, tables []*NewTable, lines ...string) ([]int, error) {
	w := writer{bufio.NewWriter(out)}
	w.WriteString("# texttables=1\n")
	for _, s := range lines {
		if err := w.system(s); err != nil {
			return nil, err
		}
	}
	var counts []int
	for _, t := range tables {
		own := *t
		own.Columns = slices.Clone(t.Columns)
		for i := range own.Columns {
			own.Columns[i] = own.Columns[i].Clone()
		}
		n, err := own.write(w)
		if err != nil {
			return nil, err
		}
		counts = append(counts, n)
	}
	return counts, w.Flush()
}

func (t *NewTable) write(w writer) (int, error) {
	for _, k := range writersKeys {
		if t.Keys.Has(k) {
			return 0, refuse("%s: %s= is up to the writer", t.Name, k)
		}
	}
	count, plans, err := t.look()
	if err != nil {
		return 0, err
	}
	keys := NewAttrs("name", t.Name, "rows", strconv.Itoa(count))
	for k, v := range t.Keys.All() {
		keys.Set(k, v...)
	}
	if err := w.keys("table", &keys); err != nil {
		return 0, err
	}
	alone := len(t.Columns) == 1
	var header []string
	for i := range t.Columns {
		a := &t.Columns[i]
		line := inOrder(a)
		if err := w.keys("column", &line); err != nil {
			return 0, err
		}
		cell, ok := a.Lookup("title")
		if !ok {
			cell = a.Get("name")
		}
		if alone && strings.ContainsAny(cell, core().Native.suspects) {
			cell = quoted(cell, '"') // it would look like a forgotten delimiter
		} else if cell, err = fieldOf(cell, alone, ';', '"'); err != nil {
			return 0, err
		}
		header = append(header, cell)
	}
	for _, s := range t.Lines {
		if err := w.system(s); err != nil {
			return 0, err
		}
	}
	w.WriteString(strings.Join(header, ";") + "\n")
	written := 0
	for r, err := range t.Rows {
		if err != nil {
			return 0, err
		}
		written++
		if len(r) != len(plans) {
			break
		}
		for i, v := range r {
			if i > 0 {
				w.WriteByte(';')
			}
			s := v.Text
			if v.Null {
				s = plans[i].null
			} else if plans[i].breaks {
				s = escapes.Replace(s)
			}
			if s, err = fieldOf(s, alone, ';', '"'); err != nil {
				return 0, err
			}
			w.WriteString(s)
		}
		if err := w.WriteByte('\n'); err != nil {
			return 0, err
		}
	}
	if written != count {
		return 0, refuse("%s: the data changed while it was read", t.Name)
	}
	return count, nil
}

// inOrder gives the attributes of a column line as they are written.
func inOrder(a *Attrs) (out Attrs) {
	keys := &core().Lines["column"].Keys
	var order []string
	for _, k := range columnOrder {
		if k != sqlType {
			order = append(order, k)
			continue
		}
		for _, k := range a.Keys() {
			if _, ok := dialectOfType(k); ok {
				order = append(order, k)
			}
		}
	}
	for _, k := range append(order, a.Keys()...) {
		if d := keys.Get(k); a.Has(k) && !(d != nil && d.Kind == "flag" && a.Get(k) == "0") {
			out.Set(k, a.Values(k)...)
		}
	}
	return out
}

// WriteFile writes a .txtab, or a .txtab.zip, as [Write] does. The file appears when it is complete: a failure leaves
// what was there.
func WriteFile(path string, tables []*NewTable, lines ...string) (counts []int, err error) {
	name := filepath.Base(path)
	main, zipped := name, strings.EqualFold(filepath.Ext(name), ".zip")
	if zipped {
		main = name[:len(name)-len(".zip")]
	}
	if !strings.EqualFold(filepath.Ext(main), ".txtab") {
		return nil, refuse("%s: the name has to end with .txtab or .txtab.zip", name)
	}
	body, err := temporary(path, func(f *os.File) error {
		counts, err = Write(f, tables, lines...)
		return err
	})
	defer os.Remove(body)
	if err != nil {
		return nil, err
	}
	if zipped {
		plain := body
		body, err = temporary(path, func(f *os.File) error { return pack(f, main, plain) })
		defer os.Remove(body)
		if err != nil {
			return nil, err
		}
	}
	return counts, os.Rename(body, path)
}

// temporary writes a file next to a path, and gives its name.
func temporary(path string, write func(*os.File) error) (string, error) {
	name := filepath.Join(filepath.Dir(path), fmt.Sprintf(".txtab-%016x.tmp", rand.Uint64()))
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if err != nil {
		return name, err
	}
	if err = write(f); err == nil {
		err = f.Sync()
	}
	if closed := f.Close(); err == nil {
		err = closed
	}
	return name, err
}

// pack puts a file into a ZIP under a name.
func pack(out io.Writer, name, path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	z := zip.NewWriter(out)
	w, err := z.Create(name)
	if err != nil {
		return err
	}
	if _, err := w.Write(data); err != nil {
		return err
	}
	if err := z.SetComment(commentFor(string(data), math.MaxUint16)); err != nil {
		return err
	}
	return z.Close()
}
