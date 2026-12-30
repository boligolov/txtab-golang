// Package txtab reads, checks, writes and changes Text Tables (.txtab), CSV that describes itself, and makes SQL from
// them.
//
//	doc, err := txtab.Load("orders.txtab") // or .txtab.zip; the error is that of the disk
//	if err != nil {
//		return err
//	}
//	if !doc.OK() {
//		return doc.Error
//	}
//	for _, amount := range doc.Table("orders").Values("amount") {
//		fmt.Println(amount.Text, amount.Null)
//	}
//
// Values stay texts, as they are written. The package has no database drivers and never runs SQL. The specification is
// at https://texttables.dev.
package txtab

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// ErrNotTextTables: the file does not start with "# texttables=".
var ErrNotTextTables = errors.New("not a Text Tables file")

// Load reads a .txtab or a .txtab.zip from a disk, with the files it refers to.
//
// The error is that of the disk. What is wrong with the file itself is in [Doc.Error] and [Doc.Diagnostics].
func Load(path string) (*Doc, error) { return new(Reader).Load(path) }

// Parse reads the bytes of a .txtab. Files it refers to are not read: see [Reader].
func Parse(data []byte) *Doc { return new(Reader).Parse(data) }

// Extensions gives the names of the extensions of the specification.
func Extensions() []string { return extensions().Keys() }

// Reader reads with other settings than [Load] and [Parse]. The zero value reads as they do.
type Reader struct {
	// FS has the files that a .txtab refers to, such as os.DirFS(directory). Without it each one is reported as not
	// found. Load and ParseArchive do not use it.
	FS fs.FS
	// Extensions that the reader knows; keys and lines of the others are reported as unknown. nil: all of them. Empty
	// but not nil: only the core.
	Extensions []string
}

// Parse reads the bytes of a .txtab. It gives a document for any data: see [Doc.OK].
func (r *Reader) Parse(data []byte) *Doc { return r.parse(data, directory{r.FS}) }

func (r *Reader) parse(data []byte, f files) *Doc {
	names := Extensions()
	if r.Extensions != nil {
		names = slices.DeleteFunc(names, func(x string) bool { return !slices.Contains(r.Extensions, x) })
	}
	d := parseCore(data, f, names)
	if !d.OK() {
		return d
	}
	if slices.Contains(names, "archive") {
		for _, t := range d.Tables {
			for range storageOf(&t.Keys).wrong {
				d.report("storage-invalid", t.Line, t.Label())
			}
		}
	}
	applyExtensions(d, names)
	return d
}

// ParseArchive reads the bytes of a .txtab.zip. The files are those in the archive.
func (r *Reader) ParseArchive(data []byte) *Doc {
	a, err := openArchive(data)
	if err != nil {
		return &Doc{Error: err, Diagnostics: []*Diagnostic{err}}
	}
	d := r.parse(a.main, a)
	if d.OK() && isOurs(a.comment) && !commentFits(a.comment, a.main) {
		d.report("archive-comment-mismatch", 0, "")
	}
	return d
}

// Load reads a file from a disk; the files it refers to are next to it, or in it when it is a .zip.
func (r *Reader) Load(path string) (*Doc, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(filepath.Ext(path), ".zip") {
		return r.ParseArchive(data), nil
	}
	return r.parse(data, directory{os.DirFS(filepath.Dir(path))}), nil
}

func isOurs(data []byte) bool { return bytes.HasPrefix(data, []byte(core().File.RecognizedBy)) }

// Peek gives the description of a .txtab or a .txtab.zip without the data, as it is written. The data is not checked,
// and of an archive with a comment only the comment is read. The error is [ErrNotTextTables] or a [*Diagnostic].
func Peek(data []byte) (string, error) {
	if bytes.HasPrefix(data, []byte("PK")) {
		a, err := openArchive(data)
		if err != nil {
			return "", err
		}
		if isOurs(a.comment) {
			return strings.ToValidUTF8(string(a.comment), "\uFFFD"), nil
		}
		data = a.main
	}
	if !isOurs(bytes.TrimPrefix(data, []byte(bom))) {
		return "", ErrNotTextTables
	}
	text, ok := mainText(data)
	if !ok {
		return "", failure("encoding-invalid-bytes", 0, "")
	}
	return strings.Join(description(text), "\n") + "\n", nil
}
