package vaif

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"testing"
)

func bodyKeys(t *testing.T, body string) (map[string]any, string) {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatalf("body %q is not a JSON object: %v", body, err)
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return m, strings.Join(keys, ",")
}

func magicClient(t *testing.T, respond func(*http.Request) *http.Response) (*Client, *recordingClient) {
	t.Helper()
	setKeyEnv(t, testSignInKey)
	c, rc, err := newRecordingClient(t, respond)
	if err != nil {
		t.Fatal(err)
	}
	return c, rc
}

func TestSendMagicLinkSendsOnlyTheS256Challenge(t *testing.T) {
	c, rc := magicClient(t, signInAnswers)
	flow, err := c.Auth.SendMagicLink(context.Background(), "ada@example.test", MagicLinkSendOptions{RedirectURL: testCallback, EndUserIP: testPublicIP6})
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^[A-Za-z0-9_-]{22}$`).MatchString(flow.FlowID) {
		t.Fatalf("flow id %q is not 22 base64url characters", flow.FlowID)
	}
	if !regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`).MatchString(flow.CodeVerifier) {
		t.Fatalf("verifier is not 43 base64url characters")
	}
	if flow.ExpiresIn != 900 {
		t.Fatalf("ExpiresIn = %d, want 900", flow.ExpiresIn)
	}
	sent := rc.requests()
	if len(sent) != 1 || sent[0].Method != "POST" || sent[0].Path != "/projects/proj_1/auth/magic/send" {
		t.Fatalf("sent %+v, want one POST /projects/proj_1/auth/magic/send", sent)
	}
	r := sent[0]
	body, keys := bodyKeys(t, r.Body)
	if keys != "codeChallenge,codeChallengeMethod,email,flowId,redirectUrl" {
		t.Fatalf("send body keys = %s", keys)
	}
	digest := sha256.Sum256([]byte(flow.CodeVerifier))
	if body["codeChallenge"] != base64.RawURLEncoding.EncodeToString(digest[:]) {
		t.Fatalf("codeChallenge is not base64url(SHA-256(verifier))")
	}
	if body["codeChallengeMethod"] != "S256" || body["email"] != "ada@example.test" || body["redirectUrl"] != testCallback || body["flowId"] != flow.FlowID {
		t.Fatalf("send body = %v", body)
	}
	if strings.Contains(r.Body, flow.CodeVerifier) || strings.Contains(r.Query, flow.CodeVerifier) {
		t.Fatal("the verifier left the server")
	}
	for name, values := range r.Header {
		for _, v := range values {
			if strings.Contains(v, flow.CodeVerifier) {
				t.Fatalf("header %s carries the verifier", name)
			}
		}
	}
	if r.Header.Get("X-Vaif-End-User-Ip") != testPublicIP6 {
		t.Fatalf("X-VAIF-End-User-IP = %q, want %s", r.Header.Get("X-Vaif-End-User-Ip"), testPublicIP6)
	}

	// Two sends make two different flows.
	again, err := c.Auth.SendMagicLink(context.Background(), "ada@example.test", MagicLinkSendOptions{RedirectURL: testCallback, EndUserIP: testPublicIP})
	if err != nil {
		t.Fatal(err)
	}
	if again.FlowID == flow.FlowID || again.CodeVerifier == flow.CodeVerifier {
		t.Fatal("two sends shared a flow")
	}
}

func TestSendMagicLinkRefusesABadRedirectBeforeAnyRequest(t *testing.T) {
	c, rc := magicClient(t, signInAnswers)
	ctx := ContextWithEndUserIP(context.Background(), testPublicIP)
	for _, redirect := range []string{
		"",
		"/auth/callback",
		"app.example.test/auth/callback",
		"ftp://app.example.test/auth/callback",
		"myapp://auth/callback",
		"http://app.example.test/auth/callback",
		"https://user:pw@app.example.test/auth/callback",
		"https://app.example.test/auth/callback?vaif_flow=x",
		"https://app.example.test/auth/callback?VAIF_MAGIC_CODE=x",
		"https://app.example.test/auth/callback#vaif_magic_code=x",
		"https://app.example.test/" + strings.Repeat("a", 2048),
	} {
		_, err := c.Auth.SendMagicLink(ctx, "a@b.test", MagicLinkSendOptions{RedirectURL: redirect})
		var e *Error
		if !errors.As(err, &e) || e.Code != "INVALID_REDIRECT_URL" || !errors.Is(err, ErrInvalidArg) {
			t.Fatalf("redirect %q: got %v, want INVALID_REDIRECT_URL", redirect, err)
		}
	}
	if _, err := c.Auth.SendMagicLink(ctx, "", MagicLinkSendOptions{RedirectURL: testCallback}); !errors.Is(err, ErrInvalidArg) {
		t.Fatalf("empty email: got %v", err)
	}
	if n := len(rc.requests()); n != 0 {
		t.Fatalf("sent %d requests, want none", n)
	}
}

func TestSendMagicLinkOnAPlatformClient(t *testing.T) {
	setKeyEnv(t, "")
	c, err := NewPlatformClient(WithHTTPClient(&http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		t.Fatalf("sent %s %s", r.Method, r.URL)
		return nil, nil
	})}))
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Auth.SendMagicLink(context.Background(), "a@b.test", MagicLinkSendOptions{RedirectURL: testCallback, EndUserIP: testPublicIP})
	var e *Error
	if !errors.As(err, &e) || e.Code != "PROJECT_ID_REQUIRED" {
		t.Fatalf("got %v, want PROJECT_ID_REQUIRED", err)
	}
}

func TestExchangeMagicLinkPostsTheCodeWithTheVerifier(t *testing.T) {
	c, rc := magicClient(t, func(*http.Request) *http.Response {
		return answer(200, `{"ok":true,"accessToken":"at-magic","expiresIn":900,"user":{"id":"u1","email":"ada@example.test"}}`,
			"Set-Cookie", "project_refresh_token=rt-magic; Path=/; HttpOnly; Secure")
	})
	var events []string
	c.Auth.OnSessionChange(func(event string, _ *Session) { events = append(events, event) })
	code := strings.Repeat("C", 43)
	verifier := strings.Repeat("v", 43)
	flowID := strings.Repeat("f", 22)
	res, err := c.Auth.ExchangeMagicLink(ContextWithEndUserIP(context.Background(), testPublicIP), MagicLinkExchange{Code: code, FlowID: flowID, CodeVerifier: verifier})
	if err != nil {
		t.Fatal(err)
	}
	if res.MFARequired || res.Session == nil || res.Session.AccessToken != "at-magic" || res.Session.RefreshToken != "rt-magic" || res.Session.User == nil || res.Session.User.ID != "u1" {
		t.Fatalf("result = %+v", res)
	}
	if s := c.Auth.Session(); s == nil || s.AccessToken != "at-magic" {
		t.Fatal("the client did not adopt the session")
	}
	if strings.Join(events, ",") != EventSignedIn {
		t.Fatalf("events = %v, want [SIGNED_IN]", events)
	}
	sent := rc.requests()
	if len(sent) != 1 || sent[0].Method != "POST" || sent[0].Path != "/projects/proj_1/auth/magic/token" {
		t.Fatalf("sent %+v, want one POST /projects/proj_1/auth/magic/token", sent)
	}
	body, keys := bodyKeys(t, sent[0].Body)
	// The API takes { code, codeVerifier } and refuses a flowId alongside a code.
	if keys != "code,codeVerifier" || body["code"] != code || body["codeVerifier"] != verifier {
		t.Fatalf("token body = %s", sent[0].Body)
	}
}

func TestExchangeMagicLinkWithTheEmailedFallbackCode(t *testing.T) {
	c, rc := magicClient(t, signInAnswers)
	verifier := strings.Repeat("v", 43)
	flowID := strings.Repeat("f", 22)
	if _, err := c.Auth.ExchangeMagicLink(ContextWithEndUserIP(context.Background(), testPublicIP), MagicLinkExchange{FallbackCode: " 123 456 ", FlowID: flowID, CodeVerifier: verifier}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Auth.ExchangeMagicLink(ContextWithEndUserIP(context.Background(), testPublicIP), MagicLinkExchange{FallbackCode: "123-456", FlowID: flowID, CodeVerifier: verifier}); err != nil {
		t.Fatal(err)
	}
	sent := rc.requests()
	if len(sent) != 2 {
		t.Fatalf("sent %d requests, want 2", len(sent))
	}
	for _, r := range sent {
		body, keys := bodyKeys(t, r.Body)
		if r.Path != "/projects/proj_1/auth/magic/token" || keys != "codeVerifier,flowId,otp" || body["otp"] != "123456" || body["flowId"] != flowID || body["codeVerifier"] != verifier {
			t.Fatalf("%s body = %s", r.Path, r.Body)
		}
	}
}

func TestExchangeMagicLinkMFA(t *testing.T) {
	c, _ := magicClient(t, func(*http.Request) *http.Response {
		return answer(200, `{"ok":true,"mfaRequired":true,"challengeToken":"challenge-1"}`)
	})
	res, err := c.Auth.ExchangeMagicLink(ContextWithEndUserIP(context.Background(), testPublicIP), MagicLinkExchange{Code: strings.Repeat("C", 43), CodeVerifier: strings.Repeat("v", 43)})
	if err != nil {
		t.Fatal(err)
	}
	if !res.MFARequired || res.ChallengeToken != "challenge-1" || res.Session != nil || c.Auth.Session() != nil {
		t.Fatalf("result = %+v", res)
	}
}

func TestExchangeMagicLinkRefusesBadInputBeforeAnyRequest(t *testing.T) {
	c, rc := magicClient(t, signInAnswers)
	ctx := ContextWithEndUserIP(context.Background(), testPublicIP)
	code := strings.Repeat("C", 43)
	verifier := strings.Repeat("v", 43)
	flowID := strings.Repeat("f", 22)
	for _, tc := range []struct {
		name string
		in   MagicLinkExchange
		code string
	}{
		{"no code", MagicLinkExchange{CodeVerifier: verifier}, "MAGIC_LINK_INVALID"},
		{"both codes", MagicLinkExchange{Code: code, FallbackCode: "123456", FlowID: flowID, CodeVerifier: verifier}, "MAGIC_LINK_INVALID"},
		{"short code", MagicLinkExchange{Code: code[:42], CodeVerifier: verifier}, "MAGIC_LINK_INVALID"},
		{"code with a bad character", MagicLinkExchange{Code: code[:42] + "=", CodeVerifier: verifier}, "MAGIC_LINK_INVALID"},
		{"bad flow id", MagicLinkExchange{Code: code, FlowID: "short", CodeVerifier: verifier}, "MAGIC_LINK_INVALID"},
		{"fallback without a flow", MagicLinkExchange{FallbackCode: "123456", CodeVerifier: verifier}, "MAGIC_LINK_INVALID"},
		{"fallback of 5 digits", MagicLinkExchange{FallbackCode: "12345", FlowID: flowID, CodeVerifier: verifier}, "MAGIC_LINK_INVALID"},
		{"fallback with letters", MagicLinkExchange{FallbackCode: "12345a", FlowID: flowID, CodeVerifier: verifier}, "MAGIC_LINK_INVALID"},
		{"no verifier", MagicLinkExchange{Code: code, FlowID: flowID}, "MAGIC_LINK_OTHER_DEVICE"},
		{"malformed verifier", MagicLinkExchange{Code: code, CodeVerifier: "short"}, "MAGIC_LINK_OTHER_DEVICE"},
	} {
		_, err := c.Auth.ExchangeMagicLink(ctx, tc.in)
		var e *Error
		if !errors.As(err, &e) || e.Code != tc.code || !errors.Is(err, ErrInvalidArg) {
			t.Fatalf("%s: got %v, want %s", tc.name, err, tc.code)
		}
		if tc.code == "MAGIC_LINK_OTHER_DEVICE" && e.Message != MagicLinkOtherDeviceTitle {
			t.Fatalf("%s: message %q", tc.name, e.Message)
		}
		if tc.code == "MAGIC_LINK_INVALID" && e.Message != "This sign-in link is incomplete. Ask for a new link." {
			t.Fatalf("%s: message %q", tc.name, e.Message)
		}
	}
	if n := len(rc.requests()); n != 0 {
		t.Fatalf("sent %d requests, want none", n)
	}
}

func TestMagicLinkOtherDeviceCopy(t *testing.T) {
	if MagicLinkOtherDeviceTitle != "Open this link on the device where you asked for it" {
		t.Fatal("title")
	}
	if MagicLinkOtherDeviceBody != "This sign-in link only works in the browser where you asked for it. Open the email there and select the link again, or ask for a new link in this browser. If you did not ask for a link, close this page: no one was signed in." {
		t.Fatal("body")
	}
	if MagicLinkOtherDeviceAction != "Ask for a new link" {
		t.Fatal("action")
	}
}

func TestIsRetryableMagicLinkError(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{&Error{Kind: ErrNetwork, Message: "x"}, true},
		{&Error{Kind: ErrTimeout, Message: "x"}, true},
		{&Error{Kind: ErrRateLimited, Status: 429}, true},
		{&Error{Kind: ErrServer, Status: 503}, true},
		{errors.New("other"), true},
		{&Error{Kind: ErrValidation, Status: 400, Code: "INVALID_GRANT"}, false},
		{&Error{Kind: ErrAuth, Status: 403, Code: "FORBIDDEN"}, false},
		{&Error{Kind: ErrRequest, Status: 423, Code: "ACCOUNT_LOCKED"}, false},
		{&Error{Kind: ErrAuth, Status: 401, Code: "UNAUTHORIZED"}, false},
		// The API's key gate refuses before the route runs: the code was not
		// spent, and a rotated or mistyped key must not waste the link.
		{&Error{Kind: ErrAuth, Status: 401, Code: "INVALID_API_KEY"}, true},
		{&Error{Kind: ErrAuth, Status: 403, Code: "SERVER_SIGNIN_KEY_PROJECT_MISMATCH"}, true},
		{&Error{Kind: ErrAuth, Status: 403, Code: "SERVER_SIGNIN_KEY_ROUTE_NOT_ALLOWED"}, true},
		{&Error{Kind: ErrAuth, Status: 403, Code: "SERVER_SIGNIN_KEY_IN_BROWSER"}, true},
		{&Error{Kind: ErrRateLimited, Status: 429, Code: "SERVER_SIGNIN_KEY_RATE_LIMITED"}, true},
		{&Error{Kind: ErrValidation, Status: 400, Code: "INVALID_END_USER_IP"}, true},
		// Refused before any request: the link's code was not spent.
		{&Error{Kind: ErrInvalidArg, Code: "MAGIC_LINK_INVALID"}, true},
		{&Error{Kind: ErrInvalidArg, Code: "END_USER_IP_REQUIRED"}, true},
		{&Error{Kind: ErrInvalidArg, Code: "SERVER_SIGNIN_KEY_REQUIRED"}, true},
		// A 2xx that could not be read: the code was spent.
		{&Error{Kind: ErrBadResponse, Status: 200}, false},
		{nil, false},
	} {
		if got := IsRetryableMagicLinkError(tc.err); got != tc.want {
			t.Errorf("IsRetryableMagicLinkError(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}

func TestBeginMagicLinkConfirm(t *testing.T) {
	c, rc := magicClient(t, signInAnswers)
	confirm, err := c.Auth.BeginMagicLinkConfirm()
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^[A-Za-z0-9_-]{22}$`).MatchString(confirm.FlowID) || !regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`).MatchString(confirm.CodeVerifier) {
		t.Fatalf("flow %q or verifier malformed", confirm.FlowID)
	}
	digest := sha256.Sum256([]byte(confirm.CodeVerifier))
	want := testAPIBase + "/projects/proj_1/auth/magic/continue?code_challenge=" + base64.RawURLEncoding.EncodeToString(digest[:]) + "&flow=" + confirm.FlowID
	if confirm.URL != want {
		t.Fatalf("URL = %s, want %s", confirm.URL, want)
	}
	if strings.Contains(confirm.URL, confirm.CodeVerifier) {
		t.Fatal("the continue URL carries the verifier")
	}
	if n := len(rc.requests()); n != 0 {
		t.Fatalf("sent %d requests, want none", n)
	}
}

func TestMagicLinkContinueURLIsTheAPIs(t *testing.T) {
	c, _ := magicClient(t, signInAnswers)
	confirm, err := c.Auth.BeginMagicLinkConfirm()
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(confirm.URL)
	if err != nil || u.Scheme != "https" || u.Host != "api.example.test" || u.Fragment != "" {
		t.Fatalf("continue URL %q", confirm.URL)
	}
	if keys := strings.Join(func() []string {
		var k []string
		for key := range u.Query() {
			k = append(k, key)
		}
		sort.Strings(k)
		return k
	}(), ","); keys != "code_challenge,flow" {
		t.Fatalf("continue URL query keys = %s", keys)
	}
}

// The API's server sign-in key gate (apps/api plugins/serverSignInKey.ts)
// answers before the route runs, with these bodies (lib/errorCodes.ts). The
// code is still unspent, so the flow is kept; an answer of the route itself
// spent it.
func TestMagicLinkKeyGateRefusalsKeepTheFlow(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		keep   bool
	}{
		{401, `{"error":"Unauthorized","code":"INVALID_API_KEY","message":"API key not recognized. Check the value in the dashboard."}`, true},
		{403, `{"error":"Forbidden","code":"SERVER_SIGNIN_KEY_PROJECT_MISMATCH","message":"This server sign-in key belongs to a different project."}`, true},
		{403, `{"error":"Forbidden","code":"SERVER_SIGNIN_KEY_ROUTE_NOT_ALLOWED","message":"This is a server sign-in key (vk_sgn_…)."}`, true},
		{403, `{"error":"Forbidden","code":"SERVER_SIGNIN_KEY_IN_BROWSER","message":"This is a server sign-in key (vk_sgn_…), and it only works from a server."}`, true},
		{400, `{"error":"BadRequest","code":"INVALID_END_USER_IP","message":"X-VAIF-End-User-IP must be one public IPv4 or IPv6 address: the address of the person signing in."}`, true},
		{400, `{"error":"INVALID_GRANT","message":"This sign-in link expired, was already used, or was opened in a different browser. Ask for a new link."}`, false},
		{403, `{"error":"FORBIDDEN","message":"Account is suspended"}`, false},
		{423, `{"error":"ACCOUNT_LOCKED","message":"Account is locked"}`, false},
	} {
		c, rc := magicClient(t, func(*http.Request) *http.Response { return answer(tc.status, tc.body) })
		_, err := c.Auth.ExchangeMagicLink(ContextWithEndUserIP(context.Background(), testPublicIP), MagicLinkExchange{Code: strings.Repeat("C", 43), CodeVerifier: strings.Repeat("v", 43)})
		if err == nil || len(rc.requests()) != 1 {
			t.Fatalf("%s: err %v after %d requests, want a refusal after one", tc.body, err, len(rc.requests()))
		}
		if got := IsRetryableMagicLinkError(err); got != tc.keep {
			t.Errorf("%d %s: IsRetryableMagicLinkError = %v, want %v", tc.status, tc.body, got, tc.keep)
		}
	}
}
