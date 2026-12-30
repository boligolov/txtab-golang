package txtab

import (
	"bytes"
	"regexp"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/htmlindex"
)

const bom = "\xef\xbb\xbf"

func failure(code string, line int, detail string) *Diagnostic {
	return &Diagnostic{code, line, detail}
}

type token struct{ key, value string }

// tokens reads the key=value tokens of a system line.
func tokens(s string, line int) ([]token, *Diagnostic) {
	var out []token
	for s = strings.TrimLeft(s, " "); s != ""; s = strings.TrimLeft(s, " ") {
		end := strings.IndexAny(s, " =")
		if end < 0 || s[end] == ' ' {
			key, _, _ := strings.Cut(s, " ")
			return nil, failure("kv-malformed", line, "token without '=': "+key)
		}
		if end == 0 {
			return nil, failure("kv-malformed", line, "token without a key")
		}
		key, value := s[:end], ""
		if s = s[end+1:]; strings.HasPrefix(s, `"`) {
			var ok bool
			if value, s, ok = unquote(s[1:], '"'); !ok {
				return nil, failure("kv-malformed", line, "unterminated quote")
			}
			if s != "" && s[0] != ' ' {
				return nil, failure("kv-malformed", line, "text after a closing quote")
			}
		} else {
			value, s, _ = strings.Cut(s, " ")
		}
		out = append(out, token{key, value})
	}
	return out, nil
}

// unquote gives the text up to the closing quote, a doubled one being one, and what follows. The opening quote is
// already gone.
func unquote(s string, quote rune) (text, rest string, ok bool) {
	q := string(quote)
	from, doubled := 0, false
	for {
		i := strings.Index(s[from:], q)
		if i < 0 {
			return "", "", false
		}
		end := from + i
		if rest = s[end+len(q):]; !strings.HasPrefix(rest, q) {
			text = s[:end]
			if doubled {
				text = strings.ReplaceAll(text, q+q, q)
			}
			return text, rest, true
		}
		doubled, from = true, end+2*len(q)
	}
}

// bare is a value of leading or a label without its quotes.
func bare(v string) string {
	if strings.HasPrefix(v, `"`) {
		return strings.ReplaceAll(v[1:len(v)-1], `""`, `"`)
	}
	return v
}

var leadingToken = regexp.MustCompile(`\A([a-z][a-z0-9-]*)=("(?:[^"]|"")*"|[^" ][^ ]*|)(?: +|\z)`)

// leading gives the key=value tokens at the start of a note or a link, while the keys are known; the text after them;
// and how many keys are repeated.
func leading(s string, keys *Map[*keyDef]) (found Attrs, text string, again int) {
	s = strings.Trim(s, " ")
	for {
		m := leadingToken.FindStringSubmatch(s)
		if m == nil || !keys.Has(m[1]) && !isCustom(m[1]) {
			return found, s, again
		}
		k, v := m[1], bare(m[2])
		if d := keys.Get(k); d != nil && d.List {
			found.Add(k, v)
		} else {
			if d != nil && found.Has(k) {
				again++
			}
			found.Set(k, v)
		}
		s = s[len(m[0]):]
	}
}

// noteOf gives keys, text and the number of repeated keys of a note. A note is never malformed.
func noteOf(payload string) (keys Attrs, text string, again int) {
	keys, text, again = leading(payload, &core().Lines["note"].Keys)
	if text == "--" {
		text = ""
	}
	return keys, strings.Trim(strings.TrimPrefix(text, "-- "), " "), again
}

// splitLine gives the fields of one line: RFC 4180 within the line.
func splitLine(s string, delim, quote rune, line int) ([]string, *Diagnostic) {
	d, q := string(delim), string(quote)
	out := make([]string, 0, strings.Count(s, d)+1)
	for {
		if quote != 0 && strings.HasPrefix(s, q) {
			v, rest, ok := unquote(s[len(q):], quote)
			if !ok {
				return nil, failure("quote-malformed", line, "no closing quote on the line")
			}
			out = append(out, v)
			if rest == "" {
				return out, nil
			}
			if s, ok = strings.CutPrefix(rest, d); !ok {
				return nil, failure("quote-malformed", line, "text after a closing quote")
			}
			continue
		}
		v, rest, more := strings.Cut(s, d)
		out = append(out, v)
		if !more {
			return out, nil
		}
		s = rest
	}
}

// csvRecords reads RFC 4180 records of another file; quoted fields may span lines.
func csvRecords(s string, delim, quote rune, each func(line int, fields []string) *Diagnostic) *Diagnostic {
	d, q := string(delim), string(quote)
	for line := 1; s != ""; {
		start, fields := line, []string(nil)
		for more := true; more; {
			var v string
			if quote != 0 && strings.HasPrefix(s, q) {
				var ok bool
				if v, s, ok = unquote(s[len(q):], quote); !ok {
					return failure("quote-malformed", start, "no closing quote")
				}
				line += strings.Count(v, "\n")
				if s, more = strings.CutPrefix(s, d); !more && s != "" {
					rest, ok := strings.CutPrefix(strings.TrimPrefix(s, "\r"), "\n")
					if !ok {
						return failure("quote-malformed", start, "text after a closing quote")
					}
					s = rest
				}
			} else {
				end := strings.IndexAny(s, d+"\n")
				if end < 0 {
					end = len(s)
				}
				v = s[:end]
				if s, more = strings.CutPrefix(s[end:], d); !more {
					s, v = strings.TrimPrefix(s, "\n"), strings.TrimSuffix(v, "\r")
				}
			}
			fields = append(fields, v)
		}
		line++
		if f := each(start, fields); f != nil {
			return f
		}
	}
	return nil
}

func unescape(v string) string {
	if !strings.Contains(v, `\`) {
		return v
	}
	names := core().Names.Escape.Get("backslash")
	var out strings.Builder
	for i := 0; i < len(v); i++ {
		if v[i] == '\\' && i+1 < len(v) {
			if x, ok := names[v[i:i+2]]; ok {
				out.WriteString(x)
				i++
				continue
			}
		}
		out.WriteByte(v[i])
	}
	return out.String()
}

// unsafePath says whether a path leads out of the directory of the file.
func unsafePath(path string) bool {
	for _, p := range core().Kinds["path"].UnsafePatterns {
		if p.MatchString(path) {
			return true
		}
	}
	depth := 0
	for s := range strings.SplitSeq(path, "/") {
		switch s {
		case "", ".":
		case "..":
			if depth--; depth < 0 {
				return true
			}
		default:
			depth++
		}
	}
	return false
}

// decode reads bytes in the encoding that their byte order mark tells, else in that of a label. known: the label is.
// valid: the bytes are, and there is no U+0000. marked: there was a byte order mark.
func decode(raw []byte, label string) (text string, known, valid, marked bool) {
	name := ""
	for mark, e := range map[string]string{bom: "utf-8", "\xff\xfe": "utf-16le", "\xfe\xff": "utf-16be"} {
		if rest, ok := bytes.CutPrefix(raw, []byte(mark)); ok {
			raw, name, marked = rest, e, true
			break
		}
	}
	var e encoding.Encoding
	if !marked {
		var err error
		if e, err = htmlindex.Get(label); err != nil || e == encoding.Replacement {
			return "", false, false, false
		}
		name, _ = htmlindex.Name(e)
	}
	switch name {
	case "utf-8":
		text, valid = string(raw), utf8.Valid(raw)
	case "utf-16le", "utf-16be":
		text, valid = fromUTF16(raw, name == "utf-16be")
	default:
		// a decoder puts U+FFFD in place of what is not valid, and does not say so
		b, err := e.NewDecoder().Bytes(raw)
		text = string(b)
		valid = err == nil && !strings.ContainsRune(text, utf8.RuneError)
	}
	return text, true, valid && !strings.Contains(text, "\x00"), marked
}

func fromUTF16(raw []byte, big bool) (string, bool) {
	if len(raw)%2 != 0 {
		return "", false
	}
	out := make([]byte, 0, len(raw))
	unit := func(i int) rune {
		if big {
			return rune(raw[i])<<8 | rune(raw[i+1])
		}
		return rune(raw[i+1])<<8 | rune(raw[i])
	}
	for i := 0; i < len(raw); i += 2 {
		r := unit(i)
		if utf16.IsSurrogate(r) {
			if i += 2; i >= len(raw) {
				return "", false
			}
			if r = utf16.DecodeRune(r, unit(i)); r == utf8.RuneError {
				return "", false
			}
		}
		out = utf8.AppendRune(out, r)
	}
	return string(out), true
}

// decodeFor reads the text of a file of a table; false when its encoding is not known.
func decodeFor(t *Table, raw []byte) (string, bool, *Diagnostic) {
	label, ok := t.Keys.Lookup("encoding")
	if !ok {
		label = "utf-8"
	}
	text, known, valid, _ := decode(raw, label)
	if known && !valid {
		return "", true, failure("encoding-invalid-bytes", t.Line, t.Reference)
	}
	return text, known, nil
}

// lines splits the text of a file; a line break at its end does not start another line.
func lines(text string) []string {
	out := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	for i, s := range out {
		out[i] = strings.TrimSuffix(s, "\r")
	}
	return out
}

func isSystem(s string) bool { return s == "#" || strings.HasPrefix(s, "# ") }

func isTable(s string) bool { return s == "# table" || strings.HasPrefix(s, "# table ") }
