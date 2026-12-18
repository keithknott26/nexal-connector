package diaglog

import (
	"bytes"
	"io"
	"os"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Redact removes anything token-like from text that is about to leave this Mac
// in a diagnostics bundle. The agent already never logs secrets; this is the
// second line of defence for log tails and runtime output, so it errs towards
// over-redacting.
func Redact(s string) string {
	s = privateKeyBlock.ReplaceAllString(s, "[redacted private key]")
	s = bearer.ReplaceAllString(s, "${1}[redacted]")
	s = basicAuth.ReplaceAllString(s, "${1}[redacted]")
	s = urlUserinfo.ReplaceAllString(s, "://[redacted]@")
	s = secretField.ReplaceAllStringFunc(s, func(m string) string {
		sub := secretField.FindStringSubmatch(m)
		if len(sub) != 3 || harmlessValue(sub[2]) {
			return m
		}
		if strings.HasPrefix(sub[2], `\"`) {
			// Keep the escaping, so the enclosing JSON string stays valid.
			return sub[1] + `\"[redacted]\"`
		}
		return sub[1] + `"[redacted]"`
	})
	s = prefixedToken.ReplaceAllString(s, "[redacted]")
	s = macAddress.ReplaceAllString(s, "[mac]")
	s = longRun.ReplaceAllStringFunc(s, func(m string) string {
		if strings.ContainsAny(m, "0123456789") && strings.IndexFunc(m, isLetter) >= 0 {
			return "[redacted]"
		}
		return m
	})
	return s
}

var (
	privateKeyBlock = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	bearer          = regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9._~+/=-]+`)
	// Basic credentials are only base64 of user:password, usually too short
	// for longRun to catch. Matched only after an Authorization header name
	// (Proxy-Authorization included), so prose such as "basic setup" is kept.
	basicAuth = regexp.MustCompile(`(?i)(authorization\\?"?\s*[:=]\s*\\?"?basic\s+)[A-Za-z0-9+/=]+`)
	// The password runs to the LAST '@' before the path, as url.Parse reads
	// it: an unencoded '@' in a pasted password ("://u:p@ss@host") would
	// otherwise end the match early and leave the rest of the password ("ss")
	// in the bundle. Greedy over-reach into a later '@' only over-redacts.
	// The password half is optional: a token passed as the bare username
	// ("https://<token>@github.com", the shape git remotes and many APIs use)
	// is a credential too, and a short one is too brief for longRun to catch.
	urlUserinfo = regexp.MustCompile(`://[^/\s:@"]+(?::[^/\s"]*)?@`)
	// A key whose name says it holds a secret, in JSON ("key":"v") or k=v form.
	// The quotes may be backslash-escaped (\"key\":\"v\"): that is how a JSON
	// body looks once slog has written it as a string attribute, which is the
	// form a log tail actually carries.
	secretField = regexp.MustCompile(`(?i)(\\?"?[A-Za-z_-]*(?:token|secret|password|passwd|passphrase|setup_?key|api_?key|private_?key|credential|psk)[A-Za-z_-]*\\?"?\s*[:=]\s*)(\\"(?:[^"\\]|\\\\\\"|\\\\.)*\\"|"(?:[^"\\]|\\.)*"|[^\s,}&]+)`)
	// Product and common vendor token shapes.
	prefixedToken = regexp.MustCompile(`\b(?:enr|nxl|nxt|tok|sk|pk|hk|adm|ghp|gho|xox[abp])_[A-Za-z0-9_-]{8,}`)
	// Six octets joined by colons or by hyphens: wol.ParseMAC accepts both, so
	// either spelling can reach a log. One separator throughout, so a date or a
	// UUID is not mistaken for an address.
	macAddress = regexp.MustCompile(`(?i)\b[0-9a-f]{2}(?:(?::[0-9a-f]{2}){5}|(?:-[0-9a-f]{2}){5})\b`)
	// A long unbroken run of key-alphabet characters mixing letters and digits.
	longRun = regexp.MustCompile(`[A-Za-z0-9+/_=-]{32,}`)
)

func harmlessValue(v string) bool {
	if strings.HasPrefix(v, `\"`) {
		v = strings.TrimSuffix(strings.TrimPrefix(v, `\"`), `\"`)
	}
	v = strings.Trim(v, `"`)
	switch strings.ToLower(v) {
	case "", "true", "false", "null", "[redacted]":
		return true
	}
	return strings.Trim(v, "0123456789.") == ""
}

func isLetter(r rune) bool { return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') }

// Tail returns up to max bytes from the end of the file at path, starting at a
// line boundary. A missing file yields "".
func Tail(path string, max int64) string {
	if max <= 0 {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return ""
	}
	if st.Size() <= max {
		b, err := io.ReadAll(io.LimitReader(f, max))
		if err != nil {
			return ""
		}
		return string(b)
	}
	// Read one byte before the window as well: it is what says whether the
	// window already starts on a line boundary. Looking for the first newline
	// inside the window alone would drop a whole line whenever the cut landed
	// exactly between two lines.
	if _, err := f.Seek(st.Size()-max-1, io.SeekStart); err != nil {
		return ""
	}
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil || len(b) == 0 {
		return ""
	}
	if i := bytes.IndexByte(b, '\n'); i >= 0 {
		return string(b[i+1:])
	}
	// One line longer than the window: its last max bytes beat nothing. The
	// cut can land inside a multi-byte character, so drop the few continuation
	// bytes that would otherwise open the tail as invalid UTF-8.
	out := b[1:]
	for i := 0; i < utf8.UTFMax-1 && len(out) > 0 && !utf8.RuneStart(out[0]); i++ {
		out = out[1:]
	}
	return string(out)
}
