# Text Tables for Go

**[txtab.dev](https://txtab.dev)** · [Guide](https://txtab.dev/guide/) · [Playground](https://txtab.dev/playground/) · [Specification](https://txtab.dev/spec/)

A CSV tells you the rows. It doesn't tell you whether `amount` is in dollars, why one value is empty, or which query made the file.

[Text Tables](https://txtab.dev) (`.txtab`) is a CSV with a few `#` lines that do. This library reads, checks, writes and changes such files, and makes database tables from them. It needs Go 1.24 or later, and its only dependency is `golang.org/x/text`.

Here is a whole file, `orders.txtab`. The examples below use it:

```
# texttables=1
# meta-source shop database
# table name=orders primary-key=id
# column name=id type=long
# column name=placed type=date
# column name=amount type=decimal(12,2) unit=USD
# column name=customer type=string
# note col=amount Empty until the invoice is issued
id;placed;amount;customer
1;2026-10-30;500.00;Smith, Ann
2;2026-10-31;550.50;Lee, Bo
# note Paid twice, refund pending
3;2026-11-01;;Doe, Jo
```

## Install

```sh
go get github.com/boligolov/txtab-golang@v1.0.0-beta.1
```

The package is called `txtab`:

```go
import txtab "github.com/boligolov/txtab-golang"
```

## Read and check a file

```go
doc, err := txtab.Load("orders.txtab") // .txtab.zip works too
if err != nil {
	log.Fatal(err) // the file could not be opened
}
if !doc.OK() {
	log.Fatal(doc.Error) // it was opened, but it is not a Text Tables file that can be read
}

// does the data agree with what the file says about itself?
for _, d := range doc.Diagnostics {
	fmt.Println(d)
}
fmt.Println(doc.Verified()) // true

orders := doc.Table("orders") // nil when there is no such table
fmt.Println(orders.Column("amount").Attrs.Get("unit")) // USD
for _, record := range orders.Records {
	amount := record[2]
	fmt.Println(record[3].Text, amount.Text, amount.Null)
}
// Smith, Ann 500.00 false
// Lee, Bo 550.50 false
// Doe, Jo  true
```

If somebody types the letter O instead of a zero, the diagnostics tell you which column it breaks and how:

```
line 6: type-mismatch: a value that does not fit the type: amount decimal(12,2) has "55O.50"
```

The line is that of the description which the data breaks, here the one of `amount`.

Values are texts, exactly as written, so a decimal doesn't lose digits. The `type` of a column tells you what to convert them to. `txtab.Parse(data)` reads bytes, and `txtab.Reader` has more options, such as an `fs.FS` for the files that a document refers to.

## Describe a CSV you already have

```go
data, err := os.ReadFile("export.csv")
if err != nil {
	log.Fatal(err)
}
description, err := txtab.Describe(data, "export.csv", "", "") // encoding and delimiter: "" finds them out
if err != nil {
	log.Fatal(err)
}
err = os.WriteFile("export.txtab", []byte(description), 0o644)
```

This guesses the types and writes a small file next to the CSV. The CSV itself doesn't change. Look through the guesses, then add the units and notes that only you know.

## Write a file

```go
people := &txtab.NewTable{
	Name: "people",
	Columns: []txtab.Attrs{
		txtab.NewAttrs("name", "id", "type", "long"),
		txtab.NewAttrs("name", "height", "type", "decimal(5,1)", "unit", "cm"),
	},
	Keys: txtab.NewAttrs("primary-key", "id"),
	Rows: txtab.Records([]txtab.Record{
		{txtab.Text("1"), txtab.Text("172.5")},
		{txtab.Text("2"), txtab.Null()},
	}),
}
_, err := txtab.WriteFile("people.txtab", []*txtab.NewTable{people}, "meta-source survey")
```

Quotes, escapes and the mark for an empty value are chosen for you. `Rows` is an `iter.Seq2[Record, error]`, so the data doesn't have to fit in memory. It is gone through at least twice and must give the same records each time. `txtab.Write` writes to an `io.Writer`.

## Change a file

```go
editor, err := txtab.OpenEditor("orders.txtab")
if err != nil {
	log.Fatal(err)
}
table := editor.Table("orders")
if err := table.SetValue(2, "amount", txtab.Text("75.00")); err != nil {
	log.Fatal(err)
}
if err := table.SetColumn("amount", "description", "With VAT"); err != nil {
	log.Fatal(err)
}
slices.Reverse(table.Rows) // an ordinary slice

data, err := editor.Bytes()
if err != nil {
	log.Fatal(err)
}
err = os.WriteFile("orders.txtab", data, 0o644)
```

Comments, notes and the way other values are written stay as they were. A note moves together with its record.

## Make a database table

```go
script, err := doc.Script("postgres")
if err != nil {
	log.Fatal(err)
}
fmt.Println(script.Before[0]) // the CREATE TABLE statement
fmt.Println(script.Notes)     // what this database can't do

// the same with INSERTs for the data, in the order to run
for statement, err := range script.Statements() {
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(statement)
}
```

You can use `postgres`, `mysql`, `mariadb`, `mssql`, `oracle`, `clickhouse`, `duckdb` and `sqlite`. The library only gives you the statements and never runs them. `doc.ScriptInSchemas` puts each table in the schema that the file names.

A file can also carry its own SQL. `doc.SQLFor("postgres")` gives it to you. Read it before you run it: a file may come from anyone.

## Also useful

| | |
| --- | --- |
| `doc.Notes`, `doc.SQL` | the notes and the SQL of the file |
| `orders.PrimaryKey`, `orders.ForeignKeys`, `orders.Labels`, `orders.Meta` | what the file says about a table |
| `orders.Aggregates`, `orders.Links` | totals and links |
| `doc.Markdown("Orders")` | a page of documentation in Markdown |
| `txtab.Peek(data)` | the description without the data |

When something can't be written, changed or made in a database, the error is a `*txtab.Error`.

## Learn more

- [The reference](https://pkg.go.dev/github.com/boligolov/txtab-golang) lists every type and function.
- [The guide](https://txtab.dev/guide/) explains the format, and the [playground](https://txtab.dev/playground/) lets you try it in the browser.
- [The `txtab` command](https://github.com/boligolov/txtab-rust/blob/master/cli/README.md) works with files and databases from the terminal.
- Something is unclear or broken? [Open an issue](https://github.com/boligolov/txtab-golang/issues).
- Want to change the library? See [CONTRIBUTING.md](CONTRIBUTING.md).

The format and the library are in beta: details may still change before 1.0. License: MIT.
