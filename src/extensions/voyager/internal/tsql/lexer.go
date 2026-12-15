// Package tsql extracts a schema model from SSMS-style T-SQL exports.
//
// It is not a full T-SQL grammar. It splits batches on GO, tokenizes each
// batch, and recognizes the statement shapes SSMS "Generate Scripts" emits.
// Anything it cannot classify is reported as Unparsed so the caller can
// escalate instead of guessing.
package tsql

import (
	"strings"
	"unicode"
)

type Kind int

const (
	Word   Kind = iota // keyword or bare identifier
	Ident              // [bracketed] or "quoted" identifier, unquoted in Text
	String             // 'literal' or N'literal', Text is the raw literal
	Number             // 123, 1.5, 0x1F
	Var                // @name or @@name
	Temp               // #name or ##name
	Punct              // single punctuation char, or a two-char operator
)

type Token struct {
	Kind  Kind
	Text  string
	Start int // byte offset in the batch
	End   int
}

// Upper is the upper-cased text of a Word token, or "" otherwise.
func (t Token) Upper() string {
	if t.Kind != Word {
		return ""
	}
	return strings.ToUpper(t.Text)
}

// Is reports whether t is the keyword kw (case-insensitive).
func (t Token) Is(kw string) bool { return t.Kind == Word && strings.EqualFold(t.Text, kw) }

// IsPunct reports whether t is the punctuation p.
func (t Token) IsPunct(p string) bool { return t.Kind == Punct && t.Text == p }

// Name is the identifier text of a Word or Ident token.
func (t Token) Name() string { return t.Text }

// Lex tokenizes one batch. Comments and whitespace are dropped.
func Lex(src string) []Token {
	var toks []Token
	i, n := 0, len(src)
	for i < n {
		c := src[i]
		switch {
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			i++
		case c == '-' && i+1 < n && src[i+1] == '-':
			for i < n && src[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < n && src[i+1] == '*':
			depth := 0
			for i < n {
				if i+1 < n && src[i] == '/' && src[i+1] == '*' {
					depth++
					i += 2
					continue
				}
				if i+1 < n && src[i] == '*' && src[i+1] == '/' {
					depth--
					i += 2
					if depth == 0 {
						break
					}
					continue
				}
				i++
			}
		case c == '[':
			start := i
			i++
			var b strings.Builder
			for i < n {
				if src[i] == ']' {
					if i+1 < n && src[i+1] == ']' {
						b.WriteByte(']')
						i += 2
						continue
					}
					i++
					break
				}
				b.WriteByte(src[i])
				i++
			}
			toks = append(toks, Token{Ident, b.String(), start, i})
		case c == '"':
			start := i
			i++
			var b strings.Builder
			for i < n {
				if src[i] == '"' {
					if i+1 < n && src[i+1] == '"' {
						b.WriteByte('"')
						i += 2
						continue
					}
					i++
					break
				}
				b.WriteByte(src[i])
				i++
			}
			toks = append(toks, Token{Ident, b.String(), start, i})
		case c == '\'' || ((c == 'N' || c == 'n') && i+1 < n && src[i+1] == '\''):
			start := i
			if c != '\'' {
				i++
			}
			i++
			for i < n {
				if src[i] == '\'' {
					if i+1 < n && src[i+1] == '\'' {
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
			toks = append(toks, Token{String, src[start:i], start, i})
		case c == '@':
			start := i
			i++
			for i < n && (src[i] == '@' || isIdentChar(src[i])) {
				i++
			}
			toks = append(toks, Token{Var, src[start:i], start, i})
		case c == '#':
			start := i
			i++
			for i < n && (src[i] == '#' || isIdentChar(src[i])) {
				i++
			}
			toks = append(toks, Token{Temp, src[start:i], start, i})
		case c >= '0' && c <= '9':
			start := i
			if c == '0' && i+1 < n && (src[i+1] == 'x' || src[i+1] == 'X') {
				i += 2
				for i < n && isHex(src[i]) {
					i++
				}
			} else {
				for i < n && (src[i] >= '0' && src[i] <= '9' || src[i] == '.') {
					i++
				}
			}
			toks = append(toks, Token{Number, src[start:i], start, i})
		case isIdentStart(c):
			start := i
			for i < n && isIdentChar(src[i]) {
				i++
			}
			toks = append(toks, Token{Word, src[start:i], start, i})
		default:
			start := i
			if i+1 < n {
				two := src[i : i+2]
				switch two {
				case "<=", ">=", "<>", "!=", "+=", "-=", "*=", "/=", "::":
					toks = append(toks, Token{Punct, two, start, i + 2})
					i += 2
					continue
				}
			}
			toks = append(toks, Token{Punct, string(c), start, i + 1})
			i++
		}
	}
	return toks
}

func isIdentStart(c byte) bool {
	return c == '_' || c >= 0x80 || unicode.IsLetter(rune(c))
}

func isIdentChar(c byte) bool {
	return isIdentStart(c) || c == '$' || (c >= '0' && c <= '9')
}

func isHex(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

// SplitBatches splits a script on lines that contain only GO.
func SplitBatches(script string) []string {
	var batches []string
	var cur strings.Builder
	for _, line := range strings.Split(strings.ReplaceAll(script, "\r\n", "\n"), "\n") {
		if strings.EqualFold(strings.TrimSpace(line), "GO") {
			if strings.TrimSpace(cur.String()) != "" {
				batches = append(batches, cur.String())
			}
			cur.Reset()
			continue
		}
		cur.WriteString(line)
		cur.WriteByte('\n')
	}
	if strings.TrimSpace(cur.String()) != "" {
		batches = append(batches, cur.String())
	}
	return batches
}
