package config

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// RedactedPassword is the single canonical mask used across the whole CLI:
// connection URIs, profile summaries, history entries, and error messages.
const RedactedPassword = "***"

// splitURIAuthority splits rawURI around its scheme:// and authority sections.
// ok is false when rawURI has no "://" scheme separator.
func splitURIAuthority(rawURI string) (schemeEnd int, authorityEnd int, ok bool) {
	idx := strings.Index(rawURI, "://")
	if idx < 0 {
		return 0, 0, false
	}
	schemeEnd = idx + 3
	authorityEnd = len(rawURI)
	for i := schemeEnd; i < len(rawURI); i++ {
		switch rawURI[i] {
		case '/', '?', '#', ' ', '\t', '\r', '\n':
			authorityEnd = i
			return schemeEnd, authorityEnd, true
		}
	}
	return schemeEnd, authorityEnd, true
}

// uriUserInfo returns the authority's last '@' offset and the first ':'
// offset within the userinfo section, or -1 when the URI has no password.
func uriUserInfo(rawURI string) (schemeEnd, authorityEnd, userinfoEnd, colon, at int, ok bool) {
	schemeEnd, authorityEnd, ok = splitURIAuthority(rawURI)
	if !ok {
		return 0, 0, 0, -1, -1, false
	}
	authority := rawURI[schemeEnd:authorityEnd]
	lastAt := strings.LastIndexByte(authority, '@')
	if lastAt < 0 {
		return schemeEnd, authorityEnd, 0, -1, -1, false
	}
	userinfo := authority[:lastAt]
	colonIdx := strings.IndexByte(userinfo, ':')
	return schemeEnd, authorityEnd, lastAt, colonIdx, lastAt, true
}

// RedactURI masks passwords embedded in a MongoDB connection URI with ***.
// It splits the authority at the LAST '@' and replaces everything after the
// first ':' in the userinfo with *** without decoding percent-escapes.
// It also masks a password= query parameter (for example ?password=secret).
// URIs with a username but no password (or no userinfo at all) are unchanged
// apart from query password parameters; the redaction is idempotent.
func RedactURI(rawURI string) string {
	if rawURI == "" {
		return ""
	}
	out := rawURI
	if schemeEnd, authorityEnd, userinfoEnd, colon, _, ok := uriUserInfo(rawURI); ok && colon >= 0 {
		authority := rawURI[schemeEnd:authorityEnd]
		username := authority[:colon]
		hostPart := authority[userinfoEnd+1:]
		out = rawURI[:schemeEnd] + username + ":" + RedactedPassword + "@" + hostPart + rawURI[authorityEnd:]
	}
	return redactURIPasswordParams(out)
}

// uriQueryPasswordRe matches password query parameters in MongoDB URIs. The
// value is masked until the next query/fragment delimiter or quote/whitespace.
var uriQueryPasswordRe = regexp.MustCompile(`(?i)([?&]password=)[^&#\s"'<>` + "`" + `]*`)

func redactURIPasswordParams(uri string) string {
	if !strings.Contains(strings.ToLower(uri), "password=") {
		return uri
	}
	return uriQueryPasswordRe.ReplaceAllStringFunc(uri, func(match string) string {
		loc := uriQueryPasswordRe.FindStringSubmatchIndex(match)
		if len(loc) < 4 {
			return match
		}
		return match[:loc[3]] + RedactedPassword
	})
}

// StripURIPassword removes any password from the URI userinfo while preserving
// the username and the rest of the URI (used when saving profiles without
// plaintext secrets). URIs without a password are returned unchanged.
func StripURIPassword(rawURI string) string {
	if rawURI == "" {
		return ""
	}
	schemeEnd, authorityEnd, userinfoEnd, colon, _, ok := uriUserInfo(rawURI)
	if !ok || colon < 0 {
		return rawURI
	}
	authority := rawURI[schemeEnd:authorityEnd]
	username := authority[:colon]
	hostPart := authority[userinfoEnd+1:]
	return rawURI[:schemeEnd] + username + "@" + hostPart + rawURI[authorityEnd:]
}

// URIHasPassword reports whether rawURI embeds a password in its userinfo.
func URIHasPassword(rawURI string) bool {
	_, _, _, colon, _, ok := uriUserInfo(rawURI)
	return ok && colon >= 0
}

// URIPassword returns the unescaped password embedded in rawURI's userinfo, if any.
func URIPassword(rawURI string) (string, bool) {
	if u, err := url.Parse(rawURI); err == nil && u.User != nil {
		if pw, ok := u.User.Password(); ok {
			return pw, true
		}
	}
	schemeEnd, authorityEnd, userinfoEnd, colon, _, ok := uriUserInfo(rawURI)
	if !ok || colon < 0 {
		return "", false
	}
	authority := rawURI[schemeEnd:authorityEnd]
	raw := authority[colon+1 : userinfoEnd]
	if unescaped, err := url.PathUnescape(raw); err == nil {
		return unescaped, true
	}
	return raw, true
}

// URIUsername returns the username embedded in rawURI's userinfo, if any.
func URIUsername(rawURI string) string {
	schemeEnd, authorityEnd, ok := splitURIAuthority(rawURI)
	if !ok {
		return ""
	}
	authority := rawURI[schemeEnd:authorityEnd]
	lastAt := strings.LastIndexByte(authority, '@')
	if lastAt < 0 {
		return ""
	}
	userinfo := authority[:lastAt]
	if colon := strings.IndexByte(userinfo, ':'); colon >= 0 {
		userinfo = userinfo[:colon]
	}
	if decoded, err := url.PathUnescape(userinfo); err == nil {
		return decoded
	}
	return userinfo
}

// URIUsernameNeedsPassword reports whether rawURI specifies a username without
// an embedded password (so a password must be supplied from another source).
func URIUsernameNeedsPassword(rawURI string) bool {
	_, _, _, colon, at, ok := uriUserInfo(rawURI)
	return ok && at >= 0 && colon < 0
}

var (
	mongoURIInTextRe = regexp.MustCompile(`mongodb(?:\+srv)?://[^\s"'<>` + "`" + `]+`)
	// Match `<anything>.auth("user", "password")` / `.auth('user', 'password')`
	// with optional whitespace, escaped quotes, and both single/double quotes.
	// This covers db.auth(...), db.getSiblingDB("admin").auth(...), and
	// connect("...").auth(...) while ignoring calls whose arguments are not
	// quoted string literals. An optional third argument (auth mechanism such as
	// "SCRAM-SHA-256") is also accepted and preserved unredacted.
	dbAuthCallRe = regexp.MustCompile(`(?i)\.auth\s*\(\s*(?:"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*')\s*,\s*("(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*')\s*(?:,\s*(?:"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|[^,()\s]+)\s*)?\)`)
)

// RedactText masks credentials in arbitrary free-form text (error messages,
// driver errors, banners). Composite URIs, db.auth(...) calls, and CLI password
// arguments (--password/-p and MONGO_GO_PASSWORD) are masked.
func RedactText(s string) string {
	if s == "" {
		return s
	}
	out := mongoURIInTextRe.ReplaceAllStringFunc(s, RedactURI)
	out = redactDBAuth(out)
	return redactPasswordArgs(out)
}

// RedactCommand masks credentials in a shell command before it is written to
// history or displayed: MongoDB URI passwords (userinfo and password= query
// parameters), the second argument of db.auth(...) (single or double quotes,
// with optional whitespace), and --password/-p/MONGO_GO_PASSWORD arguments.
func RedactCommand(cmd string) string {
	if cmd == "" {
		return cmd
	}
	out := mongoURIInTextRe.ReplaceAllStringFunc(cmd, RedactURI)
	out = redactDBAuth(out)
	return redactPasswordArgs(out)
}

var (
	mongoGoPasswordEnvRe = regexp.MustCompile(`(?i)(MONGO_GO_PASSWORD\s*=)(?:"[^"]*"|'[^']*'|\S+)`)
	longPasswordEqRe     = regexp.MustCompile(`(?i)(--password=)(?:"[^"]*"|'[^']*'|\S+)`)
	longPasswordArgRe    = regexp.MustCompile(`(?i)(--password\s+)(?:"[^"]*"|'[^']*'|\S+)`)
	shortPasswordArgRe   = regexp.MustCompile(`(?:(^|[\s;]))(-p\s+)(?:"[^"]*"|'[^']*'|\S+)`)
	shortPasswordAttach  = regexp.MustCompile(`(?:(^|[\s;]))(-p)([^\s;]+)`)
)

// redactPasswordArgs masks password-bearing CLI-style tokens that may appear
// in REPL input or diagnostics. It preserves surrounding command text and is
// idempotent (an existing *** mask stays ***).
func redactPasswordArgs(s string) string {
	if s == "" {
		return s
	}
	if !strings.Contains(strings.ToLower(s), "password") && !strings.Contains(s, "-p") {
		return s
	}
	s = mongoGoPasswordEnvRe.ReplaceAllString(s, "${1}"+RedactedPassword)
	s = longPasswordEqRe.ReplaceAllString(s, "${1}"+RedactedPassword)
	s = longPasswordArgRe.ReplaceAllString(s, "${1}"+RedactedPassword)
	s = shortPasswordArgRe.ReplaceAllString(s, "${1}${2}"+RedactedPassword)
	// Attached "-p<value>" only applies in CLI-style contexts so JS
	// subtraction expressions such as "total -pageSize" or "a -p1" are not
	// mistaken for password flags.
	if looksLikeCLIInvocation(s) {
		s = shortPasswordAttach.ReplaceAllString(s, "${1}${2}"+RedactedPassword)
	}
	return s
}

var cliInvocationRe = regexp.MustCompile(`(?:^|[\s;&|])(?:\S*/)?(?:mongo-go|mongosh|mongo)(?:[\s;&|]|$)|(?:^|[\s;&|])--[A-Za-z][A-Za-z0-9-]*`)

func looksLikeCLIInvocation(s string) bool {
	t := strings.TrimSpace(s)
	if t == "" {
		return false
	}
	if strings.HasPrefix(t, "-") && len(t) > 1 {
		c := t[1]
		if c == '-' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			return true
		}
	}
	return cliInvocationRe.MatchString(s)
}

func redactDBAuth(s string) string {
	if !strings.Contains(strings.ToLower(s), ".auth") {
		return s
	}
	var sb strings.Builder
	last := 0
	for _, loc := range dbAuthCallRe.FindAllStringSubmatchIndex(s, -1) {
		if len(loc) < 4 {
			continue
		}
		argStart, argEnd := loc[2], loc[3]
		if argStart < 0 || argEnd-argStart < 2 {
			continue
		}
		quote := s[argStart : argStart+1]
		escaped := "***"
		if quote == "'" {
			escaped = "'***'"
		} else {
			escaped = `"***"`
		}
		sb.WriteString(s[last:argStart])
		sb.WriteString(escaped)
		last = argEnd
	}
	if last == 0 {
		return s
	}
	sb.WriteString(s[last:])
	return sb.String()
}

// CleanHistoryFile scans an existing shell history file and atomically rewrites
// it with credentials redacted when any line matched a plaintext secret.
// Non-matching lines are preserved verbatim. The rewritten file (and its
// temp file) use permission 0600. A missing history file is not an error.
func CleanHistoryFile(path string) (changed bool, err error) {
	if strings.TrimSpace(path) == "" {
		return false, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if len(data) == 0 {
		return false, nil
	}
	parts := strings.SplitAfter(string(data), "\n")
	var sb strings.Builder
	sb.Grow(len(data))
	for _, line := range parts {
		if line == "" {
			continue
		}
		content := strings.TrimSuffix(line, "\n")
		hasNL := strings.HasSuffix(line, "\n")
		redacted := RedactCommand(content)
		if redacted != content {
			changed = true
		}
		sb.WriteString(redacted)
		if hasNL {
			sb.WriteByte('\n')
		}
	}
	if !changed {
		return false, nil
	}

	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".mongo-go_history-*.tmp")
	if err != nil {
		return true, err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		return true, err
	}
	if _, err := tmp.WriteString(sb.String()); err != nil {
		_ = tmp.Close()
		return true, err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return true, err
	}
	if err := tmp.Close(); err != nil {
		return true, err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return true, err
	}
	cleanup = false
	if err := os.Chmod(path, 0600); err != nil {
		return true, err
	}
	return true, nil
}
