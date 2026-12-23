package sql

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

type tokenKind int

const (
	tokEOF tokenKind = iota
	tokIdent
	tokNumber
	tokString
	tokStar      // *
	tokComma     // ,
	tokLParen    // (
	tokRParen    // )
	tokSemicolon // ;
	tokEq        // =
	tokNeq       // != or <>
	tokLt        // <
	tokLte       // <=
	tokGt        // >
	tokGte       // >=
	tokPlus      // +
	tokMinus     // -
	tokSlash     // /
	tokPercent   // %
	tokParam     // ? or $1, $2, ...
)

type token struct {
	kind tokenKind
	lit  string
	pos  int
}

type lexer struct {
	src      string
	pos      int
	lastKind tokenKind
	baseLine int
	baseCol  int
}

func tokenize(src string) ([]token, error) {
	return tokenizeAt(src, 1, 1)
}

func tokenizeAt(src string, baseLine, baseCol int) ([]token, error) {
	l := &lexer{src: src, baseLine: baseLine, baseCol: baseCol}
	var tokens []token
	for {
		tok, err := l.next()
		if err != nil {
			return nil, err
		}
		l.lastKind = tok.kind
		tokens = append(tokens, tok)
		if tok.kind == tokEOF {
			break
		}
	}
	return tokens, nil
}

func (l *lexer) skipSpacesAndComments() {
	for l.pos < len(l.src) {
		c := l.src[l.pos]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			l.pos++
			continue
		}
		// SQL line comment: -- ...
		if c == '-' && l.pos+1 < len(l.src) && l.src[l.pos+1] == '-' {
			l.pos += 2
			for l.pos < len(l.src) && l.src[l.pos] != '\n' {
				l.pos++
			}
			continue
		}
		// Block comment: /* ... */
		if c == '/' && l.pos+1 < len(l.src) && l.src[l.pos+1] == '*' {
			l.pos += 2
			for l.pos+1 < len(l.src) && !(l.src[l.pos] == '*' && l.src[l.pos+1] == '/') {
				l.pos++
			}
			if l.pos+1 < len(l.src) {
				l.pos += 2
			}
			continue
		}
		break
	}
}

func (l *lexer) next() (token, error) {
	l.skipSpacesAndComments()
	if l.pos >= len(l.src) {
		return token{kind: tokEOF, pos: l.pos}, nil
	}

	start := l.pos
	c := l.src[l.pos]

	switch c {
	case '*':
		l.pos++
		return token{kind: tokStar, lit: "*", pos: start}, nil
	case ',':
		l.pos++
		return token{kind: tokComma, lit: ",", pos: start}, nil
	case '(':
		l.pos++
		return token{kind: tokLParen, lit: "(", pos: start}, nil
	case ')':
		l.pos++
		return token{kind: tokRParen, lit: ")", pos: start}, nil
	case ';':
		l.pos++
		return token{kind: tokSemicolon, lit: ";", pos: start}, nil
	case '+':
		l.pos++
		return token{kind: tokPlus, lit: "+", pos: start}, nil
	case '/':
		l.pos++
		return token{kind: tokSlash, lit: "/", pos: start}, nil
	case '%':
		l.pos++
		return token{kind: tokPercent, lit: "%", pos: start}, nil
	case '?':
		l.pos++
		return token{kind: tokParam, lit: "?", pos: start}, nil
	case '$':
		if l.pos+1 < len(l.src) && isDigit(l.src[l.pos+1]) {
			end := l.pos + 2
			for end < len(l.src) && isDigit(l.src[end]) {
				end++
			}
			isParam := end >= len(l.src)
			if !isParam {
				nextRune, _ := utf8.DecodeRuneInString(l.src[end:])
				isParam = !isIdentPart(nextRune) && nextRune != '.'
			}
			if isParam {
				l.pos = end
				return token{kind: tokParam, lit: l.src[start:end], pos: start}, nil
			}
		}
	case '=':
		l.pos++
		return token{kind: tokEq, lit: "=", pos: start}, nil
	case '!':
		if l.pos+1 < len(l.src) && l.src[l.pos+1] == '=' {
			l.pos += 2
			return token{kind: tokNeq, lit: "!=", pos: start}, nil
		}
		return token{}, l.syntaxErr(start, "unexpected character '!'", "use != for not-equal comparison", false)
	case '<':
		if l.pos+1 < len(l.src) {
			switch l.src[l.pos+1] {
			case '=':
				l.pos += 2
				return token{kind: tokLte, lit: "<=", pos: start}, nil
			case '>':
				l.pos += 2
				return token{kind: tokNeq, lit: "<>", pos: start}, nil
			}
		}
		l.pos++
		return token{kind: tokLt, lit: "<", pos: start}, nil
	case '>':
		if l.pos+1 < len(l.src) && l.src[l.pos+1] == '=' {
			l.pos += 2
			return token{kind: tokGte, lit: ">=", pos: start}, nil
		}
		l.pos++
		return token{kind: tokGt, lit: ">", pos: start}, nil
	case '\'':
		return l.readString('\'')
	case '`', '"':
		return l.readQuotedIdent(c)
	}

	// Distinguish binary minus (after ident/number/rparen/param) from negative number literal.
	if c == '-' {
		isBinary := l.lastKind == tokIdent || l.lastKind == tokNumber || l.lastKind == tokRParen || l.lastKind == tokParam
		if !isBinary && l.pos+1 < len(l.src) && isDigit(l.src[l.pos+1]) {
			return l.readNumber(), nil
		}
		l.pos++
		return token{kind: tokMinus, lit: "-", pos: start}, nil
	}

	if isDigit(c) {
		return l.readNumber(), nil
	}

	r, _ := utf8.DecodeRuneInString(l.src[l.pos:])
	if isIdentStart(r) {
		return l.readIdent(), nil
	}

	return token{}, l.syntaxErr(start, fmt.Sprintf("unexpected character %q", r), "remove the character or wrap identifiers/values in quotes", false)
}

func (l *lexer) readString(quote byte) (token, error) {
	start := l.pos
	l.pos++
	var sb strings.Builder
	for l.pos < len(l.src) {
		c := l.src[l.pos]
		if c == '\\' && l.pos+1 < len(l.src) {
			next := l.src[l.pos+1]
			switch next {
			case 'n':
				sb.WriteByte('\n')
			case 't':
				sb.WriteByte('\t')
			case 'r':
				sb.WriteByte('\r')
			case '\\', '\'', '"':
				sb.WriteByte(next)
			default:
				sb.WriteByte(next)
			}
			l.pos += 2
			continue
		}
		if c == quote {
			if l.pos+1 < len(l.src) && l.src[l.pos+1] == quote {
				sb.WriteByte(quote)
				l.pos += 2
				continue
			}
			l.pos++
			return token{kind: tokString, lit: sb.String(), pos: start}, nil
		}
		sb.WriteByte(c)
		l.pos++
	}
	return token{}, l.syntaxErr(start, "unterminated string literal", "add a closing single quote ('') for the string literal", true)
}

func (l *lexer) readQuotedIdent(quote byte) (token, error) {
	start := l.pos
	l.pos++
	var sb strings.Builder
	for l.pos < len(l.src) {
		c := l.src[l.pos]
		if c == quote {
			l.pos++
			return token{kind: tokIdent, lit: sb.String(), pos: start}, nil
		}
		sb.WriteByte(c)
		l.pos++
	}
	return token{}, l.syntaxErr(start, "unterminated quoted identifier", fmt.Sprintf("add a closing %c to terminate the quoted identifier", quote), true)
}

func (l *lexer) readNumber() token {
	start := l.pos
	if l.src[l.pos] == '-' {
		l.pos++
	}
	hasDot := false
	for l.pos < len(l.src) {
		c := l.src[l.pos]
		if isDigit(c) {
			l.pos++
		} else if c == '.' && !hasDot && l.pos+1 < len(l.src) && isDigit(l.src[l.pos+1]) {
			hasDot = true
			l.pos++
		} else {
			break
		}
	}
	return token{kind: tokNumber, lit: l.src[start:l.pos], pos: start}
}

func (l *lexer) readIdent() token {
	start := l.pos
	for l.pos < len(l.src) {
		r, size := utf8.DecodeRuneInString(l.src[l.pos:])
		if isIdentPart(r) || r == '.' {
			l.pos += size
		} else {
			break
		}
	}
	return token{kind: tokIdent, lit: l.src[start:l.pos], pos: start}
}

func isDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

func isIdentStart(r rune) bool {
	return r == '_' || r == '$' || unicode.IsLetter(r)
}

func isIdentPart(r rune) bool {
	return isIdentStart(r) || unicode.IsDigit(r)
}

func (l *lexer) syntaxErr(pos int, reason, hint string, unterminated bool) error {
	return newSyntaxError(l.src, pos, l.baseLine, l.baseCol, reason, hint, false, unterminated)
}
