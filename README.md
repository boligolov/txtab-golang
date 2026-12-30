# txtab-golang

Go library for **Text Tables** (`.txtab`), CSV that describes itself. It reads all of Text Tables 1 (draft) with its extensions, checks files, writes new ones, changes existing ones, and makes SQL tables from them. It never runs SQL. It needs Go 1.24 and `golang.org/x/text`.

- Specification and guide: [texttables.dev](https://texttables.dev), source in [boligolov/txtab](https://github.com/boligolov/txtab)
- The `txtab` command, with backup and restore of databases, is in [txtab-rust](https://github.com/boligolov/txtab-rust).

```sh
go get github.com/boligolov/txtab-golang
```

## Read and check

```go
import txtab "github.com/boligolov/txtab-golang"

doc, err := txtab.Load("orders.txtab") // .txtab or .txtab.zip, with the files it refers to; err is that of the disk
doc.OK(), doc.Error                    // readable? if not, why
doc.Verified(), doc.Diagnostics        // does it break its own description, and where

t := doc.Table("orders")               // nil when there is none
t.HeaderCells, t.Records               // texts as written: Value{Text, Null}
t.Column("amount").Attrs.Get("unit")   // attributes of a column line
t.PrimaryKey, t.ForeignKeys, t.Labels, t.Meta
t.Aggregates, t.Links                  // from the extensions, as is Parsed of a column
doc.Notes, doc.SQL

txtab.Parse(data)                      // the same from bytes
txtab.Peek(data)                       // the description without the data, as it is written
doc.Markdown("Orders")                 // the description as a page for people
```

Values are not converted: `type` of a column says what they are, and `Parsed` has what `parse-as` asks for. `Reader` has the options: an `fs.FS` with the files a document refers to, and the extensions to know.

## Write

```go
orders := &txtab.NewTable{
	Name: "orders",
	Columns: []txtab.Attrs{
		txtab.NewAttrs("name", "id", "type", "long"),
		txtab.NewAttrs("name", "amount", "type", "decimal(12,2)", "unit", "USD"),
	},
	Keys: txtab.NewAttrs("primary-key", "id"),
	Rows: txtab.Records([]txtab.Record{
		{txtab.Text("1"), txtab.Text("5.00")},
		{txtab.Text("2"), txtab.Null()},
	}),
}
counts, err := txtab.WriteFile("orders.txtab", []*txtab.NewTable{orders}, "meta-source crm export") // or .txtab.zip
```

Null markers, escapes and quotes are chosen by the data. `Rows` is an `iter.Seq2[Record, error]`, so the data does not have to fit in memory: it is gone through at least twice, and has to give the same records each time. `Write` writes to an `io.Writer`.

`txtab.Describe(data, "orders.csv", "", "")` gives the text of a `.txtab` that describes a CSV file next to it, without changing the CSV.

## Change

Changing a file keeps the rest of it: comments, notes, unknown lines, the way values are written.

```go
e, err := txtab.OpenEditor("orders.txtab")
t := e.Table("orders")
slices.Reverse(t.Rows)                             // an ordinary slice; notes and comments move with their records
err = t.SetValue(0, "amount", txtab.Text("5.00"))
err = t.SetColumn("amount", "unit", "USD")
data, err := e.Bytes()                             // rows=, order= and aggregates are corrected or dropped
```

## SQL

```go
doc.SQLFor("postgres")                // what is written in the file for this database
doc.SQLFor("postgres", "sql-dql")     // only the queries

s, err := doc.Script("postgres")      // CREATE TABLE from the description, with the file's own SQL in its place
s.Before, s.After, s.Notes            // statements before and after the data, and what the database cannot do
for q, err := range s.Statements() {} // the same with INSERT statements for the data, in the order to run them
```

Dialects: postgres, mysql, mariadb, mssql, oracle, clickhouse, duckdb, sqlite. A file may come from anyone: look at `doc.SQL` before you run what is written in it.

What cannot be written, changed or made in a database is refused with a `*txtab.Error`.

## Build from source

The code is driven by the vocabularies of the specification: [core.json](https://texttables.dev/spec/core.json), [extensions.json](https://texttables.dev/spec/extensions.json) and [ddl.json](https://texttables.dev/spec/ddl.json). There is no copy of them in this repository. Download them after cloning, and again when the specification changes:

```sh
scripts/fetch-spec.sh
powershell -ExecutionPolicy Bypass -File scripts/fetch-spec.ps1   # Windows
```

`go get` takes a module as it is in git, so a release is a tagged commit, outside the branch, that has the files:

```sh
scripts/fetch-spec.sh
go test ./...
git switch --detach
git add -f data
git commit -m "Release v1.0.0"
git tag v1.0.0
git push origin v1.0.0
git switch -   # git removes data/ here: download it again
```

## Tests

```sh
go test ./...
```

They run the fixtures of the specification from `../texttables`, or from `$TXTAB_SPEC`.

## Layout

| File | What |
| --- | --- |
| `txtab.go`, `model.go`, `attrs.go`, `diagnostic.go` | The way in, and what a file becomes: `Doc`, `Table`, `Column` |
| `lines.go`, `read.go`, `check.go`, `types.go`, `num.go` | The core: lines, records, keys, types |
| `extensions.go`, `formats.go`, `archive.go`, `files.go` | The extensions, archives, files a document refers to |
| `write.go`, `edit.go`, `describe.go` | A new file, a changed file, a description of a CSV |
| `ddl.go` | SQL |
| `markdown.go` | Markdown |
| `vocab.go`, `data/` | `core.json`, `extensions.json`, `ddl.json`: the vocabularies, downloaded by `scripts/fetch-spec` |
