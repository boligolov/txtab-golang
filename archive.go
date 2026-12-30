package txtab

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"math"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
)

// The archive extension: .txtab.zip, its comment, and tables stored by column.

// unpackLimit is how many bytes an archive may unpack to; more is taken for a trap.
const unpackLimit = 1 << 32

const truncated = "# meta-comment-truncated"

// archive has the files of an opened .txtab.zip.
type archive struct {
	main, comment []byte

	names map[string]*zip.File // the first of each name
	mu    sync.Mutex
	left  int64
}

func openArchive(data []byte) (*archive, *Diagnostic) {
	unreadable := func(why string) *Diagnostic { return failure("archive-unreadable", 0, why) }
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) {
		return nil, unreadable(err.Error())
	}
	if len(z.File) == 0 {
		return nil, unreadable("no files in it")
	}
	a := &archive{comment: []byte(z.Comment), names: map[string]*zip.File{}, left: unpackLimit}
	for i, f := range z.File {
		name := f.Name
		if f.NonUTF8 {
			name, _ = charmap.CodePage437.NewDecoder().String(name)
		}
		if i == 0 && !fitsIn("archive", "main-file", name) {
			return nil, unreadable("the first entry is " + name)
		}
		if a.names[name] == nil && !strings.HasSuffix(name, "/") {
			a.names[name] = f
		}
	}
	if a.main, err = a.unpack(z.File[0]); err != nil {
		return nil, unreadable(err.Error())
	}
	return a, nil
}

func (a *archive) unpack(f *zip.File) ([]byte, error) {
	if f.Flags&1 != 0 {
		return nil, errors.New("it is encrypted")
	}
	r, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	a.mu.Lock()
	defer a.mu.Unlock()
	out, err := io.ReadAll(io.LimitReader(r, a.left+1)) // counts what is really unpacked
	if a.left -= int64(len(out)); a.left < 0 {
		a.left = 0
		return nil, errors.New("more data than the limit")
	}
	return out, err
}

func (a *archive) read(path string) ([]byte, bool) {
	f := a.names[path]
	if f == nil {
		return nil, false
	}
	data, err := a.unpack(f)
	return data, err == nil
}

func (a *archive) list(directory string) []string {
	var out []string
	for n := range a.names {
		if name, ok := strings.CutPrefix(n, join(directory, "")); ok {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// description gives the lines of the main file that belong in the ZIP comment.
func description(main string) []string {
	all := lines(main)
	out, data := all[:1:1], false
	for _, s := range all[1:] {
		switch {
		case isTable(s):
			data = false
		case s == "" || strings.Trim(s, " ") == "#" || s == "# --" || strings.HasPrefix(s, "# -- "):
			continue
		case !strings.HasPrefix(s, "# ") || strings.HasPrefix(s, "# page "):
			data = true
		}
		if !data {
			out = append(out, s)
		}
	}
	return out
}

// levelOf says which lines go first when the comment is too long for all.
func levelOf(s string) int {
	kw, _, _ := strings.Cut(s[2:], " ")
	switch {
	case strings.HasPrefix(kw, "meta-"):
		return 0
	case kw == "column":
		return 1
	case kw == "value" || kw == "foreign-key" || kw == "unique" || kw == "index":
		return 2
	case strings.HasPrefix(kw, "agg-"):
		return 3
	case kw == "sql-pre-data" || kw == "sql-post-data":
		return 4
	case kw == "sql-dql":
		return 5
	}
	return 6
}

// mainText is false when the file is not UTF-8.
func mainText(main []byte) (string, bool) {
	return strings.TrimPrefix(string(main), bom), utf8.Valid(main)
}

// commentFor gives the ZIP comment that a writer puts into the archive; empty when it does not fit at all.
func commentFor(main string, limit int) string {
	all := description(main)
	text := func(some []string) string { return strings.Join(some, "\n") + "\n" }
	if out := text(all); len(out) <= limit {
		return out
	}
	best := ""
	for n := range 7 {
		some := []string{all[0], truncated}
		for _, s := range all[1:] {
			if isTable(s) || levelOf(s) < n {
				some = append(some, s)
			}
		}
		next := text(some)
		if len(next) > limit {
			break
		}
		best = next
	}
	return best
}

// commentFits says whether the ZIP comment is the description of the main file.
func commentFits(comment, main []byte) bool {
	text, ok := mainText(main)
	if !ok || !utf8.Valid(comment) {
		return false
	}
	got, want := lines(string(comment)), description(text)
	if len(got) < 2 || got[1] != truncated {
		return slices.Equal(got, want)
	}
	got = slices.Delete(got, 1, 2)
	if got[0] != want[0] {
		return false
	}
	// every line of the comment in the same order, and every table line of the file
	at := 0
	for _, s := range want {
		if at < len(got) && got[at] == s {
			at++
		} else if isTable(s) {
			return false
		}
	}
	return at == len(got)
}

// storage has storage= and section-size= of a table line.
type storage struct {
	columns bool
	section int // 0: none
	wrong   int // how many of the two keys make no sense
}

func storageOf(keys *Attrs) (out storage) {
	if s, ok := keys.Lookup("storage"); ok {
		out.columns = s == "columns" && strings.HasSuffix(keys.Get("reference"), "/")
		if !out.columns && s != "rows" {
			out.wrong++
		}
	}
	if n, ok := keys.Lookup("section-size"); ok {
		if out.columns && fitsIn("archive", "section-size", n) {
			out.section = number(n)
		} else {
			out.wrong++
		}
	}
	return out
}

// columnFile is a column of a table that is stored by column.
type columnFile struct {
	index    int
	name     string
	sections []section
	values   []string
}

type section struct {
	first int
	path  string
}

// readColumns gives the records of a table that is stored by column, the header row first. False: it is stored by row.
func readColumns(d *Doc, t *Table) (records [][]string, stored bool, err *Diagnostic) {
	how := storageOf(&t.Keys)
	if !how.columns {
		return nil, false, nil
	}
	t.byName, t.Read = true, false
	directory := resolve(t.Reference)
	columns := columnFiles(d.files, directory, how.section > 0)
	if len(columns) == 0 {
		d.report("reference-not-found", t.Line, t.Reference)
		return nil, true, nil
	}
	whole := true
	for _, c := range columns {
		for k, s := range c.sections {
			path := join(directory, s.path)
			raw, ok := d.files.read(path)
			if !ok {
				d.report("reference-not-found", t.Line, path)
				return nil, true, nil
			}
			body, known, err := decodeFor(t, raw)
			if err != nil {
				return nil, true, err
			}
			if !known {
				d.report("encoding-unsupported", t.Line, t.Keys.Get("encoding"))
				return nil, true, nil
			}
			before := len(c.values)
			if body != "" {
				c.values = append(c.values, lines(body)...)
			}
			if n := how.section; n > 0 {
				whole = whole && (k == 0 || n <= math.MaxInt/k) && s.first == k*n && s.first == before && len(c.values)-before <= n
			}
		}
	}
	rows := len(columns[0].values)
	for i, c := range columns {
		whole = whole && c.index == i && len(c.values) == rows
	}
	if !whole {
		d.report("storage-mismatch", t.Line, t.Reference)
		return nil, true, nil
	}
	t.Read = true
	if t.Header {
		var names []string
		for _, c := range columns {
			names = append(names, c.name)
		}
		records = append(records, names)
	}
	for i := range rows {
		r := make([]string, len(columns))
		for j, c := range columns {
			r[j] = c.values[i]
		}
		records = append(records, r)
	}
	return records, true, nil
}

// columnFiles finds the column files of a directory, in the order of their indexes. Other files are ignored.
func columnFiles(f files, directory string, sectioned bool) []*columnFile {
	var out []*columnFile
	found := map[string]*columnFile{}
	for _, path := range f.list(directory) {
		file, s := path, section{0, path}
		if sectioned {
			dir, name, ok := strings.Cut(path, "/")
			if !ok || !fitsIn("archive", "section-file", name) {
				continue
			}
			file, s.first = dir+".col", number(strings.TrimSuffix(name, ".col"))
		}
		if !fitsIn("archive", "column-file", file) {
			continue
		}
		c := found[file]
		if c == nil {
			index, name, _ := strings.Cut(strings.TrimSuffix(file, ".col"), "-")
			c = &columnFile{index: number(index), name: name}
			found[file] = c
			out = append(out, c)
		}
		c.sections = append(c.sections, s)
	}
	for _, c := range out {
		slices.SortFunc(c.sections, func(a, b section) int {
			if a.first != b.first {
				return a.first - b.first
			}
			return strings.Compare(a.path, b.path)
		})
	}
	slices.SortStableFunc(out, func(a, b *columnFile) int { return a.index - b.index })
	return out
}
