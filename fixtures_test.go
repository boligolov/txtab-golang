package txtab_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	txtab "github.com/boligolov/txtab-golang"
)

// The shared fixtures of the specification: TXTAB_SPEC, or the repository next to this one.

func spec(t testing.TB) string {
	at := os.Getenv("TXTAB_SPEC")
	if at == "" {
		at = filepath.Join("..", "texttables")
	}
	if _, err := os.Stat(filepath.Join(at, "fixtures", "core")); err != nil {
		t.Fatalf("no fixtures in %s: set TXTAB_SPEC to a copy of github.com/boligolov/txtab", at)
	}
	return at
}

type object = map[string]any

// each runs a check on every fixture of a suite.
func each(t *testing.T, suite string, check func(t *testing.T, e object, path string)) {
	at := filepath.Join(spec(t), "fixtures", suite)
	data, err := os.ReadFile(filepath.Join(at, "fixtures.json"))
	if err != nil {
		t.Fatal(err)
	}
	var all struct{ Entries []object }
	if err := json.Unmarshal(data, &all); err != nil || len(all.Entries) == 0 {
		t.Fatal("no entries", err)
	}
	for _, e := range all.Entries {
		if e["superseded_by"] != nil {
			continue
		}
		id := e["id"].(string)
		t.Run(id, func(t *testing.T) {
			t.Parallel()
			check(t, e, filepath.Join(at, filepath.FromSlash(id)))
		})
	}
}

// plain gives a value as JSON has it.
func plain(t *testing.T, v any) (out any) {
	data, err := json.Marshal(v)
	if err == nil {
		err = json.Unmarshal(data, &out)
	}
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func same(t *testing.T, what string, got, want any) {
	t.Helper()
	if got, want = plain(t, got), plain(t, want); !reflect.DeepEqual(got, want) {
		t.Errorf("%s: %v instead of %v", what, got, want)
	}
}

func texts(v any) []string {
	switch v := v.(type) {
	case nil:
		return []string{}
	case string:
		return []string{v}
	case []any:
		out := []string{}
		for _, x := range v {
			out = append(out, x.(string))
		}
		return out
	}
	panic(fmt.Sprintf("%T", v))
}

func sorted(all []string) []string {
	slices.Sort(all)
	return append([]string{}, all...)
}

func orNull(v any, there bool) any {
	if there {
		return v
	}
	return nil
}

func load(t *testing.T, path string, extensions []string) *txtab.Doc {
	d, err := (&txtab.Reader{Extensions: extensions}).Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func sameAttrs(t *testing.T, a *txtab.Attrs, want any) {
	t.Helper()
	for k, v := range want.(object) {
		if _, ok := v.([]any); ok {
			same(t, k, append([]string{}, a.Values(k)...), v)
		} else {
			got, ok := a.Lookup(k)
			same(t, k, orNull(got, ok), v)
		}
	}
}

// sameSome compares the entries that want names; all of them when it is empty.
func sameSome(t *testing.T, what string, got *txtab.Map[string], want any) {
	t.Helper()
	if len(want.(object)) == 0 {
		same(t, what, got, want)
	}
	for k, v := range want.(object) {
		x, ok := got.Lookup(k)
		same(t, what+" "+k, orNull(x, ok), v)
	}
}

func checkDoc(t *testing.T, e object, d *txtab.Doc) {
	x := e["expect"].(object)
	if x["recognized"] == false {
		same(t, "recognized", d.Recognized, false)
		return
	}
	if x["parse"] == "fail" {
		if d.Error == nil {
			t.Fatalf("no error instead of %v", x["error_kind"])
		}
		same(t, "error", d.Error.Code, x["error_kind"])
		return
	}
	if d.Error != nil {
		t.Fatal(d.Error)
	}
	codes := func(keep func(*txtab.Diagnostic) bool) []string {
		var out []string
		for _, x := range d.Diagnostics {
			if keep(x) {
				out = append(out, x.Code)
			}
		}
		return sorted(out)
	}
	if w, ok := x["warnings"]; ok {
		same(t, "warnings", codes(func(x *txtab.Diagnostic) bool { return x.Severity() == txtab.Warn }), sorted(texts(w)))
	}
	same(t, "verify_errors", codes((*txtab.Diagnostic).ValidatorOnly), sorted(texts(x["verify_errors"])))
	same(t, "verified", d.Verified(), x["verify"] == nil || x["verify"] == "ok")
	if v, ok := x["version"]; ok {
		same(t, "version", d.Version, v)
	}
	if v, ok := x["first_line"]; ok {
		sameAttrs(t, &d.FirstLine, v)
	}
	if v, ok := x["meta"]; ok {
		sameSome(t, "meta", &d.Meta, v)
	}
	if v, ok := x["notes"]; ok {
		want := v.([]any)
		if len(d.Notes) != len(want) {
			t.Fatalf("%d notes instead of %d", len(d.Notes), len(want))
		}
		for i, n := range d.Notes {
			checkNote(t, n, want[i].(object))
		}
	}
	if v, ok := x["sql"]; ok {
		all := []object{}
		for _, s := range d.SQL {
			o := object{"table": orNull(s.Table, s.Table >= 0), "keyword": s.Keyword, "dialect": s.Dialect}
			if s.Script != "" {
				o["reference"] = s.Script
			} else {
				o["statement"] = s.Statement
			}
			all = append(all, o)
		}
		same(t, "sql", all, v)
	}
	if v, ok := x["table_count"]; ok {
		same(t, "table_count", len(d.Tables), v)
	}
	tables, _ := x["tables"].([]any)
	if len(d.Tables) < len(tables) {
		t.Fatalf("%d tables", len(d.Tables))
	}
	for i, want := range tables {
		for k, v := range want.(object) {
			checkTable(t, d.Tables[i], k, v)
		}
	}
}

func checkNote(t *testing.T, n *txtab.Note, want object) {
	for k, v := range want {
		switch k {
		case "table":
			same(t, k, orNull(n.Table, n.Table >= 0), v)
			continue
		case "text":
			same(t, k, n.Text, v)
			continue
		case "row":
			if _, written := v.(string); !written {
				same(t, k, orNull(n.Row, n.Row >= 0), v)
				continue
			}
		}
		if _, ok := v.([]any); !ok {
			got, there := n.Keys.Lookup(k)
			same(t, k, orNull(got, there), v)
		} else {
			same(t, k, n.Keys.Values(k), v)
		}
	}
}

func checkTable(t *testing.T, got *txtab.Table, k string, v any) {
	column := func(name string) *txtab.Column {
		c := got.Column(name)
		if p, err := strconv.Atoi(name); c == nil && err == nil {
			c = got.ColumnAt(p)
		}
		if c == nil {
			t.Fatalf("no column %s", name)
		}
		return c
	}
	sets := func(all [][]string) [][]string { return append([][]string{}, all...) }
	parts, _ := v.(object)
	switch k {
	case "records":
		for i, want := range parts {
			n, _ := strconv.Atoi(i)
			same(t, "record "+i, got.Records[n], want)
		}
	case "bindings":
		for name, want := range parts {
			p := column(name).Position
			same(t, "binding "+name, orNull(p, p >= 0), want)
		}
	case "attrs":
		for name, want := range parts {
			sameAttrs(t, &column(name).Attrs, want)
		}
	case "parsed":
		for name, want := range parts {
			all := []any{}
			for _, p := range column(name).Parsed {
				if p.Parts != nil {
					all = append(all, p.Parts)
				} else {
					all = append(all, p.Value)
				}
			}
			same(t, "parsed "+name, all, want)
		}
	case "meta":
		sameSome(t, k, &got.Meta, v)
	case "name":
		same(t, k, orNull(got.Name, got.Name != ""), v)
	case "rows":
		same(t, k, orNull(got.Rows, got.Rows >= 0), v)
	case "rows_read":
		same(t, k, orNull(len(got.Records), got.Read), v)
	case "header":
		same(t, k, got.Header, v == 1.0)
	case "header_cells":
		same(t, k, got.HeaderCells, v)
	case "primary_key":
		same(t, k, got.PrimaryKey, v)
	case "unique":
		same(t, k, sets(got.Unique), v)
	case "index":
		same(t, k, sets(got.Index), v)
	case "labels":
		same(t, k, got.Labels, v)
	case "links":
		same(t, k, got.Links, v)
	case "foreign_keys":
		var have, want []string
		for _, f := range got.ForeignKeys {
			have = append(have, fmt.Sprint(f.Columns, f.Table, f.Target, orNull(f.OnDelete, f.OnDelete != ""), orNull(f.OnUpdate, f.OnUpdate != "")))
		}
		for _, x := range v.([]any) {
			f := x.(object)
			want = append(want, fmt.Sprint(f["columns"], f["table"], f["target"], f["on_delete"], f["on_update"]))
		}
		same(t, k, sorted(have), sorted(want))
	default:
		t.Errorf("the runner does not check %s", k)
	}
}

func TestCore(t *testing.T) {
	each(t, "core", func(t *testing.T, e object, path string) { checkDoc(t, e, load(t, path, []string{})) })
}

func TestCoreWithAllExtensions(t *testing.T) {
	each(t, "core", func(t *testing.T, e object, path string) { checkDoc(t, e, load(t, path, nil)) })
}

func TestExtensions(t *testing.T) {
	each(t, "extensions", func(t *testing.T, e object, path string) { checkDoc(t, e, load(t, path, texts(e["extensions"]))) })
}

// An extension never changes what the core reads.
func TestExtensionsChangeNoRecords(t *testing.T) {
	each(t, "extensions", func(t *testing.T, e object, path string) {
		if strings.HasSuffix(path, ".zip") {
			return
		}
		core, all := load(t, path, []string{}), load(t, path, nil)
		if !core.OK() {
			t.Fatal(core.Error)
		}
		for i, a := range core.Tables {
			if b := all.Tables[i]; b.Keys.Get("storage") != "columns" && !reflect.DeepEqual(a.Records, b.Records) {
				t.Error("other records")
			}
		}
	})
}

func TestVocabulariesAreThoseOfTheSpecification(t *testing.T) {
	for _, name := range []string{"core.json", "extensions.json", "ddl.json"} {
		own, err1 := os.ReadFile(filepath.Join("data", name))
		its, err2 := os.ReadFile(filepath.Join(spec(t), "spec", name))
		if err1 != nil || err2 != nil || !bytes.Equal(bytes.ReplaceAll(own, []byte("\r"), nil), bytes.ReplaceAll(its, []byte("\r"), nil)) {
			t.Errorf("data/%s is not that of the specification: scripts/fetch-spec", name)
		}
	}
}

func sameFile(t *testing.T, got []byte, path string) {
	t.Helper()
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s:\n%s\n--- instead of\n%s", filepath.Base(path), got, want)
	}
}

func TestSQL(t *testing.T) {
	all := txtab.Dialects()
	same(t, "dialects", len(all), 8)
	each(t, "sql", func(t *testing.T, e object, path string) {
		d := load(t, path, nil)
		has := func(list, db string) bool { return slices.Contains(texts(e[list]), db) }
		script := d.Script
		if e["schemas"] == true {
			script = d.ScriptInSchemas
		}
		for _, db := range all {
			s, err := script(db)
			if has("refused", db) {
				if err == nil {
					t.Errorf("%s: not refused", db)
				}
				continue
			}
			if err != nil {
				t.Errorf("%s: %v", db, err)
				continue
			}
			var text bytes.Buffer
			for _, q := range s.Before {
				text.WriteString(q + ";\n")
			}
			text.WriteString("-- data\n")
			for _, q := range s.After {
				text.WriteString(q + ";\n")
			}
			sameFile(t, text.Bytes(), strings.TrimSuffix(path, "txtab")+db+".sql")
			empty, _ := txtab.Parse([]byte("# texttables=1\n")).Script(db)
			if (len(s.Notes) > len(empty.Notes)) != has("reported", db) {
				t.Errorf("%s: reported %q", db, s.Notes)
			}
		}
		before, _ := e["before"].(object)
		for db, want := range before {
			s, err := d.Script(db)
			if err != nil {
				t.Fatal(err)
			}
			same(t, db, s.Before, texts(want))
		}
		extract, _ := e["extract"].(object)
		for db, want := range extract {
			for _, k := range []string{"sql-pre-data", "sql-post-data", "sql-dql"} {
				got, err := d.SQLFor(db, k)
				if err != nil {
					t.Error(err)
				}
				same(t, db+" "+k, append([]string{}, got...), texts(want.(object)[k]))
			}
		}
		for _, db := range texts(e["extract_error"]) {
			if _, err := d.SQLFor(db); err == nil {
				t.Errorf("%s: extracted", db)
			}
		}
	})
}

func recordsOf(t *testing.T, v any) (out []txtab.Record) {
	data, _ := json.Marshal(v)
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func valuesOf(v any) []string {
	switch v := v.(type) {
	case bool:
		if v {
			return []string{"1"}
		}
		return nil
	case float64:
		return []string{strconv.Itoa(int(v))}
	}
	return texts(v)
}

// attrsOf reads an object in the order of its keys, or a list of pairs.
func attrsOf(t *testing.T, data json.RawMessage) (out txtab.Attrs) {
	var pairs [][2]any
	if data != nil && json.Unmarshal(data, &pairs) != nil {
		var m txtab.Map[any]
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatal(err)
		}
		for k, v := range m.All() {
			pairs = append(pairs, [2]any{k, v})
		}
	}
	for _, p := range pairs {
		out.Set(p[0].(string), valuesOf(p[1])...)
	}
	return out
}

func writeNew(t *testing.T, e object) ([]byte, error) {
	var tables []*txtab.NewTable
	for _, x := range e["tables"].([]any) {
		o := x.(object)
		n := &txtab.NewTable{Name: o["name"].(string), Rows: txtab.Records(recordsOf(t, o["rows"])), Lines: texts(o["lines"])}
		raw := e["raw"].([]rawTable)[len(tables)]
		n.Keys = attrsOf(t, raw.Keys)
		for _, c := range raw.Columns {
			n.Columns = append(n.Columns, attrsOf(t, c))
		}
		tables = append(tables, n)
	}
	var out bytes.Buffer
	_, err := txtab.Write(&out, tables, texts(e["lines"])...)
	return out.Bytes(), err
}

// rawTable keeps the order of keys.
type rawTable struct {
	Keys    json.RawMessage
	Columns []json.RawMessage
}

func rawTables(t *testing.T) map[string][]rawTable {
	data, err := os.ReadFile(filepath.Join(spec(t), "fixtures", "write", "fixtures.json"))
	if err != nil {
		t.Fatal(err)
	}
	var all struct {
		Entries []struct {
			ID     string
			Tables []rawTable
		}
	}
	if err := json.Unmarshal(data, &all); err != nil {
		t.Fatal(err)
	}
	out := map[string][]rawTable{}
	for _, e := range all.Entries {
		out[e.ID] = e.Tables
	}
	return out
}

func edit(t *testing.T, e object, path string) ([]byte, error) {
	f, err := txtab.OpenEditor(path)
	if err != nil {
		return nil, err
	}
	index := func(v any) int { return int(v.(float64)) }
	put := func(tab *txtab.EditTable, r *txtab.Row, v any) {
		for c, x := range v.(object) {
			p, err := strconv.Atoi(c)
			if err != nil {
				p = tab.Table.Find(c)
			}
			r.Values[p] = txtab.Null()
			if s, ok := x.(string); ok {
				r.Values[p] = txtab.Text(s)
			}
		}
	}
	for _, x := range e["edits"].([]any) {
		x := x.(object)
		tab := f.Tables[index(x["table"])]
		var err error
		if order, ok := x["order"].([]any); ok {
			var rows []*txtab.Row
			for _, i := range order {
				rows = append(rows, tab.Rows[index(i)])
			}
			tab.Rows = rows
		} else if i, ok := x["remove"]; ok {
			tab.Rows = slices.Delete(tab.Rows, index(i), index(i)+1)
		} else if v, ok := x["add"]; ok {
			var r *txtab.Row
			if r, err = tab.Add(nil); err == nil {
				put(tab, r, v)
				if x["at"] != nil {
					tab.Rows = slices.Insert(tab.Rows[:len(tab.Rows)-1], index(x["at"]), r)
				}
			}
		} else if v, ok := x["set"]; ok {
			put(tab, tab.Rows[index(x["row"])], v)
		} else {
			for _, pair := range x["keys"].([]any) {
				key, v := pair.([]any)[0].(string), valuesOf(pair.([]any)[1])
				if c, ok := x["column"]; ok {
					err = tab.SetColumn(c.(string), key, v...)
				} else {
					err = tab.Set(key, v...)
				}
				if err != nil {
					return nil, err
				}
			}
		}
		if err != nil {
			return nil, err
		}
	}
	return f.Bytes()
}

func TestWrite(t *testing.T) {
	raw := rawTables(t)
	each(t, "write", func(t *testing.T, e object, path string) {
		id := e["id"].(string)
		isNew := strings.HasPrefix(id, "new/")
		var got []byte
		var err error
		if isNew {
			e["raw"] = raw[id]
			got, err = writeNew(t, e)
		} else {
			got, err = edit(t, e, path)
			path = strings.TrimSuffix(path, "txtab") + "expected.txtab"
		}
		if e["error"] == true {
			if err == nil {
				t.Error("not refused")
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		sameFile(t, got, path)
		d := (&txtab.Reader{FS: os.DirFS(filepath.Dir(path))}).Parse(got)
		if !d.OK() || isNew && (!d.Verified() || len(d.Warnings()) > 0) {
			t.Errorf("%v", d.Diagnostics)
		}
		if isNew {
			for i, x := range e["tables"].([]any) {
				same(t, "read back", append([]txtab.Record{}, d.Tables[i].Records...), x.(object)["rows"])
			}
		}
	})
}
