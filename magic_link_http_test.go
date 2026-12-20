package vaif

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func TestMagicLinkCallbackPage(t *testing.T) {
	page, err := NewMagicLinkCallbackPage("/auth/magic/exchange", "/sign-in")
	if err != nil {
		t.Fatal(err)
	}
	serve := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		page.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://app.example.test/auth/callback", nil))
		return w
	}
	w := serve()
	if w.Code != 200 {
		t.Fatalf("status %d", w.Code)
	}
	h := w.Header()
	for name, want := range map[string]string{
		"Content-Type":           "text/html; charset=utf-8",
		"Cache-Control":          "no-store",
		"Referrer-Policy":        "no-referrer",
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
	} {
		if got := h.Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	csp := h.Get("Content-Security-Policy")
	m := regexp.MustCompile(`^default-src 'none'; script-src 'nonce-([A-Za-z0-9_-]{22})'; style-src 'nonce-([A-Za-z0-9_-]{22})'; connect-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'$`).FindStringSubmatch(csp)
	if m == nil || m[1] != m[2] {
		t.Fatalf("Content-Security-Policy = %q", csp)
	}
	body := w.Body.String()
	if strings.Count(body, "<script") != 1 || !strings.Contains(body, `<script nonce="`+m[1]+`">`) || strings.Contains(body, " src=") {
		t.Fatal("the page must have exactly one inline script, with the response's nonce, and load nothing")
	}
	for _, want := range []string{
		`var E="/auth/magic/exchange";`,
		`history.replaceState(null,"",location.pathname+location.search);`,
		"<h1>" + MagicLinkOtherDeviceTitle + "</h1>",
		"<p>" + strings.ReplaceAll(MagicLinkOtherDeviceBody, "'", "&#39;") + "</p>",
		`<a href="/sign-in">` + MagicLinkOtherDeviceAction + "</a>",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("page lacks %s", want)
		}
	}
	// The script strips the fragment before its first request.
	if strings.Index(body, "history.replaceState") > strings.Index(body, "fetch(") {
		t.Fatal("the fragment must be removed before any request")
	}
	if strings.Contains(body, "location.search.") || strings.Contains(body, "searchParams") {
		t.Fatal("the page must read the fragment only")
	}
	if other := serve().Header().Get("Content-Security-Policy"); other == csp {
		t.Fatal("two responses shared a nonce")
	}

	for _, bad := range [][2]string{
		{"", "/"}, {"//evil.test/x", "/"}, {"https://evil.test/x", "/"}, {"/\\evil.test", "/"}, {"/ok", "//evil.test"},
		{"relative", "/"}, {"/ok\n", "/"}, {"/ok", "javascript:alert(1)"}, {`/a"b`, "/"},
	} {
		if _, err := NewMagicLinkCallbackPage(bad[0], bad[1]); !errors.Is(err, ErrInvalidArg) {
			t.Fatalf("NewMagicLinkCallbackPage(%q, %q) = %v, want ErrInvalidArg", bad[0], bad[1], err)
		}
	}
}

func callbackRequest(method, contentType, body string, header ...string) *http.Request {
	r := httptest.NewRequest(method, "https://app.example.test/auth/magic/exchange", strings.NewReader(body))
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	for i := 0; i+1 < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	return r
}

func TestReadMagicLinkCallback(t *testing.T) {
	code := strings.Repeat("C", 43)
	flowID := strings.Repeat("f", 22)
	codeBody := `{"code":"` + code + `","flowId":"` + flowID + `"}`

	got, err := ReadMagicLinkCallback(callbackRequest("POST", "application/json", codeBody, "Origin", testAppOrigin, "Sec-Fetch-Site", "same-origin"), testAppOrigin)
	if err != nil || got.Code != code || got.FlowID != flowID || got.Confirm {
		t.Fatalf("got %+v, %v", got, err)
	}
	// A browser that sends no fetch metadata is judged by Origin alone.
	got, err = ReadMagicLinkCallback(callbackRequest("POST", "application/json; charset=utf-8", codeBody, "Origin", testAppOrigin), testAppOrigin)
	if err != nil || got.Code != code {
		t.Fatalf("without Sec-Fetch-Site: %+v, %v", got, err)
	}
	got, err = ReadMagicLinkCallback(callbackRequest("POST", "application/json", `{"confirm":true}`, "Origin", testAppOrigin, "Sec-Fetch-Site", "same-origin"), testAppOrigin)
	if err != nil || !got.Confirm || got.Code != "" {
		t.Fatalf("confirm: %+v, %v", got, err)
	}

	for _, tc := range []struct {
		name string
		r    *http.Request
		code string
	}{
		{"no Origin", callbackRequest("POST", "application/json", codeBody, "Sec-Fetch-Site", "same-origin"), "CROSS_SITE_REQUEST"},
		{"another Origin", callbackRequest("POST", "application/json", codeBody, "Origin", "https://evil.test", "Sec-Fetch-Site", "same-origin"), "CROSS_SITE_REQUEST"},
		{"Origin null", callbackRequest("POST", "application/json", codeBody, "Origin", "null"), "CROSS_SITE_REQUEST"},
		{"a sibling subdomain", callbackRequest("POST", "application/json", codeBody, "Origin", "https://evil.app.example.test", "Sec-Fetch-Site", "same-site"), "CROSS_SITE_REQUEST"},
		{"same-site fetch", callbackRequest("POST", "application/json", codeBody, "Origin", testAppOrigin, "Sec-Fetch-Site", "same-site"), "CROSS_SITE_REQUEST"},
		{"cross-site fetch", callbackRequest("POST", "application/json", codeBody, "Origin", testAppOrigin, "Sec-Fetch-Site", "cross-site"), "CROSS_SITE_REQUEST"},
		{"GET", callbackRequest("GET", "", "", "Origin", testAppOrigin), "MAGIC_LINK_INVALID"},
		{"a form post", callbackRequest("POST", "application/x-www-form-urlencoded", "code="+code, "Origin", testAppOrigin), "MAGIC_LINK_INVALID"},
		{"text/plain", callbackRequest("POST", "text/plain", codeBody, "Origin", testAppOrigin), "MAGIC_LINK_INVALID"},
		{"unknown field", callbackRequest("POST", "application/json", `{"code":"`+code+`","flowId":"`+flowID+`","x":1}`, "Origin", testAppOrigin), "MAGIC_LINK_INVALID"},
		{"short code", callbackRequest("POST", "application/json", `{"code":"abc","flowId":"`+flowID+`"}`, "Origin", testAppOrigin), "MAGIC_LINK_INVALID"},
		{"no flow", callbackRequest("POST", "application/json", `{"code":"`+code+`"}`, "Origin", testAppOrigin), "MAGIC_LINK_INVALID"},
		{"code and confirm", callbackRequest("POST", "application/json", `{"code":"`+code+`","flowId":"`+flowID+`","confirm":true}`, "Origin", testAppOrigin), "MAGIC_LINK_INVALID"},
		{"confirm false", callbackRequest("POST", "application/json", `{"confirm":false}`, "Origin", testAppOrigin), "MAGIC_LINK_INVALID"},
		{"two objects", callbackRequest("POST", "application/json", codeBody+codeBody, "Origin", testAppOrigin), "MAGIC_LINK_INVALID"},
		{"too large", callbackRequest("POST", "application/json", `{"code":"`+strings.Repeat("C", 5000)+`"}`, "Origin", testAppOrigin), "MAGIC_LINK_INVALID"},
	} {
		_, err := ReadMagicLinkCallback(tc.r, testAppOrigin)
		var e *Error
		if !errors.As(err, &e) || e.Code != tc.code {
			t.Fatalf("%s: got %v, want %s", tc.name, err, tc.code)
		}
	}

	for _, origin := range []string{"", "app.example.test", "https://app.example.test//", "https://app.example.test/.", "https://app.example.test/path", "ftp://app.example.test", "https://user@app.example.test"} {
		_, err := ReadMagicLinkCallback(callbackRequest("POST", "application/json", codeBody, "Origin", origin), origin)
		if !errors.Is(err, ErrInvalidArg) {
			t.Fatalf("appOrigin %q: got %v, want ErrInvalidArg", origin, err)
		}
	}
	// A final "/" is the origin's empty path, as the Python, Java and C# SDKs
	// also read it; Origin itself never carries one.
	for _, origin := range []string{"https://app.example.test/", "HTTPS://App.Example.test:443/"} {
		got, err := ReadMagicLinkCallback(callbackRequest("POST", "application/json", codeBody, "Origin", "https://app.example.test"), origin)
		if err != nil || got.Code != code {
			t.Fatalf("appOrigin %q: got %+v, %v", origin, got, err)
		}
	}
	// The configured origin is compared in its serialized form: scheme and
	// host in lower case, default port dropped.
	if _, err := ReadMagicLinkCallback(callbackRequest("POST", "application/json", codeBody, "Origin", testAppOrigin), "HTTPS://App.Example.Test:443"); err != nil {
		t.Fatalf("normalized origin: %v", err)
	}
}

// The endpoint that sends a link and the one that takes the 6-digit code
// refuse a form another site submits: without the check, that site could
// start a flow in the person's browser with its own address and sign the
// person in to its account (login CSRF, protocol section 0).
func TestRequireSameOriginGuardsTheMagicLinkForms(t *testing.T) {
	form := func(header ...string) *http.Request {
		r := httptest.NewRequest("POST", "https://app.example.test/sign-in/magic", strings.NewReader("email=ada%40example.test"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for i := 0; i+1 < len(header); i += 2 {
			r.Header.Add(header[i], header[i+1])
		}
		return r
	}
	r := form("Origin", "https://app.example.test", "Sec-Fetch-Site", "same-origin")
	if err := RequireSameOrigin(r, "https://app.example.test"); err != nil {
		t.Fatalf("a form on the site: %v", err)
	}
	// The check reads headers only: the handler still reads the form.
	if got := r.FormValue("email"); got != "ada@example.test" {
		t.Fatalf("email after the check = %q, want ada@example.test", got)
	}
	// A browser that sends no fetch metadata is judged by Origin alone.
	if err := RequireSameOrigin(form("Origin", "https://app.example.test"), "https://app.example.test"); err != nil {
		t.Fatalf("without Sec-Fetch-Site: %v", err)
	}
	if err := RequireSameOrigin(form("Origin", "https://app.example.test"), "HTTPS://App.Example.Test:443"); err != nil {
		t.Fatalf("appOrigin in another case with the default port: %v", err)
	}

	for _, tc := range []struct {
		name string
		r    *http.Request
	}{
		{"no Origin", form("Sec-Fetch-Site", "same-origin")},
		{"another site's form", form("Origin", "https://evil.test", "Sec-Fetch-Site", "cross-site")},
		{"Origin null", form("Origin", "null")},
		{"a sibling subdomain", form("Origin", "https://evil.app.example.test", "Sec-Fetch-Site", "same-site")},
		{"same-site", form("Origin", "https://app.example.test", "Sec-Fetch-Site", "same-site")},
		{"cross-site", form("Origin", "https://app.example.test", "Sec-Fetch-Site", "cross-site")},
		{"none", form("Origin", "https://app.example.test", "Sec-Fetch-Site", "none")},
		{"http instead of https", form("Origin", "http://app.example.test", "Sec-Fetch-Site", "same-origin")},
		{"two Origin headers", form("Origin", "https://app.example.test", "Origin", "https://app.example.test")},
		{"two Sec-Fetch-Site headers", form("Origin", "https://app.example.test", "Sec-Fetch-Site", "same-origin", "Sec-Fetch-Site", "cross-site")},
	} {
		err := RequireSameOrigin(tc.r, "https://app.example.test")
		var e *Error
		if !errors.As(err, &e) || e.Code != "CROSS_SITE_REQUEST" || !errors.Is(err, ErrAuth) {
			t.Fatalf("%s: got %v, want CROSS_SITE_REQUEST", tc.name, err)
		}
		if e.Message != "magic-link requests must come from a page on https://app.example.test" {
			t.Fatalf("%s: message %q", tc.name, e.Message)
		}
	}
	for _, origin := range []string{"", "app.example.test", "https://app.example.test//", "https://app.example.test/sign-in", "ftp://app.example.test", "https://user@app.example.test"} {
		if err := RequireSameOrigin(form("Origin", "https://app.example.test"), origin); !errors.Is(err, ErrInvalidArg) {
			t.Fatalf("appOrigin %q: got %v, want ErrInvalidArg", origin, err)
		}
	}
	// A final "/" is the origin's empty path.
	for _, origin := range []string{"https://app.example.test/", "HTTPS://App.Example.test:443/"} {
		if err := RequireSameOrigin(form("Origin", "https://app.example.test", "Sec-Fetch-Site", "same-origin"), origin); err != nil {
			t.Fatalf("appOrigin %q: %v", origin, err)
		}
	}
}

// A browser sends an internationalized host in Origin in its ASCII form
// (punycode, "xn--"). An appOrigin written in Unicode is compared in that
// form, so the exchange and the forms it guards accept the browser's request.
func TestMagicLinkAppOriginInPunycode(t *testing.T) {
	code := strings.Repeat("C", 43)
	flowID := strings.Repeat("f", 22)
	codeBody := `{"code":"` + code + `","flowId":"` + flowID + `"}`
	for _, tc := range []struct{ appOrigin, browserOrigin string }{
		{"https://bücher.example", "https://xn--bcher-kva.example"},
		{"https://BÜCHER.example:8443", "https://xn--bcher-kva.example:8443"},
		{"https://b%C3%BCcher.example", "https://xn--bcher-kva.example"},
		{"https://xn--bcher-kva.example", "https://xn--bcher-kva.example"},
		{"https://shop.münchen.de", "https://shop.xn--mnchen-3ya.de"},
		{"https://пример.испытание", "https://xn--e1afmkfd.xn--80akhbyknj4f"},
		{"https://例子.测试", "https://xn--fsqu00a.xn--0zwm56d"},
		{"https://例え.テスト", "https://xn--r8jz45g.xn--zckzah"},
		{"https://مثال.إختبار", "https://xn--mgbh0fb.xn--kgbechtv"},
	} {
		got, err := ReadMagicLinkCallback(callbackRequest("POST", "application/json", codeBody, "Origin", tc.browserOrigin, "Sec-Fetch-Site", "same-origin"), tc.appOrigin)
		if err != nil || got.Code != code {
			t.Errorf("ReadMagicLinkCallback, appOrigin %q, Origin %q: %+v, %v", tc.appOrigin, tc.browserOrigin, got, err)
		}
		r := httptest.NewRequest("POST", tc.browserOrigin+"/sign-in/magic", strings.NewReader("email=ada%40example.test"))
		r.Header.Set("Origin", tc.browserOrigin)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		if err := RequireSameOrigin(r, tc.appOrigin); err != nil {
			t.Errorf("RequireSameOrigin, appOrigin %q, Origin %q: %v", tc.appOrigin, tc.browserOrigin, err)
		}
	}
	// No browser sends a Unicode host in Origin: it is another origin.
	_, err := ReadMagicLinkCallback(callbackRequest("POST", "application/json", codeBody, "Origin", "https://bücher.example"), "https://bücher.example")
	var e *Error
	if !errors.As(err, &e) || e.Code != "CROSS_SITE_REQUEST" || e.Message != "the magic-link exchange must come from the callback page on https://xn--bcher-kva.example" {
		t.Fatalf("a Unicode Origin header: got %v, want CROSS_SITE_REQUEST naming https://xn--bcher-kva.example", err)
	}
	// A host that is not UTF-8 is no origin.
	if _, err := ReadMagicLinkCallback(callbackRequest("POST", "application/json", codeBody, "Origin", "https://xn--bcher-kva.example"), "https://b%FFcher.example"); !errors.Is(err, ErrInvalidArg) {
		t.Fatalf("a host that is not UTF-8: got %v, want ErrInvalidArg", err)
	}
}

// RFC 3492 section 7.1 sample strings (A), (B), (L) and (S), and the labels
// of the IDN test domains.
func TestPunycodeEncodesTheRFC3492Samples(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"ليهمابتكلموشعربي؟", "egbpdaj6bu4bxfgehfvwxn"},
		{"他们为什么不说中文", "ihqwcrb4cv8a8dqg056pqjye"},
		{"3年B組金八先生", "3B-ww4c5e180e575a65lsy2b"},
		{"-> $1.00 <-", "-> $1.00 <--"},
		{"bücher", "bcher-kva"},
		{"münchen", "mnchen-3ya"},
		{"中国", "fiqs8s"},
		{"рф", "p1ai"},
	} {
		got, ok := punycode(tc.in)
		if !ok || got != tc.want {
			t.Errorf("punycode(%q) = %q, %v, want %q", tc.in, got, ok, tc.want)
		}
	}
}
