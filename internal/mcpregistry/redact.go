package mcpregistry

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// Hiding credentials from the commands, arguments and URLs found in the Claude configurations.
// The value found is replaced by Hidden before it leaves LocalServers. The rules are deliberately
// broad: a wrong match only makes the server uninstallable, it lets nothing through.

// Hidden replaces a credential's value.
const Hidden = "<hidden>"

// secretKey: the name of an option / variable / parameter / header that looks like a credential.
var secretKey = regexp.MustCompile(`(?i)(key|token|secret|passw(or)?d|pwd|auth|credential|bearer|session|cookie|sig|signature|private)`)

// secretHeaders: headers that carry credentials even if the name does not match secretKey.
var secretHeaders = []string{"authorization", "cookie", "x-api-key", "proxy-authorization"}

// envAssign: NAME=value (after docker -e / --env, `env`, `set`); the name may also have "-".
var envAssign = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_-]*)=`)

// headerShape: "Name: value" (and "Name:value"), but not "https://...".
var headerShape = regexp.MustCompile(`^(["']?)([A-Za-z][A-Za-z0-9_-]*):\s*(.+)$`)

// headerName: a word of the form "Name:" (the value is the next word).
var headerName = regexp.MustCompile(`^["']?([A-Za-z][A-Za-z0-9_-]*):$`)

// jsonKey: the keys in a JSON value ("apiKey": ...).
var jsonKey = regexp.MustCompile(`"([^"\\]*)"\s*:`)

// urlPrefix: "scheme://" at the start of a value.
var urlPrefix = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*://`)

func isSecretHeader(name string) bool {
	return secretKey.MatchString(name) || slices.Contains(secretHeaders, strings.ToLower(name))
}

func isHeaderFlag(a string) bool {
	return a == "-H" || a == "--header" || a == "--headers" || a == "-header"
}

// isSecretFlag: "--token" / "-api-key" without "=": the value is the next argument.
func isSecretFlag(a string) bool {
	return strings.HasPrefix(a, "-") && !strings.Contains(a, "=") && secretKey.MatchString(strings.TrimLeft(a, "-"))
}

// what follows after a word
type follow int

const (
	followNone   follow = iota
	followSecret        // the next word is a secret value
	followHeader        // the next word is a header ("Name: value")
)

// followOf says what kind of value comes after the word a.
func followOf(a string) follow {
	t := strings.Trim(a, `"'`)
	switch {
	case isHeaderFlag(t):
		return followHeader
	case isSecretFlag(t):
		return followSecret
	case strings.EqualFold(t, "bearer") || strings.EqualFold(t, "basic"):
		return followSecret
	}
	if m := headerName.FindStringSubmatch(a); m != nil && isSecretHeader(m[1]) {
		return followSecret
	}
	return followNone
}

// hideHeader: the value of a header given after --header / -H; the name is kept if it exists.
func hideHeader(v string) string {
	// only "Name:" (separate word): the value comes in the next word (see followOf)
	if headerName.MatchString(v) {
		return v
	}
	if m := headerShape.FindStringSubmatch(v); m != nil && !strings.HasPrefix(m[3], "//") {
		return m[1] + m[2] + ": " + Hidden
	}
	return Hidden
}

// redactList hides the credentials in a list of arguments (or words); remembers
// the previous word ("--token" -> the next is a secret, even if it starts with "-").
func redactList(items []string) ([]string, bool) {
	out := slices.Clone(items)
	hidden := false
	next := followNone
	for i, a := range out {
		switch next {
		case followSecret:
			out[i], hidden = Hidden, true
		case followHeader:
			out[i], hidden = hideHeader(a), true
		default:
			if r, h := redactItem(a); h {
				out[i], hidden = r, true
			}
		}
		next = followOf(a)
	}
	return out, hidden
}

// redactItem: a whole argument; if it has spaces (sh -c "...", "--token S") we also take it word by word.
func redactItem(a string) (string, bool) {
	if m := headerShape.FindStringSubmatch(a); m != nil && !strings.HasPrefix(m[3], "//") && isSecretHeader(m[2]) {
		return m[1] + m[2] + ": " + Hidden, true
	}
	r, hidden := redactOne(a)
	if strings.ContainsAny(r, " \t\r\n") {
		if words, h := redactList(strings.Fields(r)); h {
			r, hidden = strings.Join(words, " "), true
		}
	}
	return r, hidden
}

// redactOne: a single word: --flag=value, NAME=value, JSON or URL.
func redactOne(a string) (string, bool) {
	if strings.HasPrefix(a, "-") {
		name, val, ok := strings.Cut(a, "=")
		if !ok {
			return a, false
		}
		if isHeaderFlag(name) {
			return name + "=" + hideHeader(val), true
		}
		if secretKey.MatchString(strings.TrimLeft(name, "-")) {
			return name + "=" + Hidden, true
		}
		r, h := redactValue(val)
		return name + "=" + r, h
	}
	return redactValue(a)
}

// redactValue: the value of an argument.
func redactValue(v string) (string, bool) {
	if t := strings.TrimLeft(v, `"' `); strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") {
		// JSON: we hide everything if it has a key with a credential name
		for _, m := range jsonKey.FindAllStringSubmatch(v, -1) {
			if secretKey.MatchString(m[1]) {
				return Hidden, true
			}
		}
		return v, false
	}
	if m := envAssign.FindStringSubmatch(v); m != nil {
		if secretKey.MatchString(m[1]) {
			return m[1] + "=" + Hidden, true
		}
		r, h := redactValue(v[len(m[0]):])
		return m[0] + r, h
	}
	return redactURL(v)
}

// redactURL hides userinfo (password, or all of userinfo when it is only a name / token) and the values of
// the parameters with credential names in the query and in the fragment. It works on text (url.Parse rejects
// some passwords and would let the value through), so the rest of the URL stays as it was.
func redactURL(raw string) (string, bool) {
	scheme := urlPrefix.FindString(raw)
	if scheme == "" {
		return raw, false
	}
	rest, hidden := raw[len(scheme):], false

	// userinfo ends at the last "@" that is still in the authority: before it there is either no
	// "/", "?", "#", or there is a ":" before them (a password that contains / ? #)
	at := -1
	for i := len(rest) - 1; i >= 0; i-- {
		if rest[i] != '@' {
			continue
		}
		cand := rest[:i]
		sep := strings.IndexAny(cand, "/?#")
		colon := strings.Index(cand, ":")
		if sep < 0 || (colon >= 0 && colon < sep) {
			at = i
			break
		}
	}
	head, tail := "", rest
	if at >= 0 {
		user := rest[:at]
		sep := strings.IndexAny(user, "/?#")
		if colon := strings.Index(user, ":"); colon >= 0 && (sep < 0 || colon < sep) {
			head = user[:colon+1] + Hidden + "@"
		} else {
			head = Hidden + "@"
		}
		tail = rest[at+1:]
		hidden = true
	}

	// query (?...) and fragment (#...)
	path, frag, hasFrag := strings.Cut(tail, "#")
	path, query, hasQuery := strings.Cut(path, "?")
	if hasQuery {
		if r, h := redactPairs(query); h {
			query, hidden = r, true
		}
	}
	if hasFrag {
		if r, h := redactPairs(frag); h {
			frag, hidden = r, true
		}
	}
	out := scheme + head + path
	if hasQuery {
		out += "?" + query
	}
	if hasFrag {
		out += "#" + frag
	}
	return out, hidden
}

// redactPairs: k=v&k2=v2; values with credential names become Hidden.
func redactPairs(s string) (string, bool) {
	parts := strings.Split(s, "&")
	hidden := false
	for i, p := range parts {
		k, _, ok := strings.Cut(p, "=")
		if !ok {
			continue
		}
		key, err := url.QueryUnescape(k)
		if err != nil {
			key = k
		}
		if secretKey.MatchString(key) {
			parts[i], hidden = k+"="+Hidden, true
		}
	}
	return strings.Join(parts, "&"), hidden
}
