package txtab

import (
	"io/fs"
	"path"
	"slices"
	"strings"
)

// files are what a document refers to: data, column files, SQL scripts. Paths have no . or .. in them.
type files interface {
	// read gives the bytes of a file; false when there is none or it cannot be read.
	read(path string) ([]byte, bool)
	// list gives the files below a directory ("" is the top one), relative to it and sorted.
	list(directory string) []string
}

// directory is a file system; nil is one without files.
type directory struct{ fs.FS }

func (d directory) read(path string) ([]byte, bool) {
	if d.FS == nil {
		return nil, false
	}
	if i, err := fs.Stat(d, path); err != nil || !i.Mode().IsRegular() {
		return nil, false
	}
	data, err := fs.ReadFile(d, path)
	return data, err == nil
}

func (d directory) list(at string) []string {
	if d.FS == nil {
		return nil
	}
	var out []string
	var walk func(prefix string, depth int)
	walk = func(prefix string, depth int) {
		entries, _ := fs.ReadDir(d, path.Join(".", at, prefix))
		for _, e := range entries {
			name := prefix + e.Name()
			i, err := fs.Stat(d, path.Join(at, name)) // of what a link points to
			if err != nil {
				continue
			}
			if i.Mode().IsRegular() {
				out = append(out, name)
			} else if i.IsDir() && depth > 0 {
				walk(name+"/", depth-1)
			}
		}
	}
	walk("", 1) // column files are at most one directory deep
	slices.Sort(out)
	return out
}

// resolve: a/../b.csv is b.csv, whether or not a exists.
func resolve(reference string) string {
	return strings.TrimPrefix(path.Clean("/"+reference), "/")
}

func openFile(f files, reference string) ([]byte, bool) {
	if strings.HasSuffix(reference, "/") {
		return nil, false
	}
	return f.read(resolve(reference))
}
