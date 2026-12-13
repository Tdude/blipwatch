package web

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"

	"github.com/Tdude/blipwatch/internal/identity"
	"github.com/Tdude/blipwatch/internal/picture"
	"github.com/Tdude/blipwatch/internal/rules"
)

const (
	cookieName  = "blipwatch_session"
	signInFirst = "Sign in to change this."
)

// viewer is who sent a request, and what they may do.
type viewer struct {
	user     *identity.User
	openMode bool // no accounts exist: the page behaves as it did before accounts
}

func (v viewer) canEdit() bool { return v.openMode || v.user != nil }

func (v viewer) seesMilitary() bool { return v.openMode || (v.user != nil && v.user.Admin) }

// visible leaves out military blips for everyone who may not see them.
func (v viewer) visible(blips []picture.Blip) []picture.Blip {
	if v.seesMilitary() {
		return blips
	}
	shown := make([]picture.Blip, 0, len(blips))
	for _, blip := range blips {
		if blip.Category != "military" {
			shown = append(shown, blip)
		}
	}
	return shown
}

// viewerOf tells who sent the request. With no account yet everybody may change things, unless
// RequireAccounts says nobody may.
func (s *server) viewerOf(r *http.Request) (viewer, error) {
	count, err := s.config.Accounts.Count()
	if err != nil {
		return viewer{}, err
	}
	if count == 0 {
		return viewer{openMode: !s.config.RequireAccounts}, nil
	}
	token := ""
	if cookie, err := r.Cookie(cookieName); err == nil {
		token = cookie.Value
	}
	user, err := s.config.Accounts.UserFor(token, s.config.Clock())
	return viewer{user: user}, err
}

// rulesOf returns the rules this viewer sees: their own once they have saved some, otherwise the shared ones.
func (s *server) rulesOf(who viewer) (rules.Set, error) {
	house := s.config.Rules.Get()
	if who.user == nil {
		return house, nil
	}
	saved, err := s.config.Accounts.Saved(who.user.ID)
	if err != nil {
		return rules.Set{}, err
	}
	own, found := saved["rules"]
	if !found {
		return house, nil
	}
	if set, err := rules.Parse(own); err == nil {
		return set, nil
	}
	return house, nil
}

// CookieRules is how the session cookie is set. Behind a proxy that speaks https, the app sees http:
// Secure forces the flag. Under a path on a shared site, Path keeps the cookie from going to the
// rest of that site.
type CookieRules struct {
	Secure bool
	Path   string
}

// Proxies are the senders whose "forwarded for" and "forwarded proto" headers are believed.
type Proxies struct {
	all      bool
	prefixes []netip.Prefix
}

// ParseProxies reads BLIPWATCH_TRUSTED_PROXIES: addresses or networks separated by commas, or "*".
func ParseProxies(setting string) (Proxies, error) {
	var proxies Proxies
	for _, part := range strings.Split(setting, ",") {
		part = strings.TrimSpace(part)
		switch {
		case part == "":
		case part == "*":
			proxies.all = true
		case strings.Contains(part, "/"):
			prefix, err := netip.ParsePrefix(part)
			if err != nil {
				return Proxies{}, fmt.Errorf("BLIPWATCH_TRUSTED_PROXIES: %q is not a network", part)
			}
			proxies.prefixes = append(proxies.prefixes, prefix.Masked())
		default:
			address, err := netip.ParseAddr(part)
			if err != nil {
				return Proxies{}, fmt.Errorf("BLIPWATCH_TRUSTED_PROXIES: %q is not an address", part)
			}
			proxies.prefixes = append(proxies.prefixes, netip.PrefixFrom(address.Unmap(), address.Unmap().BitLen()))
		}
	}
	return proxies, nil
}

func (p Proxies) trusts(host string) bool {
	if p.all {
		return true
	}
	address, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	for _, prefix := range p.prefixes {
		if prefix.Contains(address.Unmap()) {
			return true
		}
	}
	return false
}

// sender is the address a request came from and whether it arrived over https, as far as can be
// believed: a proxy's word is taken only when the proxy is one of those named.
func (s *server) sender(r *http.Request) (host string, https bool) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	https = r.TLS != nil
	if !s.config.Proxies.trusts(host) {
		return host, https
	}
	if strings.EqualFold(strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0]), "https") {
		https = true
	}
	forwarded := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(forwarded) - 1; i >= 0; i-- { // from the nearest proxy outwards: the first stranger is the visitor
		candidate := strings.TrimSpace(forwarded[i])
		if candidate == "" {
			continue
		}
		host = candidate
		if !s.config.Proxies.trusts(candidate) {
			break
		}
	}
	return host, https
}

// clientOf is who to count limits against. An IPv6 visitor owns a whole /64, so that is what gets counted.
func clientOf(host string) string {
	address, err := netip.ParseAddr(host)
	if err != nil || address.Unmap().Is4() {
		return host
	}
	return netip.PrefixFrom(address, 64).Masked().String()
}
