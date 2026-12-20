package vaif

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// Same-browser magic links (PKCE S256).
//
// Your server sends the link with SendMagicLink and keeps the returned
// CodeVerifier in the person's own session, keyed by FlowID. The email link
// goes to the VAIF API, which redirects the browser to your callback page with
// the one-time code in the URL fragment:
//
//	https://app.example.com/auth/callback#vaif_magic_code=<code>&vaif_flow=<flowId>
//
// The fragment never reaches a server. The callback page
// (NewMagicLinkCallbackPage) reads it, removes it from the address bar and
// posts it to your exchange endpoint, which checks the request with
// ReadMagicLinkCallback, finds the verifier for the flow in the person's
// session and calls ExchangeMagicLink. Only the browser that asked for the
// link holds that session, so the link signs no one in anywhere else. No URL
// ever carries an access token or a refresh token.

// The page shown when a link is opened in a browser that did not ask for it.
// It names no address and no account.
const (
	MagicLinkOtherDeviceTitle  = "Open this link on the device where you asked for it"
	MagicLinkOtherDeviceBody   = "This sign-in link only works in the browser where you asked for it. Open the email there and select the link again, or ask for a new link in this browser. If you did not ask for a link, close this page: no one was signed in."
	MagicLinkOtherDeviceAction = "Ask for a new link"
)

const magicLinkInvalidMessage = "This sign-in link is incomplete. Ask for a new link."

// magicLinkInvalidCode is the code of magicLinkInvalid (ErrInvalidArg) and of
// ReadMagicLinkCallback's refusal (ErrValidation).
const magicLinkInvalidCode = "MAGIC_LINK_INVALID"

const magicLinkProjectMessage = "magic links sign in a project's users: create the client with NewClient and the projectID"

var (
	// magicCodeRE is base64url(32 random bytes), the code in the fragment.
	magicCodeRE = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	// magicFlowIDRE is base64url(16 random bytes). Not a secret: it only
	// indexes the verifiers a session keeps.
	magicFlowIDRE = regexp.MustCompile(`^[A-Za-z0-9_-]{22}$`)
	// magicFallbackCodeRE is the 6-digit code in the email, after spaces and
	// hyphens are removed.
	magicFallbackCodeRE = regexp.MustCompile(`^[0-9]{6}$`)
)

// MagicLinkSendOptions are the options of SendMagicLink.
type MagicLinkSendOptions struct {
	// RedirectURL is your callback page: an https URL (http only for
	// localhost, 127.0.0.1 and ::1) that matches an entry with a path under
	// Authentication > URL configuration > Redirect URLs. It must not carry
	// a vaif_ query parameter or a fragment. Required.
	RedirectURL string
	// EndUserIP is the public IP address of the person asking for the link,
	// read from your platform's trusted client-address header. When empty,
	// the address in ctx (ContextWithEndUserIP) is used.
	EndUserIP string
}

// MagicLinkFlow is a sent magic link's flow. Keep CodeVerifier in the
// person's own server-side or encrypted HttpOnly session, keyed by FlowID,
// for 15 minutes. Never put it in a response body, a URL or a log. A flow
// printed with fmt or log/slog shows neither its flow ID nor its verifier;
// encoding/json still writes every field.
type MagicLinkFlow struct {
	// FlowID comes back in the callback page's fragment (vaif_flow).
	FlowID string
	// CodeVerifier proves the link was asked for in this session. The API
	// only ever sees its S256 challenge until the exchange.
	CodeVerifier string
	// ExpiresIn is the link's life in seconds (900).
	ExpiresIn int
}

// MagicLinkExchange is the input of ExchangeMagicLink. Set Code or
// FallbackCode, not both. Printed with fmt or log/slog, it shows no code,
// flow ID or verifier.
type MagicLinkExchange struct {
	// Code is the vaif_magic_code from the callback page's fragment.
	Code string
	// FallbackCode is the 6-digit code from the email, typed by the person
	// in the browser that asked for the link. FlowID is required with it.
	FallbackCode string
	// FlowID is the vaif_flow from the fragment, or the flow the person's
	// session holds for a FallbackCode.
	FlowID string
	// CodeVerifier is the verifier your session kept for FlowID. When the
	// session has none (the link was opened in another browser), pass ""
	// and ExchangeMagicLink returns MAGIC_LINK_OTHER_DEVICE without a request.
	CodeVerifier string
	// EndUserIP is the person's public IP address; when empty, the address
	// in ctx (ContextWithEndUserIP) is used.
	EndUserIP string
}

// MagicLinkConfirm starts the confirmation of a link sent from the console.
// Printed with fmt or log/slog, it shows no URL, flow ID or verifier.
type MagicLinkConfirm struct {
	// URL is VAIF's "Continue as <email>?" page for the browser to open. It
	// carries the new flow's challenge and id, never a code.
	URL string
	// FlowID and CodeVerifier are kept in the session as for SendMagicLink.
	FlowID       string
	CodeVerifier string
}

// redacted is what a printed magic-link value shows for a code, a verifier,
// a flow ID or a continue URL, none of which is ever logged (protocol
// section 16): "[redacted]", or "" for an empty one.
func redacted(v string) string {
	if v == "" {
		return ""
	}
	return "[redacted]"
}

// Format prints the flow without its flow ID or verifier, in every verb.
func (f MagicLinkFlow) Format(s fmt.State, _ rune) {
	fmt.Fprintf(s, "vaif.MagicLinkFlow{FlowID: %q, CodeVerifier: %q, ExpiresIn: %d}", redacted(f.FlowID), redacted(f.CodeVerifier), f.ExpiresIn)
}

// LogValue is the flow for log/slog, without its flow ID or verifier.
func (f MagicLinkFlow) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("FlowID", redacted(f.FlowID)),
		slog.String("CodeVerifier", redacted(f.CodeVerifier)),
		slog.Int("ExpiresIn", f.ExpiresIn),
	)
}

// Format prints the exchange without its codes, flow ID or verifier, in
// every verb.
func (in MagicLinkExchange) Format(s fmt.State, _ rune) {
	fmt.Fprintf(s, "vaif.MagicLinkExchange{Code: %q, FallbackCode: %q, FlowID: %q, CodeVerifier: %q, EndUserIP: %q}",
		redacted(in.Code), redacted(in.FallbackCode), redacted(in.FlowID), redacted(in.CodeVerifier), in.EndUserIP)
}

// LogValue is the exchange for log/slog, without its codes, flow ID or
// verifier.
func (in MagicLinkExchange) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("Code", redacted(in.Code)),
		slog.String("FallbackCode", redacted(in.FallbackCode)),
		slog.String("FlowID", redacted(in.FlowID)),
		slog.String("CodeVerifier", redacted(in.CodeVerifier)),
		slog.String("EndUserIP", in.EndUserIP),
	)
}

// Format prints the confirmation without its URL, flow ID or verifier, in
// every verb.
func (c MagicLinkConfirm) Format(s fmt.State, _ rune) {
	fmt.Fprintf(s, "vaif.MagicLinkConfirm{URL: %q, FlowID: %q, CodeVerifier: %q}", redacted(c.URL), redacted(c.FlowID), redacted(c.CodeVerifier))
}

// LogValue is the confirmation for log/slog, without its URL, flow ID or
// verifier.
func (c MagicLinkConfirm) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("URL", redacted(c.URL)),
		slog.String("FlowID", redacted(c.FlowID)),
		slog.String("CodeVerifier", redacted(c.CodeVerifier)),
	)
}

func randomBase64URL(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func s256Challenge(verifier string) string {
	digest := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(digest[:])
}

// newMagicFlow makes a verifier (32 random bytes) and a flow id (16).
func newMagicFlow() (flowID, verifier string, err error) {
	if verifier, err = randomBase64URL(32); err != nil {
		return "", "", err
	}
	if flowID, err = randomBase64URL(16); err != nil {
		return "", "", err
	}
	return flowID, verifier, nil
}

func magicLinkInvalid() *Error {
	return &Error{Kind: ErrInvalidArg, Code: magicLinkInvalidCode, Message: magicLinkInvalidMessage}
}

func magicLinkOtherDevice() *Error {
	return &Error{Kind: ErrInvalidArg, Code: "MAGIC_LINK_OTHER_DEVICE", Message: MagicLinkOtherDeviceTitle}
}

func invalidRedirect(reason string) *Error {
	return &Error{Kind: ErrInvalidArg, Code: "INVALID_REDIRECT_URL", Message: "RedirectURL " + reason}
}

// checkMagicRedirect applies the API's rules that can be checked without the
// project's Redirect URLs list, so a mistake fails before the request.
func checkMagicRedirect(raw string) error {
	if raw == "" {
		return invalidRedirect("is required: your callback page's URL")
	}
	if len(raw) > 2048 {
		return invalidRedirect("must be at most 2048 characters")
	}
	u, err := url.Parse(raw)
	if err != nil || !u.IsAbs() || u.Host == "" {
		return invalidRedirect("must be an absolute https URL")
	}
	if u.Scheme != "https" && (u.Scheme != "http" || !allowsCleartext(u.Hostname())) {
		return invalidRedirect("must use https (http only for localhost, 127.0.0.1 and ::1)")
	}
	if u.User != nil {
		return invalidRedirect("must not contain a user name or password")
	}
	if u.Fragment != "" || strings.Contains(raw, "#") {
		return invalidRedirect("must not have a fragment: the API writes the link's code there")
	}
	for key := range u.Query() {
		if strings.HasPrefix(strings.ToLower(key), "vaif_") {
			return invalidRedirect("must not carry a vaif_ query parameter")
		}
	}
	return nil
}

// SendMagicLink emails a sign-in link that only the session that asked for it
// can finish (POST /projects/{projectId}/auth/magic/send). It sends the S256
// challenge of a new verifier and returns the flow id and the verifier, which
// your server keeps in the person's own session. The API answers the same way
// whether or not the address has an account.
//
// It needs the server sign-in key (SERVER_SIGNIN_KEY_REQUIRED) and the
// person's public IP address (END_USER_IP_REQUIRED), and refuses before any
// request without them, unless the client was made with
// WithLocalDevelopment and talks to an API on this machine. A
// 429 is returned as an *Error with RetryAfter set; it is not retried.
func (a *AuthClient) SendMagicLink(ctx context.Context, email string, opts MagicLinkSendOptions) (*MagicLinkFlow, error) {
	if a.client.projectID == "" {
		return nil, errProjectIDRequired(magicLinkProjectMessage)
	}
	if strings.TrimSpace(email) == "" {
		return nil, invalidArg("email must not be empty")
	}
	if err := checkMagicRedirect(opts.RedirectURL); err != nil {
		return nil, err
	}
	ip := a.client.endUserIP(ctx, opts.EndUserIP)
	if err := a.client.requireServerSignIn(ip); err != nil {
		return nil, err
	}
	flowID, verifier, err := newMagicFlow()
	if err != nil {
		return nil, err
	}
	resp, err := a.client.do(ctx, request{
		method: http.MethodPost,
		path:   a.path(magicSendRoute),
		body: map[string]any{
			"email":               email,
			"redirectUrl":         opts.RedirectURL,
			"codeChallenge":       s256Challenge(verifier),
			"codeChallengeMethod": "S256",
			"flowId":              flowID,
		},
		endUserIP: ip,
	})
	if err != nil {
		return nil, err
	}
	var body struct {
		ExpiresIn int `json:"expiresIn"`
	}
	if err := decodeJSON(resp, &body); err != nil {
		return nil, err
	}
	if body.ExpiresIn <= 0 {
		body.ExpiresIn = 900
	}
	return &MagicLinkFlow{FlowID: flowID, CodeVerifier: verifier, ExpiresIn: body.ExpiresIn}, nil
}

// ExchangeMagicLink turns a magic link's code into a session (POST
// /projects/{projectId}/auth/magic/token, the only place a link becomes a
// session). It sends the code, or the 6-digit fallback code with its flow,
// together with the verifier the person's session kept. As SignIn does, the
// client adopts the session and notifies SIGNED_IN listeners; when MFA is
// enrolled the result has MFARequired and a ChallengeToken for VerifyMFA.
//
// Malformed input returns MAGIC_LINK_INVALID, and a missing verifier
// MAGIC_LINK_OTHER_DEVICE (show MagicLinkOtherDeviceTitle and
// MagicLinkOtherDeviceBody), both without a request. The API answers 400
// INVALID_GRANT, with one message, for a code that expired, was used or was
// opened in another browser. Remove the flow from the session after a
// success or an error for which IsRetryableMagicLinkError is false.
func (a *AuthClient) ExchangeMagicLink(ctx context.Context, in MagicLinkExchange) (*SignInResult, error) {
	if a.client.projectID == "" {
		return nil, errProjectIDRequired(magicLinkProjectMessage)
	}
	payload := map[string]any{}
	switch {
	case in.Code != "" && in.FallbackCode == "":
		if !magicCodeRE.MatchString(in.Code) || (in.FlowID != "" && !magicFlowIDRE.MatchString(in.FlowID)) {
			return nil, magicLinkInvalid()
		}
		// The API refuses a flowId alongside a code.
		payload["code"] = in.Code
	case in.FallbackCode != "" && in.Code == "":
		otp := strings.NewReplacer(" ", "", "-", "").Replace(in.FallbackCode)
		if !magicFallbackCodeRE.MatchString(otp) || !magicFlowIDRE.MatchString(in.FlowID) {
			return nil, magicLinkInvalid()
		}
		payload["otp"] = otp
		payload["flowId"] = in.FlowID
	default:
		return nil, magicLinkInvalid()
	}
	if !verifierRE.MatchString(in.CodeVerifier) {
		return nil, magicLinkOtherDevice()
	}
	payload["codeVerifier"] = in.CodeVerifier
	ip := a.client.endUserIP(ctx, in.EndUserIP)
	if err := a.client.requireServerSignIn(ip); err != nil {
		return nil, err
	}
	resp, err := a.client.do(ctx, request{method: http.MethodPost, path: a.path(magicTokenRoute), body: payload, endUserIP: ip})
	if err != nil {
		return nil, err
	}
	var body tokenBody
	if err := decodeJSON(resp, &body); err != nil {
		return nil, err
	}
	if body.MFARequired {
		if body.ChallengeToken == "" {
			return nil, &Error{Kind: ErrBadResponse, Status: resp.status, Message: "response did not include a challenge token"}
		}
		return &SignInResult{MFARequired: true, ChallengeToken: body.ChallengeToken}, nil
	}
	session, err := sessionFrom(&body, refreshTokenFrom(resp.header), resp.status)
	if err != nil {
		return nil, err
	}
	a.set(session, EventSignedIn)
	return &SignInResult{Session: session}, nil
}

// BeginMagicLinkConfirm starts a new flow for a link sent from the console,
// whose callback fragment is #vaif_magic=confirm and carries no code. Keep
// the flow in the session as for SendMagicLink and send the browser to URL,
// VAIF's "Continue as <email>?" page. When the person continues, VAIF
// redirects to your callback page with a code for this flow. No request is
// made here.
func (a *AuthClient) BeginMagicLinkConfirm() (*MagicLinkConfirm, error) {
	if a.client.projectID == "" {
		return nil, errProjectIDRequired(magicLinkProjectMessage)
	}
	flowID, verifier, err := newMagicFlow()
	if err != nil {
		return nil, err
	}
	query := url.Values{}
	query.Set("code_challenge", s256Challenge(verifier))
	query.Set("flow", flowID)
	return &MagicLinkConfirm{
		URL:          a.client.baseURL + a.path("magic/continue") + "?" + query.Encode(),
		FlowID:       flowID,
		CodeVerifier: verifier,
	}, nil
}

// IsRetryableMagicLinkError reports whether a magic-link call failed in a way
// that leaves the link's code usable: an error returned before any request
// (ErrInvalidArg, such as END_USER_IP_REQUIRED), a network error or timeout,
// a refusal of the server sign-in key or of the end-user address (401
// INVALID_API_KEY, a SERVER_SIGNIN_KEY_ code, 400 INVALID_END_USER_IP: the API
// answers these before the route runs), a 429 (the *Error's RetryAfter says
// when to try again) or a 5xx. Keep the flow's verifier then, so that a
// rotated or mistyped key does not waste the links in flight; remove it after
// a success or any other error.
func IsRetryableMagicLinkError(err error) bool {
	if err == nil {
		return false
	}
	var e *Error
	if !errors.As(err, &e) {
		return true
	}
	return errors.Is(e, ErrInvalidArg) || errors.Is(e, ErrNetwork) ||
		e.Status == http.StatusTooManyRequests || e.Status >= 500 ||
		isAPIKeyRefusal(e) || e.Code == "INVALID_END_USER_IP"
}
