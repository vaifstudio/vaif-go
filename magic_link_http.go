package vaif

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// maxCallbackBody bounds the exchange request ReadMagicLinkCallback reads.
const maxCallbackBody = 4096

// sameSitePathRE is a path on this site: it starts with one "/", and holds
// no backslash, space, control character, quote, angle bracket or fragment.
var sameSitePathRE = regexp.MustCompile(`^/(?:[A-Za-z0-9\-._~%/:@!$&()*+,;=?]*)$`)

func sameSitePath(p string) bool {
	return sameSitePathRE.MatchString(p) && !strings.HasPrefix(p, "//")
}

// NewMagicLinkCallbackPage returns the handler for the page your magic links
// return to: serve it with GET at the RedirectURL you pass to SendMagicLink.
//
// The page loads nothing. Its one inline script, allowed by a nonce made for
// each response, reads the link's code from the URL fragment, removes the
// fragment from the address bar before anything else, and posts it as JSON
// to exchangePath, your exchange endpoint on this site (see
// ReadMagicLinkCallback). For a link sent from the console it posts
// {"confirm":true} instead. The page then follows the endpoint's answer:
//
//	{"redirectTo": "/path"}  signed in: go to this path on the site
//	{"url": "https://..."}   open VAIF's confirmation page (BeginMagicLinkConfirm)
//	{"code": "MAGIC_LINK_OTHER_DEVICE"}  show the other-device page
//
// Any other answer shows "This sign-in link cannot be used". Both pages link
// to signInPath. Paths must start with a single "/".
func NewMagicLinkCallbackPage(exchangePath, signInPath string) (http.Handler, error) {
	if !sameSitePath(exchangePath) {
		return nil, invalidArg("exchangePath must be a path on this site, starting with a single /")
	}
	if !sameSitePath(signInPath) {
		return nil, invalidArg("signInPath must be a path on this site, starting with a single /")
	}
	endpoint, err := json.Marshal(exchangePath) // escapes <, > and & for a script
	if err != nil {
		return nil, err
	}
	return &magicCallbackPage{endpoint: string(endpoint), signIn: html.EscapeString(signInPath)}, nil
}

type magicCallbackPage struct{ endpoint, signIn string }

// magicCallbackScript is the page's script. fetch() keeps its default
// "cors" mode: under the page's no-referrer policy a request in any other
// mode would be sent with "Origin: null", which ReadMagicLinkCallback refuses.
const magicCallbackScript = `(function(){
var E=%ENDPOINT%;
var h=location.hash.slice(1);
history.replaceState(null,"",location.pathname+location.search);
var p=new URLSearchParams(h);
function show(id){document.getElementById("working").hidden=true;document.getElementById(id).hidden=false;}
function call(input){return fetch(E,{method:"POST",credentials:"same-origin",cache:"no-store",headers:{"content-type":"application/json"},body:JSON.stringify(input)}).then(function(r){return r.json().then(function(b){return{ok:r.ok,body:b||{}};},function(){return{ok:false,body:{}};});});}
function fail(){show("failed");}
function finish(res){
var b=res.body;
if(res.ok&&typeof b.url==="string"&&/^https?:\/\//.test(b.url)){location.assign(b.url);return;}
if(res.ok&&typeof b.redirectTo==="string"&&/^\/(?![\/\\])/.test(b.redirectTo)){location.replace(b.redirectTo);return;}
show(b.code==="MAGIC_LINK_OTHER_DEVICE"?"other":"failed");
}
if(p.get("vaif_magic")==="confirm"&&!p.has("vaif_magic_code")){call({confirm:true}).then(finish,fail);}
else if(p.get("vaif_magic_code")&&p.get("vaif_flow")){call({code:p.get("vaif_magic_code"),flowId:p.get("vaif_flow")}).then(finish,fail);}
else{fail();}
})();`

const magicCallbackHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="referrer" content="no-referrer">
<meta name="robots" content="noindex">
<title>Signing you in</title>
<style nonce="%NONCE%">body{font-family:system-ui,sans-serif;max-width:32rem;margin:4rem auto;padding:0 1rem;line-height:1.5}[hidden]{display:none}</style>
</head>
<body>
<main>
<p id="working">Signing you in…</p>
<section id="other" hidden>
<h1>%OTHER_TITLE%</h1>
<p>%OTHER_BODY%</p>
<p><a href="%SIGN_IN%">%OTHER_ACTION%</a></p>
</section>
<section id="failed" hidden>
<h1>This sign-in link cannot be used</h1>
<p>This sign-in link expired, was already used, or was opened in a different browser. Ask for a new link.</p>
<p><a href="%SIGN_IN%">%OTHER_ACTION%</a></p>
</section>
</main>
<script nonce="%NONCE%">%SCRIPT%</script>
</body>
</html>
`

func (p *magicCallbackPage) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	nonce, err := randomBase64URL(16)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	page := strings.NewReplacer(
		"%NONCE%", nonce,
		"%OTHER_TITLE%", html.EscapeString(MagicLinkOtherDeviceTitle),
		"%OTHER_BODY%", html.EscapeString(MagicLinkOtherDeviceBody),
		"%OTHER_ACTION%", html.EscapeString(MagicLinkOtherDeviceAction),
		"%SIGN_IN%", p.signIn,
		"%SCRIPT%", strings.Replace(magicCallbackScript, "%ENDPOINT%", p.endpoint, 1),
	).Replace(magicCallbackHTML)
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'nonce-"+nonce+"'; style-src 'nonce-"+nonce+"'; connect-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	if r.Method == http.MethodHead {
		return
	}
	_, _ = io.WriteString(w, page)
}

// MagicLinkCallback is what the callback page posted: a code and its flow,
// or Confirm for a link sent from the console. Printed with fmt or log/slog,
// it shows neither the code nor the flow ID.
type MagicLinkCallback struct {
	Code    string
	FlowID  string
	Confirm bool
}

// Format prints the callback without its code or flow ID, in every verb.
func (cb MagicLinkCallback) Format(s fmt.State, _ rune) {
	fmt.Fprintf(s, "vaif.MagicLinkCallback{Code: %q, FlowID: %q, Confirm: %t}", redacted(cb.Code), redacted(cb.FlowID), cb.Confirm)
}

// LogValue is the callback for log/slog, without its code or flow ID.
func (cb MagicLinkCallback) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("Code", redacted(cb.Code)),
		slog.String("FlowID", redacted(cb.FlowID)),
		slog.Bool("Confirm", cb.Confirm),
	)
}

// crossSiteRequest refuses a request that did not come from a page on the
// site; message names what was expected.
func crossSiteRequest(message string) *Error {
	return &Error{Kind: ErrAuth, Code: "CROSS_SITE_REQUEST", Message: message}
}

// sameOriginRequest reports whether r carries exactly one Origin header,
// equal to origin, and no Sec-Fetch-Site header other than one "same-origin".
// A browser that sends no fetch metadata is judged by Origin alone.
func sameOriginRequest(r *http.Request, origin string) bool {
	if got := r.Header.Values("Origin"); len(got) != 1 || got[0] != origin {
		return false
	}
	site := r.Header.Values("Sec-Fetch-Site")
	return len(site) == 0 || (len(site) == 1 && site[0] == "same-origin")
}

// RequireSameOrigin checks that r, a request to your endpoint that sends a
// magic link (SendMagicLink) or to the one that takes the 6-digit code from
// the email, came from a page on your site. Call it before reading the form.
//
// Without it, another site's page can submit the form with the attacker's
// email address: the verifier lands in the person's session, and the
// attacker's link then signs the person in to the attacker's account.
//
// It returns CROSS_SITE_REQUEST (answer 403) when the Origin header is not
// exactly one value equal to appOrigin, or Sec-Fetch-Site is present and not
// "same-origin". appOrigin is your site's origin, such as
// https://app.example.com, from your configuration, never from the request;
// one that is not an http(s) origin returns ErrInvalidArg (a final "/" is
// allowed; any other path is not). It is compared as a browser writes it in
// Origin: in lower case, an internationalized host in punycode (xn--), no
// default port. It reads headers only, never the body.
//
// Browsers send "Origin: null" on a form post from a page served with
// Referrer-Policy: no-referrer, so serve the page that posts with the default
// policy or same-origin, or post with fetch.
func RequireSameOrigin(r *http.Request, appOrigin string) error {
	origin, err := serializedOrigin(appOrigin)
	if err != nil {
		return err
	}
	if !sameOriginRequest(r, origin) {
		return crossSiteRequest("magic-link requests must come from a page on " + origin)
	}
	return nil
}

func callbackInvalid() *Error {
	return &Error{Kind: ErrValidation, Code: magicLinkInvalidCode, Message: magicLinkInvalidMessage}
}

const appOriginMessage = "appOrigin must be your site's origin, such as https://app.example.com, with no path"

// serializedOrigin is raw as a browser's Origin header names it: scheme and
// host in lower case, an internationalized host in punycode (xn--), no
// default port, no path. A final "/" is the empty path, as in
// https://app.example.com/.
func serializedOrigin(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(raw, "?#") {
		return "", invalidArg(appOriginMessage)
	}
	scheme := strings.ToLower(u.Scheme)
	host, ok := asciiHost(u.Hostname())
	if !ok {
		return "", invalidArg(appOriginMessage)
	}
	port := u.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		host += ":" + port
	}
	return scheme + "://" + host, nil
}

// ReadMagicLinkCallback checks that r is the callback page's request to your
// exchange endpoint and returns what it carries. It refuses, with
// CROSS_SITE_REQUEST, a request whose Origin is not exactly appOrigin or
// whose Sec-Fetch-Site is present and not "same-origin", and, with
// MAGIC_LINK_INVALID, anything but a POST with a JSON body of at most 4 KiB
// holding exactly {"code", "flowId"} or {"confirm": true}. appOrigin is your
// site's origin, from your configuration, never from the request, compared
// as RequireSameOrigin compares it.
//
// With the result, look up the verifier for FlowID in the person's session
// and call Auth.ExchangeMagicLink, or for Confirm call
// Auth.BeginMagicLinkConfirm and answer {"url": ...}.
func ReadMagicLinkCallback(r *http.Request, appOrigin string) (*MagicLinkCallback, error) {
	origin, err := serializedOrigin(appOrigin)
	if err != nil {
		return nil, err
	}
	if r.Method != http.MethodPost {
		return nil, callbackInvalid()
	}
	if !sameOriginRequest(r, origin) {
		return nil, crossSiteRequest("the magic-link exchange must come from the callback page on " + origin)
	}
	if media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || media != "application/json" {
		return nil, callbackInvalid()
	}
	if r.Body == nil {
		return nil, callbackInvalid()
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxCallbackBody+1))
	if err != nil || len(raw) > maxCallbackBody {
		return nil, callbackInvalid()
	}
	var body struct {
		Code    *string `json:"code"`
		FlowID  *string `json:"flowId"`
		Confirm *bool   `json:"confirm"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		return nil, callbackInvalid()
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, callbackInvalid()
	}
	switch {
	case body.Confirm != nil && *body.Confirm && body.Code == nil && body.FlowID == nil:
		return &MagicLinkCallback{Confirm: true}, nil
	case body.Confirm == nil && body.Code != nil && body.FlowID != nil &&
		magicCodeRE.MatchString(*body.Code) && magicFlowIDRE.MatchString(*body.FlowID):
		return &MagicLinkCallback{Code: *body.Code, FlowID: *body.FlowID}, nil
	}
	return nil, callbackInvalid()
}
