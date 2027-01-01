# Contributing

Bug reports and questions are as welcome as code: [open an issue](https://github.com/boligolov/txtab-golang/issues). A small file that shows the problem helps most.

What the format means is decided in the [specification](https://github.com/boligolov/txtab). If you would like the format itself to change, open the issue there.

## Get the code

The tests use the files of the specification, so keep the two repositories side by side:

```sh
git clone https://github.com/boligolov/txtab texttables
git clone https://github.com/boligolov/txtab-golang
cd txtab-golang
```

If the specification is somewhere else, put its path in `TXTAB_SPEC`.

## Tests

```sh
gofmt -l .     # prints nothing when the formatting is right
go vet ./...
go test ./...
```

## Layout

| File | What |
| --- | --- |
| `txtab.go`, `model.go`, `attrs.go`, `diagnostic.go` | The way in, and what a file becomes: `Doc`, `Table`, `Column` |
| `lines.go`, `read.go`, `check.go`, `types.go`, `num.go` | The core: lines, records, keys, types |
| `extensions.go`, `formats.go`, `archive.go`, `files.go` | The extensions, archives, files a document refers to |
| `write.go`, `edit.go`, `describe.go` | A new file, a changed file, a description of a CSV |
| `ddl.go` | SQL |
| `markdown.go` | Markdown |
| `vocab.go`, `data/` | `core.json`, `extensions.json`, `ddl.json`: the vocabularies, updated by `scripts/fetch-spec` |

## Vocabularies

The code is driven by the vocabularies of the specification: [core.json](https://txtab.dev/spec/core.json), [extensions.json](https://txtab.dev/spec/extensions.json) and [ddl.json](https://txtab.dev/spec/ddl.json). Copies of them are in `data`. To take new versions when the specification changes:

```sh
scripts/fetch-spec.sh
powershell -ExecutionPolicy Bypass -File scripts/fetch-spec.ps1   # Windows
```
