package telegram

import (
	"math"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/cockroachdb/errors"
)

const (
	schemeTG      = "tg"
	schemeHTTP    = "http"
	schemeHTTPS   = "https"
	schemeTonsite = "tonsite"
)

// maxUserID is the highest user ID TDLib takes for one.
const maxUserID = 1<<40 - 1

// tgQuery returns the parameters of a tg://host link, which stand behind a "?"
// or are none. The scheme and the host are read in any case, and the slashes
// may be missing.
func tgQuery(link, host string) (string, bool) {
	rest, ok := cutPrefixFold(link, schemeTG+":")
	if !ok {
		return "", false
	}

	rest, ok = cutPrefixFold(strings.TrimPrefix(rest, "//"), host)
	if !ok || (rest != "" && !strings.ContainsAny(rest[:1], "/?#")) {
		return "", false
	}

	rest, _, _ = strings.Cut(rest, "#")

	query, ok := strings.CutPrefix(strings.TrimPrefix(rest, "/"), "?")
	if !ok {
		return "", true
	}

	return query, true
}

// lowerASCII leaves other letters alone, as TDLib does. Unicode's lower case of
// one can be an ASCII letter, which would make another host or tag of it.
func lowerASCII(text string) string {
	return strings.Map(func(char rune) rune {
		if char >= 'A' && char <= 'Z' {
			return char + 'a' - 'A'
		}

		return char
	}, text)
}

func cutPrefixFold(text, prefix string) (string, bool) {
	if len(text) < len(prefix) || !strings.EqualFold(text[:len(prefix)], prefix) {
		return text, false
	}

	return text[len(prefix):], true
}

// queryValue returns the first value of key. TDLib does not decode it.
func queryValue(query, key string) string {
	for part := range strings.SplitSeq(query, "&") {
		if name, value, _ := strings.Cut(part, "="); name == key {
			return value
		}
	}

	return ""
}

// dateQuery returns the time and the format a query names. TDLib takes the last
// of several and refuses a wrong time among them, which is returned here.
//
//nolint:gocritic // unnamedResult conflicts with nonamedreturns linter.
func dateQuery(query string) (string, string) {
	unix, format := "", ""
	named := false

	for part := range strings.SplitSeq(query, "&") {
		switch name, value, _ := strings.Cut(part, "="); name {
		case "unix":
			if !named || isUnixTime(unix) {
				unix, named = value, true
			}
		case "format":
			format = value
		}
	}

	return unix, format
}

func isUnixTime(text string) bool {
	return isPositive(text, math.MaxInt32)
}

// mentionedUser returns the ID a link to tg://user names, which may be no ID.
func mentionedUser(link string) (string, bool) {
	query, ok := tgQuery(lowerASCII(link), "user")

	return queryValue(query, "id"), ok
}

// isPositive reports whether text is a number from 1 to highest the way TDLib
// reads one: in digits alone, without a leading zero.
func isPositive(text string, highest int64) bool {
	number, err := strconv.ParseInt(text, 10, 64)

	return err == nil && number > 0 && number <= highest && strconv.FormatInt(number, 10) == text
}

// checkedLink returns the link as the Bot API would send it, or an error for
// one it would leave out of the message. It follows LinkManager::check_link and
// parse_url of TDLib, except that TDLib makes a login of what stands before an
// "@", so an e-mail address or a mailto: link would open a website.
func checkedLink(link string) (string, error) {
	if login, site, ok := cutLogin(link); ok {
		_, err := parseSiteLink(link)
		if err != nil {
			return "", err
		}

		return "", errors.Errorf("it would open the website %.100q with %.100q as a login: "+loginAdvice, site, login)
	}

	for _, scheme := range []string{schemeTG, "ton", schemeTonsite} {
		if rest, ok := cutPrefixFold(link, scheme+":"); ok {
			return checkedAppLink(scheme, strings.TrimPrefix(rest, "//"))
		}
	}

	parsed, err := parseSiteLink(link)
	if err != nil {
		return "", err
	}

	return parsed.scheme + "://" + parsed.address(), nil
}

const loginAdvice = "a link of a text opens a web or a tg address, " +
	"so write an e-mail address as text, which Telegram links on its own, or put https:// in front of a web address"

// cutLogin cuts a link around the last "@" before its first "/", "?" or "#",
// and reports whether there is one. The "://" of a web address holds a "/", so
// a login written on purpose is not found.
//
//nolint:gocritic // unnamedResult conflicts with nonamedreturns linter.
func cutLogin(link string) (string, string, bool) {
	authority := link
	if end := strings.IndexAny(link, "/?#"); end >= 0 {
		authority = link[:end]
	}

	sign := strings.LastIndexByte(authority, '@')
	if sign < 0 {
		return "", "", false
	}

	return authority[:sign], authority[sign+1:], true
}

func checkedAppLink(scheme, rest string) (string, error) {
	parsed, err := parseWebLink(rest)
	if err != nil {
		return "", err
	}

	if parsed.explicit {
		return "", errors.Errorf("a %s link cannot hold another scheme", scheme)
	}

	if scheme == schemeTonsite {
		if !parsed.ipv6 && !strings.Contains(parsed.host, ".") {
			return "", errors.New("its host has no dot")
		}

		return scheme + "://" + parsed.address(), nil
	}

	if parsed.userinfo != "" || parsed.port != 0 || !appLinkHost.MatchString(parsed.host) {
		return "", errors.Errorf("a %s link has only letters, digits, - and _ in its host", scheme)
	}

	path := parsed.path
	if strings.HasPrefix(path, "/?") {
		path = path[1:]
	}

	return scheme + "://" + parsed.host + path, nil
}

var (
	appLinkHost = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	hostName    = regexp.MustCompile(`^(?:[A-Za-z0-9.\-_!$,~*'();&+=]|%[0-9A-Fa-f]{2}|[^\x00-\x7f])*$`)
	webLinkPart = regexp.MustCompile(`^(?:[A-Za-z0-9.\-_!$,~*'();&+=:]|%[0-9A-Fa-f]{2}|[^\x00-\x7f])*$`)
)

type webLink struct {
	scheme, userinfo, host, path string
	port                         int
	explicit, ipv6               bool
}

func (link *webLink) address() string {
	address := link.host
	if link.userinfo != "" {
		address = link.userinfo + "@" + address
	}

	if link.port != 0 {
		address += ":" + strconv.Itoa(link.port)
	}

	return address + link.path
}

// parseSiteLink takes only a host that can be a website's.
func parseSiteLink(link string) (*webLink, error) {
	parsed, err := parseWebLink(link)
	if err != nil {
		return nil, err
	}

	if !parsed.ipv6 && !strings.Contains(parsed.host, ".") {
		return nil, errors.New("its host has no dot")
	}

	return parsed, nil
}

func parseWebLink(link string) (*webLink, error) {
	parsed := &webLink{scheme: schemeHTTP}

	if end := strings.IndexAny(link, ":/?#@[]"); end >= 0 && strings.HasPrefix(link[end:], "://") {
		parsed.scheme, parsed.explicit = lowerASCII(link[:end]), true
		link = link[end+len("://"):]
	}

	if parsed.scheme != schemeHTTP && parsed.scheme != schemeHTTPS {
		return nil, errors.Errorf("the scheme %.100q is not supported", parsed.scheme)
	}

	end := strings.IndexAny(link, "/?#")
	if end < 0 {
		end = len(link)
	}

	parsed.path = escapedPath(link[end:])

	host, err := parsed.takePort(link[:end])
	if err != nil {
		return nil, err
	}

	if at := strings.LastIndexByte(host, '@'); at >= 0 {
		parsed.userinfo, host = host[:at], host[at+1:]
	}

	parsed.host = lowerASCII(host)

	err = parsed.checkHost()
	if err != nil {
		return nil, err
	}

	return parsed, nil
}

// takePort cuts the port off an authority.
func (link *webLink) takePort(authority string) (string, error) {
	colon := strings.LastIndexAny(authority, ":]@")
	if colon <= 0 || authority[colon] != ':' {
		return authority, nil
	}

	port, err := strconv.ParseUint(authority[colon+1:], 10, 16)
	if err != nil || port == 0 {
		return "", errors.New("its port number is wrong")
	}

	link.port = int(port)

	return authority[:colon], nil
}

func (link *webLink) checkHost() error {
	if strings.HasPrefix(link.host, "[") && strings.HasSuffix(link.host, "]") {
		link.ipv6 = isIPv6(link.host[1 : len(link.host)-1])
		if !link.ipv6 {
			return errors.New("its IPv6 address is wrong")
		}

		return nil
	}

	switch {
	case link.host == "" || link.host == ".":
		return errors.New("it has no host")
	case !hostName.MatchString(link.host):
		return errors.New("its host holds a character no host has")
	case !webLinkPart.MatchString(link.userinfo):
		return errors.New("the user name before its host holds a character that needs percent-encoding")
	default:
		return nil
	}
}

func isIPv6(text string) bool {
	address, err := netip.ParseAddr(text)

	return err == nil && address.Is6() && address.Zone() == ""
}

// escapedPath returns everything behind the host, with a slash in front and
// blanks and control characters percent-encoded.
func escapedPath(path string) string {
	path = strings.TrimRight(path, " \t\r\n\v\x00")

	var escaped strings.Builder

	if !strings.HasPrefix(path, "/") {
		escaped.WriteByte('/')
	}

	for idx := range len(path) {
		if path[idx] <= ' ' {
			escaped.WriteString(url.PathEscape(path[idx : idx+1]))
		} else {
			escaped.WriteByte(path[idx])
		}
	}

	return escaped.String()
}
