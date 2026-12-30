package txtab_test

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	txtab "github.com/boligolov/txtab-golang"
)

const orders = `# texttables=1
# table name=orders primary-key=id rows=2
# column name=id type=long
# column name=amount type=decimal(12,2) unit=USD
id;amount
2;5.00
# note col=amount paid twice
1;
`

func Example() {
	doc := txtab.Parse([]byte(orders))
	t := doc.Table("orders")
	fmt.Println(doc.Verified(), t.PrimaryKey, t.Column("amount").Attrs.Get("unit"))
	for _, r := range t.Records {
		fmt.Println(r[0].Text, r[1].Null)
	}
	// Output:
	// true [id] USD
	// 2 false
	// 1 true
}

func ExampleEditor() {
	e, err := txtab.NewEditor([]byte(orders), nil)
	if err != nil {
		panic(err)
	}
	t := e.Table("orders")
	slices.Reverse(t.Rows)
	t.SetValue(0, "amount", txtab.Text("7.50"))
	t.SetColumn("amount", "description", "With VAT")
	data, err := e.Bytes()
	if err != nil {
		panic(err)
	}
	fmt.Print(string(data))
	// Output:
	// # texttables=1
	// # table name=orders primary-key=id rows=2
	// # column name=id type=long
	// # column name=amount type=decimal(12,2) unit=USD description="With VAT"
	// id;amount
	// 1;7.50
	// 2;5.00
	// # note col=amount paid twice
}

func TestDialectVersions(t *testing.T) {
	for _, x := range []struct {
		written, target string
		want            bool
	}{
		{"postgres-17", "postgres-17-1", true}, {"postgres-17-1", "postgres-17", true}, {"postgres-17", "postgres", true},
		{"postgres-1", "postgres-17", false}, {"postgres-17-2", "postgres-17-1", false}, {"mysql", "postgres", false},
	} {
		if got := txtab.MatchesDialect(x.written, x.target); got != x.want {
			t.Errorf("%s for %s: %v", x.written, x.target, got)
		}
	}
	d := txtab.Parse([]byte("# texttables=1\n# table name=t\na\n1\n"))
	for _, dialect := range []string{"mysql-8.4", "postgres-", "Postgres"} {
		_, err := d.Script(dialect)
		mustRefuse(t, dialect, err)
		_, err = d.SQLFor(dialect)
		mustRefuse(t, dialect, err)
	}
}

func newTable(rows ...txtab.Record) *txtab.NewTable {
	return &txtab.NewTable{
		Name:    "t",
		Columns: []txtab.Attrs{txtab.NewAttrs("name", "id", "type", "int"), txtab.NewAttrs("name", "s", "type", "string")},
		Keys:    txtab.NewAttrs("primary-key", "id"),
		Rows:    txtab.Records(rows),
	}
}

func mustRefuse(t *testing.T, what string, err error) {
	t.Helper()
	var refused *txtab.Error
	if !errors.As(err, &refused) {
		t.Errorf("%s: %v instead of a refusal", what, err)
	}
}

func TestWriteFile(t *testing.T) {
	dir := t.TempDir()
	rows := []txtab.Record{{txtab.Text("1"), txtab.Text("a\nb")}, {txtab.Text("2"), txtab.Null()}, {txtab.Text("3"), txtab.Text("")}}
	for _, name := range []string{"t.txtab", "t.txtab.zip"} {
		path := filepath.Join(dir, name)
		for range 2 { // the second time over the first file
			counts, err := txtab.WriteFile(path, []*txtab.NewTable{newTable(rows...)}, "meta-source a test")
			if err != nil || !slices.Equal(counts, []int{3}) {
				t.Fatal(counts, err)
			}
		}
		d, err := txtab.Load(path)
		if err != nil || !d.Verified() || len(d.Diagnostics) > 0 {
			t.Fatal(err, d.Diagnostics)
		}
		same(t, name, d.Tables[0].Records, rows)
		before, _ := os.ReadFile(path)
		_, err = txtab.WriteFile(path, []*txtab.NewTable{newTable(txtab.Record{txtab.Text("x"), txtab.Null()})})
		mustRefuse(t, "not an int", err)
		if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
			t.Error("a failure changed the file")
		}
	}
	if all, _ := os.ReadDir(dir); len(all) != 2 {
		t.Errorf("temporary files are left: %v", all)
	}
	_, err := txtab.WriteFile(filepath.Join(dir, "t.csv"), nil)
	mustRefuse(t, "the name", err)
}

func TestLongDescriptionInAComment(t *testing.T) {
	table := newTable()
	for i := range 3000 {
		table.Lines = append(table.Lines, fmt.Sprintf("-- %d %s", i, strings.Repeat("я", 20)))
	}
	path := filepath.Join(t.TempDir(), "t.txtab.zip")
	if _, err := txtab.WriteFile(path, []*txtab.NewTable{table}); err != nil {
		t.Fatal(err)
	}
	if d, err := txtab.Load(path); err != nil || len(d.Diagnostics) > 0 {
		t.Error(err, d.Diagnostics)
	}
}

func TestWriteRefuses(t *testing.T) {
	write := func(table *txtab.NewTable, lines ...string) error {
		_, err := txtab.Write(new(bytes.Buffer), []*txtab.NewTable{table}, lines...)
		return err
	}
	mustRefuse(t, "a short record", write(newTable(txtab.Record{txtab.Text("1")})))
	mustRefuse(t, "bytes that are no text", write(newTable(txtab.Record{txtab.Text("1"), txtab.Text("\xff")})))
	mustRefuse(t, "U+0000", write(newTable(txtab.Record{txtab.Text("1"), txtab.Text("\x00")})))
	mustRefuse(t, "a line break", write(newTable(), "meta-a b\nc"))
	table := newTable()
	table.Keys.Set("delim", ",")
	mustRefuse(t, "delim", write(table))

	calls := 0
	table = newTable()
	table.Rows = func(yield func(txtab.Record, error) bool) {
		for calls++; calls > 1; {
			yield(txtab.Record{txtab.Text("1"), txtab.Null()}, nil)
			return
		}
	}
	mustRefuse(t, "data that changes", write(table))

	broken := errors.New("the source is broken")
	table.Rows = func(yield func(txtab.Record, error) bool) { yield(nil, broken) }
	if err := write(table); !errors.Is(err, broken) {
		t.Error(err)
	}
}

func TestDowngrade(t *testing.T) {
	table := newTable(txtab.Record{txtab.Text("1"), txtab.Null()}, txtab.Record{txtab.Text("n/a"), txtab.Null()})
	table.Downgrade = func(column int, value string, a *txtab.Attrs) bool {
		if column != 0 || value != "n/a" {
			t.Error(column, value)
		}
		a.Set("type", "string")
		return true
	}
	var out bytes.Buffer
	if _, err := txtab.Write(&out, []*txtab.NewTable{table}); err != nil {
		t.Fatal(err)
	}
	same(t, "type", txtab.Parse(out.Bytes()).Tables[0].Column("id").Attrs.Get("type"), "string")
	same(t, "the caller's own attributes", table.Columns[0].Get("type"), "int")
}

func TestReferences(t *testing.T) {
	files := fstest.MapFS{"t.csv": {Data: []byte("a,b\n1,2\n")}}
	data := []byte("# texttables=1\n# table name=t reference=t.csv delim=comma rows=1\n# column name=a type=int\n")
	d := (&txtab.Reader{FS: files}).Parse(data)
	if !d.Verified() || len(d.Tables[0].Records) != 1 {
		t.Error(d.Diagnostics)
	}
	same(t, "without files", txtab.Parse(data).Tables[0].Read, false)
	s, err := txtab.Parse(data).Script("sqlite")
	if err != nil {
		t.Fatal(err)
	}
	var last error
	for _, err := range s.Statements() {
		last = err
	}
	mustRefuse(t, "data that was not read", last)
}

func TestTableWithoutANameKeepsItsData(t *testing.T) {
	d := txtab.Parse([]byte("# texttables=1\n# table rows=1\n# sql-pre-data sqlite CREATE TABLE x (id int)\nid\n1\n"))
	s, err := d.Script("sqlite")
	if err != nil {
		t.Fatal(err)
	}
	for _, err := range s.Statements() {
		mustRefuse(t, "a table without a name", err)
	}
}

func TestStatements(t *testing.T) {
	var rows []txtab.Record
	for i := range 1001 {
		rows = append(rows, txtab.Record{txtab.Text(fmt.Sprint(i)), txtab.Text("it's")})
	}
	var out bytes.Buffer
	if _, err := txtab.Write(&out, []*txtab.NewTable{newTable(rows...)}); err != nil {
		t.Fatal(err)
	}
	s, err := txtab.Parse(out.Bytes()).Script("mysql-8")
	if err != nil {
		t.Fatal(err)
	}
	var heads []string
	for q, err := range s.Statements() {
		if err != nil {
			t.Fatal(err)
		}
		heads = append(heads, strings.Join(strings.Fields(q)[:2], " "))
	}
	same(t, "statements", heads, []string{"set time_zone", "set sql_mode", "create table", "insert into", "insert into", "insert into"})
	for range s.Statements() {
		break // stopping early is no panic
	}
	_, err = txtab.Parse(out.Bytes()).Script("db2")
	mustRefuse(t, "a dialect without rules", err)
}

func TestPeek(t *testing.T) {
	want := "# texttables=1\n# table name=orders primary-key=id rows=2\n# column name=id type=long\n# column name=amount type=decimal(12,2) unit=USD\n"
	got, err := txtab.Peek([]byte(orders))
	if err != nil || strings.TrimSpace(got) != strings.TrimSpace(want) {
		t.Errorf("%q %v", got, err)
	}
	if _, err := txtab.Peek([]byte("a,b\n")); !errors.Is(err, txtab.ErrNotTextTables) {
		t.Error(err)
	}
}

func TestDescribe(t *testing.T) {
	csv := []byte("id;Цена, руб;code;day\n1;1.50;007;2024-01-31\n2;NA;010;\n")
	got, err := txtab.Describe(csv, "my orders.csv", "", "")
	if err != nil {
		t.Fatal(err)
	}
	want := `# texttables=1
# table name=my_orders reference="my orders.csv" delim=semicolon rows=2
# column name=id type=int
# column name=column_1 title="Цена, руб" type=decimal null=NA
# column name=code type=string
# column name=day type=date
`
	if got != want {
		t.Errorf("%s", got)
	}
	d := (&txtab.Reader{FS: fstest.MapFS{"my orders.csv": {Data: csv}}}).Parse([]byte(got))
	if !d.Verified() || len(d.Diagnostics) > 0 {
		t.Error(d.Diagnostics)
	}
	_, err = txtab.Describe([]byte("a,b\n1\n"), "x.csv", "", ",")
	mustRefuse(t, "records of other lengths", err)
	_, err = txtab.Describe([]byte("a\n\xff\n"), "x.csv", "", "")
	mustRefuse(t, "bytes that are not UTF-8", err)
}

func TestIdentifier(t *testing.T) {
	used := map[string]bool{}
	var got []string
	for _, n := range []string{"id", "id", "Größe (m²)", "2024", "Цена", "a-b"} {
		got = append(got, txtab.Identifier(n, used))
	}
	same(t, "names", got, []string{"id", "id_2", "Groe_m2", "column_2024", "column_4", "a_b"})
}

func TestEditorKeepsAFileThatIsNotChanged(t *testing.T) {
	for _, s := range []string{orders, strings.ReplaceAll(orders, "\n", "\r\n"), "\ufeff" + orders, strings.TrimSuffix(orders, "\n"), strings.Replace(orders, "\n", "\r\n", 2)} {
		e, err := txtab.NewEditor([]byte(s), nil)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := e.Bytes(); err != nil || string(got) != s {
			t.Errorf("%q %v", got, err)
		}
	}
	if _, err := txtab.NewEditor([]byte("a;b\n"), nil); !errors.Is(err, txtab.ErrNotTextTables) {
		t.Error(err)
	}
}

func TestMarkdown(t *testing.T) {
	got := txtab.Parse([]byte(orders)).Markdown("Orders <1>")
	for _, s := range []string{"# Orders \\<1\\>\n", "| `amount` | `decimal(12,2)` | USD |", "- record 1, `amount`: paid twice", "- Primary key: `id`"} {
		if !strings.Contains(got, s) {
			t.Errorf("no %q in\n%s", s, got)
		}
	}
}

// Nothing in a file may end in a panic.
func FuzzParse(f *testing.F) {
	f.Add([]byte(orders))
	f.Add([]byte("# texttables=1\n# table name=t primary-key=a\n# column name=a type=double min=1e5 max=1e9 agg=sum\n# agg-sum a=3\n# label col=a 1 one\n# page a\na\n1e0\n2\n"))
	f.Add([]byte("# texttables=1 delim=comma\na,b\n1,\"2\"\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		start := time.Now()
		defer func() {
			if took := time.Since(start); took > 3*time.Second {
				t.Errorf("%v for %q", took, data)
			}
		}()
		d := txtab.Parse(data)
		d.Markdown("x")
		if d.OK() {
			for _, db := range txtab.Dialects() {
				if s, err := d.Script(db); err == nil {
					for range s.Statements() {
					}
				}
			}
			e, err := txtab.NewEditor(data, nil)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := e.Bytes(); err != nil || !bytes.Equal(got, data) {
				t.Errorf("%q %v", got, err)
			}
		}
		(&txtab.Reader{}).ParseArchive(data)
	})
}

func big(b *testing.B) []byte {
	table := newTable()
	table.Columns = append(table.Columns, txtab.NewAttrs("name", "at", "type", "datetime"), txtab.NewAttrs("name", "x", "type", "decimal(10,2)"))
	var rows []txtab.Record
	for i := range 200_000 {
		rows = append(rows, txtab.Record{txtab.Text(fmt.Sprint(i)), txtab.Text("some text; here"), txtab.Text("2024-01-31T10:20:30"), txtab.Text("12.50")})
	}
	table.Rows = txtab.Records(rows)
	var out bytes.Buffer
	if _, err := txtab.Write(&out, []*txtab.NewTable{table}); err != nil {
		b.Fatal(err)
	}
	return out.Bytes()
}

func BenchmarkParse(b *testing.B) {
	data := big(b)
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		if !txtab.Parse(data).Verified() {
			b.Fatal("not verified")
		}
	}
}

func TestStatementsInSchemas(t *testing.T) {
	d := txtab.Parse([]byte("# texttables=1\n# table name=a schema=\"H R\" sql-name=\"order items\"\n# column name=id sql-name=\"Item No\" type=int identity=1\nid\n5\n"))
	for table, script := range map[string]func(string) (*txtab.Script, error){"[order items]": d.Script, "[H R].[order items]": d.ScriptInSchemas} {
		s, err := script("mssql")
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for q, err := range s.Statements() {
			if err != nil {
				t.Fatal(err)
			}
			if strings.HasPrefix(q, "insert") || strings.HasPrefix(q, "set") {
				got = append(got, q)
			}
		}
		want := []string{"set identity_insert " + table + " on", "insert into " + table + " ([Item No]) values\n(5)", "set identity_insert " + table + " off"}
		if !slices.Equal(got, want) {
			t.Errorf("%q", got)
		}
	}
}
