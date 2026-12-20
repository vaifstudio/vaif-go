package vaif

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// testSignInKey is shaped like a server sign-in key (vk_sgn_ + 48 lowercase
// hex). It is built at run time so that no key-shaped literal sits in the
// source.
var testSignInKey = "vk_sgn_" + strings.Repeat("0123456789abcdef", 3)

const (
	testProject   = "proj_1"
	testPubKey    = "vk_pub_test"
	testPublicIP  = "93.184.216.34"
	testPublicIP6 = "2606:4700:4700::1111"
	testAppOrigin = "https://app.example.test"
	testCallback  = "https://app.example.test/auth/callback"
	testAPIBase   = "https://api.example.test"
)

type sentRequest struct {
	Method string
	Path   string
	Query  string
	Header http.Header
	Body   string
}

// recordingClient answers every request with respond and records it.
type recordingClient struct {
	mu   sync.Mutex
	sent []sentRequest
}

func (rc *recordingClient) requests() []sentRequest {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	return append([]sentRequest(nil), rc.sent...)
}

func newRecordingClient(t *testing.T, respond func(r *http.Request) *http.Response, opts ...Option) (*Client, *recordingClient, error) {
	t.Helper()
	rc := &recordingClient{}
	transport := transportFunc(func(r *http.Request) (*http.Response, error) {
		var body string
		if r.Body != nil {
			raw, _ := io.ReadAll(r.Body)
			body = string(raw)
		}
		rc.mu.Lock()
		rc.sent = append(rc.sent, sentRequest{Method: r.Method, Path: r.URL.EscapedPath(), Query: r.URL.RawQuery, Header: r.Header.Clone(), Body: body})
		rc.mu.Unlock()
		return respond(r), nil
	})
	all := append([]Option{WithBaseURL(testAPIBase), WithRetryPolicy(NoRetry()), WithHTTPClient(&http.Client{Transport: transport})}, opts...)
	c, err := NewClient(testProject, testPubKey, all...)
	return c, rc, err
}

func answer(status int, body string, header ...string) *http.Response {
	h := http.Header{"Content-Type": {"application/json"}}
	for i := 0; i+1 < len(header); i += 2 {
		h.Add(header[i], header[i+1])
	}
	return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body))}
}

// signInAnswers answers each route the tests call with a plausible body.
func signInAnswers(r *http.Request) *http.Response {
	p := r.URL.Path
	switch {
	case strings.HasSuffix(p, "/auth/oauth/google/start"):
		return answer(200, `{"url":"https://accounts.example.test/o","expiresIn":600}`)
	case strings.HasSuffix(p, "/auth/magic/send"):
		return answer(200, `{"ok":true,"expiresIn":900}`)
	case strings.HasSuffix(p, "/auth/me"):
		return answer(200, `{"user":{"id":"u1"}}`)
	case strings.HasSuffix(p, "/auth/mfa/enroll-start"):
		return answer(200, `{"enrollToken":"e","otpauthUri":"otpauth://x","secret":"s","expiresInSeconds":600}`)
	case strings.Contains(p, "/auth/"):
		return answer(200, `{"ok":true,"accessToken":"at","expiresIn":900,"user":{"id":"u1"}}`, "Set-Cookie", "project_refresh_token=rt2; HttpOnly")
	default:
		return answer(200, `{"data":[],"count":0}`)
	}
}

func setKeyEnv(t *testing.T, value string) { t.Setenv(ServerSignInKeyEnv, value) }

func TestServerSignInRouteListIsTheAPIs(t *testing.T) {
	// apps/api/src/lib/serverSignInKey.ts SERVER_SIGNIN_ROUTES, relative to
	// /projects/:projectId/auth/.
	want := []string{
		"POST login",
		"POST signup",
		"POST refresh",
		"POST logout",
		"POST magic/send",
		"POST magic/token",
		"POST forgot-password",
		"POST reset-password",
		"POST oauth/:provider/start",
		"POST oauth/token",
		"POST mfa/verify",
	}
	if strings.Join(serverSignInRoutes, "\n") != strings.Join(want, "\n") {
		t.Fatalf("serverSignInRoutes = %q, want %q", serverSignInRoutes, want)
	}
	for _, tc := range []struct {
		method, path string
		want         bool
	}{
		{"POST", "/projects/proj_1/auth/login", true},
		{"post", "/projects/proj_1/auth/login", true},
		{"POST", "/projects/proj_1/auth/oauth/github/start", true},
		{"POST", "/projects/proj_1/auth/magic/token", true},
		{"GET", "/projects/proj_1/auth/login", false},
		{"POST", "/projects/proj_1/auth/me", false},
		{"POST", "/projects/proj_1/auth/magic/consume", false},
		{"GET", "/projects/proj_1/auth/magic/continue", false},
		{"POST", "/projects/proj_1/auth/mfa/enroll-start", false},
		{"POST", "/projects/proj_1/auth/oauth/a/b/start", false},
		{"POST", "/projects/proj_1/auth/oauth//start", false},
		{"POST", "/projects/proj_1/auth/login/", false},
		{"POST", "/projects/other/auth/login", false},
		{"POST", "/auth/login", false},
		{"POST", "/projects/proj_1/auth/../auth/login", false},
	} {
		if got := isServerSignInRoute(tc.method, tc.path, testProject); got != tc.want {
			t.Errorf("isServerSignInRoute(%s %s) = %v, want %v", tc.method, tc.path, got, tc.want)
		}
	}
}

func TestMalformedServerSignInKeyIsRefusedAtConstruction(t *testing.T) {
	bad := []string{
		"vk_sgn_" + strings.Repeat("a", 47),
		"vk_sgn_" + strings.Repeat("a", 49),
		"vk_sgn_" + strings.Repeat("A", 48),
		"vk_sgn_" + strings.Repeat("g", 48),
		" " + testSignInKey,
		testSignInKey + "\n",
		"vk_pub_" + strings.Repeat("a", 48),
		"vk_srv_" + strings.Repeat("a", 48),
		"sgn_" + strings.Repeat("a", 48),
	}
	const want = "vaif: the server sign-in key (WithServerSignInKey or VAIF_SERVER_SIGNIN_KEY) must be vk_sgn_ followed by 48 lowercase hex characters, as shown under API keys"
	for _, key := range bad {
		for _, via := range []string{"option", "environment"} {
			var opts []Option
			if via == "option" {
				setKeyEnv(t, "")
				opts = append(opts, WithServerSignInKey(key))
			} else {
				setKeyEnv(t, key)
			}
			_, _, err := newRecordingClient(t, signInAnswers, opts...)
			var e *Error
			if !errors.As(err, &e) || e.Code != "INVALID_SERVER_SIGNIN_KEY" || !errors.Is(err, ErrInvalidArg) {
				t.Fatalf("%s %q: got %v, want INVALID_SERVER_SIGNIN_KEY", via, key, err)
			}
			if err.Error() != want {
				t.Fatalf("%s: message %q, want %q", via, err.Error(), want)
			}
			if strings.Contains(err.Error(), strings.TrimSpace(key)) {
				t.Fatalf("%s: the error prints the key", via)
			}
		}
	}
}

func TestServerSignInKeyIsNotAProjectAPIKey(t *testing.T) {
	setKeyEnv(t, "")
	_, err := NewClient(testProject, testSignInKey)
	var e *Error
	if !errors.As(err, &e) || e.Code != "SERVER_SIGNIN_KEY_AS_API_KEY" || !errors.Is(err, ErrInvalidArg) {
		t.Fatalf("got %v, want SERVER_SIGNIN_KEY_AS_API_KEY", err)
	}
	if strings.Contains(err.Error(), testSignInKey) {
		t.Fatal("the error prints the key")
	}
}

func TestPlatformClientRefusesAServerSignInKey(t *testing.T) {
	setKeyEnv(t, "")
	_, err := NewPlatformClient(WithServerSignInKey(testSignInKey))
	if !errors.Is(err, ErrInvalidArg) {
		t.Fatalf("got %v, want ErrInvalidArg", err)
	}
	// A key in the environment belongs to the app's project client; the
	// platform client ignores it and sends no key at all.
	setKeyEnv(t, testSignInKey)
	if _, err := NewPlatformClient(); err != nil {
		t.Fatalf("platform client with the key in the environment: %v", err)
	}
}

// Every one of the 11 routes, called through the SDK, carries the server
// sign-in key and the end user's address, and no other key header and no
// Origin; every other request carries the project key and no address.
func TestServerSignInKeyOnlyOnTheElevenSignInRoutes(t *testing.T) {
	setKeyEnv(t, testSignInKey)
	c, rc, err := newRecordingClient(t, signInAnswers,
		WithHeader("Origin", testAppOrigin),
		WithHeader("X-Api-Key", "vk_pub_other"),
		WithHeader("apikey", "vk_pub_other"),
		WithHeader("X-Vaif-End-User-Ip", "8.8.8.8"),
	)
	if err != nil {
		t.Fatal(err)
	}
	ctx := ContextWithEndUserIP(context.Background(), testPublicIP)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err = c.Auth.SignIn(ctx, "a@b.test", "pw")
	must(err)
	_, err = c.Auth.SignUp(ctx, "a@b.test", "pw", nil)
	must(err)
	_, err = c.Auth.RefreshSession(ctx)
	must(err)
	must(c.Auth.SignOut(ctx))
	flow, err := c.Auth.SendMagicLink(ctx, "a@b.test", MagicLinkSendOptions{RedirectURL: testCallback})
	must(err)
	_, err = c.Auth.ExchangeMagicLink(ctx, MagicLinkExchange{Code: strings.Repeat("c", 43), FlowID: flow.FlowID, CodeVerifier: flow.CodeVerifier})
	must(err)
	must(c.Auth.RequestPasswordReset(ctx, "a@b.test"))
	must(c.Auth.ResetPassword(ctx, "reset-token", "new pw"))
	oauth, err := c.Auth.GetOAuthSignInURL(ctx, OAuthOptions{Provider: "google", RedirectURL: testCallback})
	must(err)
	_, err = c.Auth.ExchangeOAuthCode(ctx, "oauth-code", oauth.CodeVerifier)
	must(err)
	_, err = c.Auth.VerifyMFA(ctx, "challenge", "123456")
	must(err)
	// The generated layer goes through the same transport.
	_, err = c.Operations.PostProjectsByProjectIdAuthLogin(ctx, OperationOptions{Path: map[string]string{"projectId": testProject}, Body: map[string]string{"email": "a@b.test", "password": "pw"}})
	must(err)
	signInCount := len(rc.requests())

	// Requests that are not sign-in routes.
	_, err = c.Auth.GetUser(ctx)
	must(err)
	_, err = c.Auth.EnrollMFA(ctx)
	must(err)
	_, err = c.From("todos").List(ctx)
	must(err)
	_, err = c.Operations.PostProjectsByProjectIdAuthLogin(ctx, OperationOptions{Path: map[string]string{"projectId": "other_project"}, Body: map[string]string{"email": "a@b.test", "password": "pw"}})
	must(err)

	sent := rc.requests()
	wantPaths := []string{
		"POST /projects/proj_1/auth/login",
		"POST /projects/proj_1/auth/signup",
		"POST /projects/proj_1/auth/refresh",
		"POST /projects/proj_1/auth/logout",
		"POST /projects/proj_1/auth/magic/send",
		"POST /projects/proj_1/auth/magic/token",
		"POST /projects/proj_1/auth/forgot-password",
		"POST /projects/proj_1/auth/reset-password",
		"POST /projects/proj_1/auth/oauth/google/start",
		"POST /projects/proj_1/auth/oauth/token",
		"POST /projects/proj_1/auth/mfa/verify",
		"POST /projects/proj_1/auth/login",
		"GET /projects/proj_1/auth/me",
		"POST /projects/proj_1/auth/mfa/enroll-start",
		"GET /v1/data/proj_1/todos",
		"POST /projects/other_project/auth/login",
	}
	if len(sent) != len(wantPaths) || signInCount != 12 {
		t.Fatalf("sent %d requests (%d sign-in), want %d (12 sign-in)", len(sent), signInCount, len(wantPaths))
	}
	for i, r := range sent {
		if got := r.Method + " " + r.Path; got != wantPaths[i] {
			t.Fatalf("request %d is %s, want %s", i, got, wantPaths[i])
		}
		if i < signInCount {
			if got := r.Header.Values("X-Vaif-Key"); len(got) != 1 || got[0] != testSignInKey {
				t.Errorf("%s: x-vaif-key is not the server sign-in key", wantPaths[i])
			}
			if got := r.Header.Values("X-Vaif-End-User-Ip"); len(got) != 1 || got[0] != testPublicIP {
				t.Errorf("%s: X-VAIF-End-User-IP = %q, want [%s]", wantPaths[i], got, testPublicIP)
			}
			for _, h := range []string{"X-Api-Key", "Apikey", "Origin"} {
				if v := r.Header.Values(h); len(v) != 0 {
					t.Errorf("%s: sent %s alongside the server sign-in key", wantPaths[i], h)
				}
			}
			continue
		}
		if got := r.Header.Get("X-Vaif-Key"); got != testPubKey {
			t.Errorf("%s: x-vaif-key = %q, want the project key", wantPaths[i], got)
		}
		if v := r.Header.Values("X-Vaif-End-User-Ip"); len(v) != 0 {
			t.Errorf("%s: sent X-VAIF-End-User-IP %q off the sign-in routes", wantPaths[i], v)
		}
		for _, h := range r.Header {
			for _, v := range h {
				if strings.Contains(v, testSignInKey) {
					t.Errorf("%s: carries the server sign-in key", wantPaths[i])
				}
			}
		}
	}
}

func TestServerSignInKeyNeedsAPublicEndUserIP(t *testing.T) {
	setKeyEnv(t, testSignInKey)
	c, rc, err := newRecordingClient(t, signInAnswers)
	if err != nil {
		t.Fatal(err)
	}
	// No address, or one that is not public: the sign-in goes out with the
	// project key, as without a server sign-in key.
	for _, ip := range []string{"", "10.0.0.8", "127.0.0.1", "not-an-ip"} {
		ctx := context.Background()
		if ip != "" {
			ctx = ContextWithEndUserIP(ctx, ip)
		}
		if _, err := c.Auth.SignIn(ctx, "a@b.test", "pw"); err != nil {
			t.Fatal(err)
		}
	}
	sent := rc.requests()
	if len(sent) != 4 {
		t.Fatalf("sent %d requests, want 4", len(sent))
	}
	for _, r := range sent {
		if r.Header.Get("X-Vaif-Key") != testPubKey || len(r.Header.Values("X-Vaif-End-User-Ip")) != 0 {
			t.Fatalf("sign-in without a public address sent key %q and address %q", r.Header.Get("X-Vaif-Key"), r.Header.Values("X-Vaif-End-User-Ip"))
		}
	}
	// The same client with a public address sends the key.
	if _, err := c.Auth.SignIn(ContextWithEndUserIP(context.Background(), testPublicIP), "a@b.test", "pw"); err != nil {
		t.Fatal(err)
	}
	last := rc.requests()[4]
	if last.Header.Get("X-Vaif-Key") != testSignInKey || last.Header.Get("X-Vaif-End-User-Ip") != testPublicIP {
		t.Fatal("a sign-in with a public address did not carry the key and the address")
	}
}

func TestEndUserIPRules(t *testing.T) {
	public := []string{
		"93.184.216.34",
		"8.8.8.8",
		"::ffff:93.184.216.34",
		"2606:4700:4700::1111",
		"2a00:1450:4001:80e::200e",
	}
	notPublic := []string{
		"10.0.0.1", "172.16.0.1", "172.31.255.255", "192.168.1.5", "127.0.0.1", "169.254.169.254",
		"0.0.0.0", "100.64.0.1", "192.0.0.8", "192.0.2.1", "198.51.100.7", "203.0.113.9",
		"224.0.0.1", "239.1.2.3", "240.0.0.1", "255.255.255.255",
		"::1", "::", "fe80::1", "fd12:3456::1", "fc00::1", "ff02::1",
		"::ffff:10.0.0.1", "::ffff:5db8:d822", "64:ff9b::5db8:d822", "2002:5db8:d822::1", "2001:0:4136:e378::1", "2001:db8::1",
	}
	notALiteral := []string{
		"", " 93.184.216.34", "93.184.216.34 ", "93.184.216.034", "93.184.216", "93.184.216.34:443",
		"[2606:4700:4700::1111]", "fe80::1%en0", "93.184.216.34, 8.8.8.8", "example.com", strings.Repeat("1", 46),
	}
	for _, ip := range public {
		if usableEndUserIP(ip, false) != ip {
			t.Errorf("%q should be usable", ip)
		}
	}
	for _, ip := range notPublic {
		if got := usableEndUserIP(ip, false); got != "" {
			t.Errorf("%q is not public but was usable in production", ip)
		}
		if got := usableEndUserIP(ip, true); got != ip {
			t.Errorf("%q should be usable in local development, got %q", ip, got)
		}
	}
	for _, ip := range notALiteral {
		if usableEndUserIP(ip, false) != "" || usableEndUserIP(ip, true) != "" {
			t.Errorf("%q is not one address literal but was usable", ip)
		}
	}
}

func TestMagicLinkRefusesAPrivateEndUserIPBeforeAnyRequest(t *testing.T) {
	setKeyEnv(t, testSignInKey)
	c, rc, err := newRecordingClient(t, signInAnswers)
	if err != nil {
		t.Fatal(err)
	}
	const want = "vaif: magic links from a server need the end user's public IP address: pass MagicLinkSendOptions.EndUserIP (or ContextWithEndUserIP), read from your platform's trusted client-address header; a private, loopback or link-local address means it read an internal proxy or load balancer"
	for _, ip := range []string{"", "10.0.0.1", "192.168.0.10", "127.0.0.1", "::1", "fd00::1", "fe80::1", "169.254.0.1", "100.64.1.1", "1.2.3.4:80"} {
		_, sendErr := c.Auth.SendMagicLink(context.Background(), "a@b.test", MagicLinkSendOptions{RedirectURL: testCallback, EndUserIP: ip})
		_, exErr := c.Auth.ExchangeMagicLink(ContextWithEndUserIP(context.Background(), ip), MagicLinkExchange{Code: strings.Repeat("c", 43), CodeVerifier: strings.Repeat("v", 43)})
		for _, err := range []error{sendErr, exErr} {
			var e *Error
			if !errors.As(err, &e) || e.Code != "END_USER_IP_REQUIRED" || !errors.Is(err, ErrInvalidArg) || err.Error() != want {
				t.Fatalf("address %q: got %v, want END_USER_IP_REQUIRED", ip, err)
			}
		}
	}
	if n := len(rc.requests()); n != 0 {
		t.Fatalf("sent %d requests, want none", n)
	}
}

func TestMagicLinkInProductionNeedsTheServerSignInKey(t *testing.T) {
	setKeyEnv(t, "")
	c, rc, err := newRecordingClient(t, signInAnswers)
	if err != nil {
		t.Fatal(err)
	}
	ctx := ContextWithEndUserIP(context.Background(), testPublicIP)
	_, sendErr := c.Auth.SendMagicLink(ctx, "a@b.test", MagicLinkSendOptions{RedirectURL: testCallback})
	_, exErr := c.Auth.ExchangeMagicLink(ctx, MagicLinkExchange{Code: strings.Repeat("c", 43), CodeVerifier: strings.Repeat("v", 43)})
	const want = "vaif: magic links from a server need the project's server sign-in key in VAIF_SERVER_SIGNIN_KEY or WithServerSignInKey (create one under API keys)"
	for _, err := range []error{sendErr, exErr} {
		var e *Error
		if !errors.As(err, &e) || e.Code != "SERVER_SIGNIN_KEY_REQUIRED" || err.Error() != want {
			t.Fatalf("got %v, want SERVER_SIGNIN_KEY_REQUIRED", err)
		}
	}
	if n := len(rc.requests()); n != 0 {
		t.Fatalf("sent %d requests, want none", n)
	}
}

// With WithLocalDevelopment and an API on this machine, a magic link needs
// neither the key nor a public address, and a private address is sent as it
// is.
func TestMagicLinkAgainstALocalAPI(t *testing.T) {
	setKeyEnv(t, testSignInKey)
	c, rc, err := newRecordingClient(t, signInAnswers, WithBaseURL("http://127.0.0.1:3999"), WithLocalDevelopment())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Auth.SendMagicLink(context.Background(), "a@b.test", MagicLinkSendOptions{RedirectURL: "http://localhost:5173/auth/callback", EndUserIP: "192.168.1.20"}); err != nil {
		t.Fatal(err)
	}
	r := rc.requests()[0]
	if r.Header.Get("X-Vaif-Key") != testSignInKey || r.Header.Get("X-Vaif-End-User-Ip") != "192.168.1.20" {
		t.Fatalf("local send: key %t, address %q", r.Header.Get("X-Vaif-Key") == testSignInKey, r.Header.Get("X-Vaif-End-User-Ip"))
	}

	setKeyEnv(t, "")
	c2, rc2, err := newRecordingClient(t, signInAnswers, WithBaseURL("http://localhost:3999"), WithLocalDevelopment())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c2.Auth.SendMagicLink(context.Background(), "a@b.test", MagicLinkSendOptions{RedirectURL: "http://localhost:5173/auth/callback"}); err != nil {
		t.Fatal(err)
	}
	r = rc2.requests()[0]
	if r.Header.Get("X-Vaif-Key") != testPubKey || len(r.Header.Values("X-Vaif-End-User-Ip")) != 0 {
		t.Fatalf("local send without a key: key %q, address %q", r.Header.Get("X-Vaif-Key"), r.Header.Values("X-Vaif-End-User-Ip"))
	}
}

// A base URL on localhost is not development by itself: a production server
// can reach the hosted API through a local sidecar or egress proxy. Without
// WithLocalDevelopment, the magic-link calls keep their production checks and
// a private end-user address is never sent.
func TestALocalBaseURLAloneKeepsTheProductionChecks(t *testing.T) {
	const sidecar = "http://localhost:15001"
	setKeyEnv(t, "")
	c, rc, err := newRecordingClient(t, signInAnswers, WithBaseURL(sidecar))
	if err != nil {
		t.Fatal(err)
	}
	ctx := ContextWithEndUserIP(context.Background(), testPublicIP)
	_, sendErr := c.Auth.SendMagicLink(ctx, "a@b.test", MagicLinkSendOptions{RedirectURL: testCallback})
	_, exErr := c.Auth.ExchangeMagicLink(ctx, MagicLinkExchange{Code: strings.Repeat("c", 43), CodeVerifier: strings.Repeat("v", 43)})
	for _, err := range []error{sendErr, exErr} {
		var e *Error
		if !errors.As(err, &e) || e.Code != "SERVER_SIGNIN_KEY_REQUIRED" {
			t.Fatalf("no key through %s: got %v, want SERVER_SIGNIN_KEY_REQUIRED", sidecar, err)
		}
	}
	if n := len(rc.requests()); n != 0 {
		t.Fatalf("sent %d requests without a key, want none", n)
	}

	setKeyEnv(t, testSignInKey)
	c, rc, err = newRecordingClient(t, signInAnswers, WithBaseURL(sidecar))
	if err != nil {
		t.Fatal(err)
	}
	private := ContextWithEndUserIP(context.Background(), "10.0.0.5")
	_, sendErr = c.Auth.SendMagicLink(private, "a@b.test", MagicLinkSendOptions{RedirectURL: testCallback})
	_, exErr = c.Auth.ExchangeMagicLink(private, MagicLinkExchange{Code: strings.Repeat("c", 43), CodeVerifier: strings.Repeat("v", 43)})
	for _, err := range []error{sendErr, exErr} {
		var e *Error
		if !errors.As(err, &e) || e.Code != "END_USER_IP_REQUIRED" {
			t.Fatalf("private address through %s: got %v, want END_USER_IP_REQUIRED", sidecar, err)
		}
	}
	if n := len(rc.requests()); n != 0 {
		t.Fatalf("sent %d magic-link requests for a private address, want none", n)
	}
	if _, err := c.Auth.SignIn(private, "a@b.test", "pw"); err != nil {
		t.Fatal(err)
	}
	r := rc.requests()[0]
	if r.Path != "/projects/proj_1/auth/login" || r.Header.Get("X-Vaif-Key") != testPubKey || len(r.Header.Values("X-Vaif-End-User-Ip")) != 0 {
		t.Fatalf("sign-in with a private address through %s: path %q, key %q, address %q", sidecar, r.Path, r.Header.Get("X-Vaif-Key"), r.Header.Values("X-Vaif-End-User-Ip"))
	}
}

// WithLocalDevelopment relaxes nothing when the API is not on this machine.
func TestLocalDevelopmentHasNoEffectOnARemoteAPI(t *testing.T) {
	setKeyEnv(t, "")
	c, rc, err := newRecordingClient(t, signInAnswers, WithLocalDevelopment())
	if err != nil {
		t.Fatal(err)
	}
	_, sendErr := c.Auth.SendMagicLink(ContextWithEndUserIP(context.Background(), testPublicIP), "a@b.test", MagicLinkSendOptions{RedirectURL: testCallback})
	var e *Error
	if !errors.As(sendErr, &e) || e.Code != "SERVER_SIGNIN_KEY_REQUIRED" {
		t.Fatalf("got %v, want SERVER_SIGNIN_KEY_REQUIRED", sendErr)
	}

	setKeyEnv(t, testSignInKey)
	c, rc, err = newRecordingClient(t, signInAnswers, WithLocalDevelopment())
	if err != nil {
		t.Fatal(err)
	}
	_, sendErr = c.Auth.SendMagicLink(context.Background(), "a@b.test", MagicLinkSendOptions{RedirectURL: testCallback, EndUserIP: "192.168.1.20"})
	if !errors.As(sendErr, &e) || e.Code != "END_USER_IP_REQUIRED" {
		t.Fatalf("got %v, want END_USER_IP_REQUIRED", sendErr)
	}
	if n := len(rc.requests()); n != 0 {
		t.Fatalf("sent %d requests, want none", n)
	}
}

func TestServerSignInRateLimitsCarryRetryAfter(t *testing.T) {
	setKeyEnv(t, testSignInKey)
	for _, tc := range []struct{ body, code string }{
		{`{"error":"TooManyRequests","code":"SERVER_SIGNIN_KEY_RATE_LIMITED","message":"This server sign-in key made too many requests this minute."}`, "SERVER_SIGNIN_KEY_RATE_LIMITED"},
		{`{"error":"RATE_LIMITED","message":"Too many requests. Try again later."}`, "RATE_LIMITED"},
	} {
		// The default retry policy: a 429 on a sign-in POST is reported, not
		// retried, so the caller decides when to try again.
		c, rc, err := newRecordingClient(t, func(*http.Request) *http.Response {
			return answer(429, tc.body, "Retry-After", "7")
		}, WithRetryPolicy(DefaultRetryPolicy()))
		if err != nil {
			t.Fatal(err)
		}
		ctx := ContextWithEndUserIP(context.Background(), testPublicIP)
		_, sendErr := c.Auth.SendMagicLink(ctx, "a@b.test", MagicLinkSendOptions{RedirectURL: testCallback})
		_, exErr := c.Auth.ExchangeMagicLink(ctx, MagicLinkExchange{Code: strings.Repeat("c", 43), CodeVerifier: strings.Repeat("v", 43)})
		for _, err := range []error{sendErr, exErr} {
			var e *Error
			if !errors.As(err, &e) || !errors.Is(err, ErrRateLimited) || e.Code != tc.code || e.Status != 429 || e.RetryAfter != 7*time.Second {
				t.Fatalf("got %v (%+v), want %s with RetryAfter 7s", err, e, tc.code)
			}
			if !IsRetryableMagicLinkError(err) {
				t.Fatalf("%s: the flow must be kept for another try", tc.code)
			}
		}
		if n := len(rc.requests()); n != 2 {
			t.Fatalf("%s: sent %d requests, want 2 (no automatic retry)", tc.code, n)
		}
	}
}

// A refusal of the key (revoked, rotated or mistyped, or another project's)
// says nothing about the user's session: a refresh refused that way keeps it.
func TestRefreshRefusedForTheKeyKeepsTheSession(t *testing.T) {
	setKeyEnv(t, testSignInKey)
	for _, tc := range []struct {
		status int
		body   string
		keep   bool
	}{
		{401, `{"error":"Unauthorized","code":"INVALID_API_KEY","message":"Invalid API key"}`, true},
		{403, `{"error":"Forbidden","code":"SERVER_SIGNIN_KEY_PROJECT_MISMATCH","message":"x"}`, true},
		{403, `{"error":"Forbidden","code":"SERVER_SIGNIN_KEY_ROUTE_NOT_ALLOWED","message":"x"}`, true},
		{401, `{"error":"INVALID_REFRESH_TOKEN","message":"Session expired"}`, false},
	} {
		c, _, err := newRecordingClient(t, func(*http.Request) *http.Response { return answer(tc.status, tc.body) })
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Auth.SetSession("at", "rt", time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Auth.RefreshSession(ContextWithEndUserIP(context.Background(), testPublicIP)); err == nil {
			t.Fatal("refresh succeeded")
		}
		if kept := c.Auth.Session() != nil; kept != tc.keep {
			t.Fatalf("%s: session kept = %v, want %v", tc.body, kept, tc.keep)
		}
	}
}

// The generated operations for the magic-link send and exchange keep the
// production checks of SendMagicLink and ExchangeMagicLink (protocol section
// 12): without the server sign-in key or a public end-user address, a send
// would go out under the server's single address and share its 3 sends per
// 10 minutes with every person signing in to the app.
func TestGeneratedMagicLinkOperationsKeepTheProductionChecks(t *testing.T) {
	sendBody := map[string]any{
		"email":               "a@b.test",
		"redirectUrl":         testCallback,
		"codeChallenge":       strings.Repeat("H", 43),
		"codeChallengeMethod": "S256",
		"flowId":              strings.Repeat("f", 22),
	}
	tokenBody := map[string]any{"code": strings.Repeat("C", 43), "codeVerifier": strings.Repeat("v", 43)}
	send := func(c *Client, ctx context.Context, project string, body any) error {
		_, err := c.Operations.PostProjectsByProjectIdAuthMagicSend(ctx, OperationOptions{Path: map[string]string{"projectId": project}, Body: body})
		return err
	}
	token := func(c *Client, ctx context.Context, project string, body any) error {
		_, err := c.Operations.PostProjectsByProjectIdAuthMagicToken(ctx, OperationOptions{Path: map[string]string{"projectId": project}, Body: body})
		return err
	}
	refused := func(what string, err error, code string) {
		t.Helper()
		var e *Error
		if !errors.As(err, &e) || e.Code != code || !errors.Is(err, ErrInvalidArg) {
			t.Errorf("%s: got %v, want %s", what, err, code)
		}
	}
	public := ContextWithEndUserIP(context.Background(), testPublicIP)

	// No server sign-in key.
	setKeyEnv(t, "")
	c, rc, err := newRecordingClient(t, signInAnswers)
	if err != nil {
		t.Fatal(err)
	}
	refused("send without the key", send(c, public, testProject, sendBody), "SERVER_SIGNIN_KEY_REQUIRED")
	refused("exchange without the key", token(c, public, testProject, tokenBody), "SERVER_SIGNIN_KEY_REQUIRED")
	if n := len(rc.requests()); n != 0 {
		t.Fatalf("sent %d requests without the key, want none", n)
	}

	setKeyEnv(t, testSignInKey)
	c, rc, err = newRecordingClient(t, signInAnswers)
	if err != nil {
		t.Fatal(err)
	}
	// No usable end-user address.
	for _, ip := range []string{"", "10.0.0.5", "127.0.0.1", "not-an-ip"} {
		ctx := context.Background()
		if ip != "" {
			ctx = ContextWithEndUserIP(ctx, ip)
		}
		refused("send with address "+ip, send(c, ctx, testProject, sendBody), "END_USER_IP_REQUIRED")
		refused("exchange with address "+ip, token(c, ctx, testProject, tokenBody), "END_USER_IP_REQUIRED")
	}
	// Another project's route: the client's key is not sent there.
	refused("send for another project", send(c, public, "other_project", sendBody), "SERVER_SIGNIN_KEY_REQUIRED")
	refused("exchange for another project", token(c, public, "other_project", tokenBody), "SERVER_SIGNIN_KEY_REQUIRED")
	// A send's redirectUrl passes the checks SendMagicLink applies.
	for _, redirect := range []any{nil, "", 7, "http://app.example.test/auth/callback", testCallback + "#x", testCallback + "?vaif_flow=x", "https://user@app.example.test/auth/callback", "/auth/callback"} {
		body := map[string]any{}
		for k, v := range sendBody {
			body[k] = v
		}
		if redirect == nil {
			delete(body, "redirectUrl")
		} else {
			body["redirectUrl"] = redirect
		}
		var e *Error
		if err := send(c, public, testProject, body); !errors.As(err, &e) || e.Code != "INVALID_REDIRECT_URL" {
			t.Errorf("send with redirectUrl %v: got %v, want INVALID_REDIRECT_URL", redirect, err)
		}
	}
	if n := len(rc.requests()); n != 0 {
		t.Fatalf("sent %d refused requests, want none", n)
	}

	// With the key and a public address, both go out with them, and no
	// Origin. A struct body is read as the API reads it.
	type sendRequest struct {
		Email               string `json:"email"`
		RedirectURL         string `json:"redirectUrl"`
		CodeChallenge       string `json:"codeChallenge"`
		CodeChallengeMethod string `json:"codeChallengeMethod"`
		FlowID              string `json:"flowId"`
	}
	if err := send(c, public, testProject, sendBody); err != nil {
		t.Fatal(err)
	}
	if err := send(c, public, testProject, sendRequest{"a@b.test", testCallback, strings.Repeat("H", 43), "S256", strings.Repeat("f", 22)}); err != nil {
		t.Fatal(err)
	}
	if err := token(c, public, testProject, tokenBody); err != nil {
		t.Fatal(err)
	}
	sent := rc.requests()
	wantPaths := []string{"POST /projects/proj_1/auth/magic/send", "POST /projects/proj_1/auth/magic/send", "POST /projects/proj_1/auth/magic/token"}
	if len(sent) != len(wantPaths) {
		t.Fatalf("sent %d requests, want %d", len(sent), len(wantPaths))
	}
	for i, r := range sent {
		if got := r.Method + " " + r.Path; got != wantPaths[i] {
			t.Errorf("request %d is %s, want %s", i, got, wantPaths[i])
		}
		if got := r.Header.Values("X-Vaif-Key"); len(got) != 1 || got[0] != testSignInKey {
			t.Errorf("%s: x-vaif-key is not the server sign-in key", wantPaths[i])
		}
		if got := r.Header.Values("X-Vaif-End-User-Ip"); len(got) != 1 || got[0] != testPublicIP {
			t.Errorf("%s: X-VAIF-End-User-IP = %q, want [%s]", wantPaths[i], got, testPublicIP)
		}
		if got := r.Header.Values("Origin"); len(got) != 0 {
			t.Errorf("%s: sent Origin %q with the server sign-in key", wantPaths[i], got)
		}
	}

	// Local development against an API on this machine needs neither.
	setKeyEnv(t, "")
	c, rc, err = newRecordingClient(t, signInAnswers, WithBaseURL("http://127.0.0.1:3999"), WithLocalDevelopment())
	if err != nil {
		t.Fatal(err)
	}
	local := map[string]any{}
	for k, v := range sendBody {
		local[k] = v
	}
	local["redirectUrl"] = "http://localhost:5173/auth/callback"
	if err := send(c, context.Background(), testProject, local); err != nil {
		t.Fatalf("local send: %v", err)
	}
	if err := token(c, context.Background(), testProject, tokenBody); err != nil {
		t.Fatalf("local exchange: %v", err)
	}
	if n := len(rc.requests()); n != 2 {
		t.Fatalf("local development sent %d requests, want 2", n)
	}
}
