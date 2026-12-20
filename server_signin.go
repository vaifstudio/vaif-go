package vaif

import (
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strings"
)

// ServerSignInKeyEnv is the environment variable NewClient reads the
// project's server sign-in key from when WithServerSignInKey is not used.
const ServerSignInKeyEnv = "VAIF_SERVER_SIGNIN_KEY"

// The magic-link routes, relative to /projects/{projectId}/auth/. In
// production they need the server sign-in key and the end user's address
// (requireServerSignIn).
const (
	magicSendRoute  = "magic/send"
	magicTokenRoute = "magic/token"
)

const (
	serverSignInKeyPrefix = "vk_sgn_"
	// endUserIPHeader names the end user's address; the API reads it only
	// together with a valid server sign-in key.
	endUserIPHeader = "X-Vaif-End-User-Ip"
)

// serverSignInKeyRE is what the API accepts as a server sign-in key
// (apps/api lib/serverSignInKey.ts SERVER_SIGNIN_KEY_SHAPE). The API refuses
// anything else with 401 INVALID_API_KEY before the route runs, so a typo
// would fail every sign-in, refresh and sign-out.
var serverSignInKeyRE = regexp.MustCompile(`^vk_sgn_[0-9a-f]{48}$`)

// serverSignInRoutes are the only routes the API accepts the server sign-in
// key on (apps/api lib/serverSignInKey.ts SERVER_SIGNIN_ROUTES), relative to
// /projects/{projectId}/auth/. No other request carries the key.
var serverSignInRoutes = []string{
	"POST login",
	"POST signup",
	"POST refresh",
	"POST logout",
	"POST " + magicSendRoute,
	"POST " + magicTokenRoute,
	"POST forgot-password",
	"POST reset-password",
	"POST oauth/:provider/start",
	"POST oauth/token",
	"POST mfa/verify",
}

var routeParamRE = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// WithServerSignInKey sets the project's server sign-in key (vk_sgn_...),
// which otherwise comes from VAIF_SERVER_SIGNIN_KEY.
//
// The key is for servers only. The client sends it, in place of the project
// API key, on the 11 end-user sign-in routes and on no other request, and
// only together with the end user's public IP address (see
// ContextWithEndUserIP). The API then applies its per-address sign-in limits
// to each end user instead of to your server's single address. A key that is
// not vk_sgn_ followed by 48 lowercase hex characters makes NewClient fail.
func WithServerSignInKey(key string) Option {
	return func(c *Client) {
		c.serverSignInKey = key
		c.serverSignInKeySet = true
	}
}

// WithLocalDevelopment marks the client as one used for local development
// against an API on this machine. It takes effect only when the base URL's
// host is localhost, 127.0.0.1 or ::1, and then:
//
//   - the magic-link send and exchange (SendMagicLink, ExchangeMagicLink and
//     the generated operations for their routes) need neither the server
//     sign-in key nor the end user's address;
//   - a private, loopback, link-local or unique-local end-user address is sent
//     as it is.
//
// Without it, a base URL on this machine (a sidecar or egress proxy in front
// of the hosted API, for example) keeps every production check. Never set it
// in production.
func WithLocalDevelopment() Option {
	return func(c *Client) { c.localDevelopment = true }
}

// errInvalidServerSignInKey never contains the key.
func errInvalidServerSignInKey() *Error {
	return &Error{
		Kind:    ErrInvalidArg,
		Code:    "INVALID_SERVER_SIGNIN_KEY",
		Message: "the server sign-in key (WithServerSignInKey or " + ServerSignInKeyEnv + ") must be " + serverSignInKeyPrefix + " followed by 48 lowercase hex characters, as shown under API keys",
	}
}

// resolveServerSignInKey settles the key for a project client: the option,
// else the environment; none leaves it "". A malformed key is an error.
func (c *Client) resolveServerSignInKey() error {
	if !c.serverSignInKeySet {
		c.serverSignInKey = os.Getenv(ServerSignInKeyEnv)
	}
	if c.serverSignInKey == "" {
		return nil
	}
	if !serverSignInKeyRE.MatchString(c.serverSignInKey) {
		c.serverSignInKey = ""
		return errInvalidServerSignInKey()
	}
	return nil
}

// isServerSignInRoute reports whether method and path (as sent, relative to
// the base URL) name one of serverSignInRoutes for projectID. The match is
// exact, segment by segment.
func isServerSignInRoute(method, path, projectID string) bool {
	if projectID == "" {
		return false
	}
	prefix := "/projects/" + url.PathEscape(projectID) + "/auth/"
	rest, ok := strings.CutPrefix(path, prefix)
	if !ok {
		return false
	}
	got := strings.Split(rest, "/")
	verb := strings.ToUpper(method)
	for _, route := range serverSignInRoutes {
		routeMethod, template, _ := strings.Cut(route, " ")
		if routeMethod != verb {
			continue
		}
		want := strings.Split(template, "/")
		if len(want) != len(got) {
			continue
		}
		match := true
		for i, segment := range want {
			if strings.HasPrefix(segment, ":") {
				match = match && routeParamRE.MatchString(got[i])
			} else {
				match = match && segment == got[i]
			}
		}
		if match {
			return true
		}
	}
	return false
}

type endUserIPKey struct{}

// ContextWithEndUserIP returns a copy of ctx that names the public IP address
// of the person a request is made for. With a server sign-in key, the
// client sends it in X-VAIF-End-User-IP on the sign-in routes called with
// that context, including a refresh the call starts. Read it from your
// platform's trusted client-address header, never from the leftmost
// X-Forwarded-For entry, which the client can set.
func ContextWithEndUserIP(ctx context.Context, ip string) context.Context {
	return context.WithValue(ctx, endUserIPKey{}, ip)
}

// EndUserIPFromContext returns the address ContextWithEndUserIP stored, if any.
func EndUserIPFromContext(ctx context.Context) (string, bool) {
	ip, ok := ctx.Value(endUserIPKey{}).(string)
	return ip, ok
}

// IPv4 address literal as the API accepts it (net.isIPv4: no leading zeros).
var ipv4LiteralRE = regexp.MustCompile(`^(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)(?:\.(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)){3}$`)

// mappedIPv4RE is an IPv4-mapped IPv6 address in dotted form, which the API
// reads as the IPv4 address.
var mappedIPv4RE = regexp.MustCompile(`(?i)^::ffff:(\d{1,3}(?:\.\d{1,3}){3})$`)

func mustPrefixes(list ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(list))
	for i, s := range list {
		out[i] = netip.MustParsePrefix(s)
	}
	return out
}

// notPublicIPv4 are the IPv4 ranges the API refuses as an end user's address
// in production (apps/api lib/sanitize.ts isPrivateIP), with all of multicast
// and the reserved block, which no end user has.
var notPublicIPv4 = mustPrefixes(
	"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16",
	"172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24", "192.168.0.0/16",
	"198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4",
)

// embeddedIPv4 are the IPv6 forms that embed or translate an IPv4 address
// (apps/api lib/ipv6.ts), each refused whole, with the documentation range.
var embeddedIPv4 = mustPrefixes(
	"::/96", "::ffff:0:0/96", "::ffff:0:0:0/96", "64:ff9b::/96", "64:ff9b:1::/48",
	"2002::/16", "2001::/32", "2001:db8::/32",
)

// globalUnicast is 2000::/3, the only IPv6 space the API counts as public.
var globalUnicast = netip.MustParsePrefix("2000::/3")

func inAny(addr netip.Addr, prefixes []netip.Prefix) bool {
	for _, p := range prefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// usableEndUserIP returns raw when it is exactly one IPv4 or IPv6 address
// literal (no port, zone, brackets or list) that the API accepts, and "" when
// it is not. The production API refuses private, loopback, link-local,
// unique-local and other non-public addresses, so they are usable only in
// local development (developmentAPI). A private address usually means the
// server read an internal proxy or load balancer instead of the platform's
// client-address header.
func usableEndUserIP(raw string, development bool) string {
	if raw == "" || len(raw) > 45 {
		return ""
	}
	text := raw
	if m := mappedIPv4RE.FindStringSubmatch(raw); m != nil {
		text = m[1]
	}
	var public bool
	if ipv4LiteralRE.MatchString(text) {
		addr := netip.MustParseAddr(text)
		public = !inAny(addr, notPublicIPv4)
	} else {
		if text != raw || !strings.Contains(raw, ":") {
			return ""
		}
		addr, err := netip.ParseAddr(raw)
		if err != nil || !addr.Is6() || addr.Zone() != "" {
			return ""
		}
		public = globalUnicast.Contains(addr) && !inAny(addr, embeddedIPv4)
	}
	if public || development {
		return raw
	}
	return ""
}

// developmentAPI reports whether the client was made with
// WithLocalDevelopment and talks to an API on this machine, the only case in
// which a private end-user address is sent and a magic link needs no server
// sign-in key. A local base URL alone is not enough: it can be a proxy in
// front of the hosted API.
func (c *Client) developmentAPI() bool {
	if !c.localDevelopment {
		return false
	}
	u, err := url.Parse(c.baseURL)
	return err == nil && allowsCleartext(u.Hostname())
}

// endUserIP is the usable end-user address for a call: explicit when given,
// else the one in ctx; "" when there is none.
func (c *Client) endUserIP(ctx context.Context, explicit string) string {
	raw := explicit
	if raw == "" {
		raw, _ = EndUserIPFromContext(ctx)
	}
	return usableEndUserIP(raw, c.developmentAPI())
}

func errServerSignInKeyRequired() *Error {
	return &Error{
		Kind:    ErrInvalidArg,
		Code:    "SERVER_SIGNIN_KEY_REQUIRED",
		Message: "magic links from a server need the project's server sign-in key in " + ServerSignInKeyEnv + " or WithServerSignInKey (create one under API keys)",
	}
}

// requireServerSignIn refuses a magic-link call that would go out without the
// key or without the end user's address. Without them, every user of the app
// shares the server's address in the API's limits (3 sends per 10 minutes),
// so anyone could stop link sign-in for the whole app. In local development
// (developmentAPI) nothing is required.
func (c *Client) requireServerSignIn(ip string) error {
	if c.developmentAPI() {
		return nil
	}
	if c.serverSignInKey == "" {
		return errServerSignInKeyRequired()
	}
	if ip == "" {
		return &Error{
			Kind:    ErrInvalidArg,
			Code:    "END_USER_IP_REQUIRED",
			Message: "magic links from a server need the end user's public IP address: pass MagicLinkSendOptions.EndUserIP (or ContextWithEndUserIP), read from your platform's trusted client-address header; a private, loopback or link-local address means it read an internal proxy or load balancer",
		}
	}
	return nil
}

// magicLinkRoute returns magicSendRoute or magicTokenRoute when method and
// path (as sent, relative to the base URL) name POST
// /projects/{projectId}/auth/magic/send or .../magic/token, for any project,
// and "" otherwise.
func magicLinkRoute(method, path string) string {
	if strings.ToUpper(method) != http.MethodPost {
		return ""
	}
	rest, ok := strings.CutPrefix(path, "/projects/")
	if !ok {
		return ""
	}
	project, route, ok := strings.Cut(rest, "/auth/")
	if !ok || project == "" || strings.Contains(project, "/") {
		return ""
	}
	if route == magicSendRoute || route == magicTokenRoute {
		return route
	}
	return ""
}

// checkMagicLinkRequest is the transport's check of a magic-link send or
// exchange, whichever layer makes it: SendMagicLink, ExchangeMagicLink or the
// generated operations. Before any request, a send's redirectUrl must pass
// checkMagicRedirect, and the request must go out with the server sign-in key
// and a usable end-user address (requireServerSignIn), so a request for
// another project, which the key is not sent with, is refused too. In local
// development (developmentAPI) only the redirect is checked.
func (c *Client) checkMagicLinkRequest(ctx context.Context, req request, payload []byte) error {
	route := magicLinkRoute(req.method, req.path)
	if route == "" {
		return nil
	}
	if route == magicSendRoute {
		// Keys are matched exactly, as the API reads the body.
		var body map[string]json.RawMessage
		var redirect string
		if json.Unmarshal(payload, &body) == nil {
			_ = json.Unmarshal(body["redirectUrl"], &redirect)
		}
		if err := checkMagicRedirect(redirect); err != nil {
			return err
		}
	}
	if !c.developmentAPI() && !isServerSignInRoute(req.method, req.path, c.projectID) {
		return errServerSignInKeyRequired()
	}
	return c.requireServerSignIn(c.endUserIP(ctx, req.endUserIP))
}

// applyServerSignIn sets the key headers on an API request. Every request
// loses any X-VAIF-End-User-IP it was given. A request to one of the sign-in
// routes, from a client with a server sign-in key and for a usable end-user
// address, carries the key in x-vaif-key in place of the project key, the
// address, and no other key header and no Origin (the API refuses the key
// with an Origin, as from a browser).
func (c *Client) applyServerSignIn(ctx context.Context, req request, h http.Header) {
	h.Del(endUserIPHeader)
	if c.serverSignInKey == "" || !isServerSignInRoute(req.method, req.path, c.projectID) {
		return
	}
	h.Del("Origin")
	ip := c.endUserIP(ctx, req.endUserIP)
	if ip == "" {
		return
	}
	h.Del("X-Api-Key")
	h.Del("Apikey")
	h.Set(apiKeyHeader, c.serverSignInKey)
	h.Set(endUserIPHeader, ip)
}

// isAPIKeyRefusal reports whether the API refused the request's key rather
// than its session: 401 INVALID_API_KEY for a revoked, rotated or mistyped
// key, and the SERVER_SIGNIN_KEY_* refusals. Such an answer says nothing
// about the user's session.
func isAPIKeyRefusal(e *Error) bool {
	return e.Code == "INVALID_API_KEY" || strings.HasPrefix(e.Code, "SERVER_SIGNIN_KEY_")
}
