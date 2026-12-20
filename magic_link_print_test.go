package vaif

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

// Printing a magic-link value, with fmt in any verb or with log/slog, never
// shows a code, a verifier, a flow ID or a continue URL (protocol section 16:
// none of them is ever logged). An empty field still shows as empty.
func TestPrintingMagicLinkValuesShowsNoCodeOrVerifier(t *testing.T) {
	const (
		code     = "CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC"
		verifier = "VVVVVVVVVVVVVVVVVVVVVVVVVVVVVVVVVVVVVVVVVVV"
		flowID   = "FFFFFFFFFFFFFFFFFFFFFF"
		otp      = "123456"
	)
	continueURL := "https://api.example.test/projects/proj_1/auth/magic/continue?code_challenge=HHHHHHHHHHHHHHHHHHHHHHHHHHHHHHHHHHHHHHHHHHH&flow=" + flowID
	flow := MagicLinkFlow{FlowID: flowID, CodeVerifier: verifier, ExpiresIn: 900}
	confirm := MagicLinkConfirm{URL: continueURL, FlowID: flowID, CodeVerifier: verifier}
	exchange := MagicLinkExchange{Code: code, FlowID: flowID, CodeVerifier: verifier, EndUserIP: testPublicIP}
	fallback := MagicLinkExchange{FallbackCode: otp, FlowID: flowID}
	callback := MagicLinkCallback{Code: code, FlowID: flowID}
	confirmCallback := MagicLinkCallback{Confirm: true}

	for _, tc := range []struct {
		value, pointer any
		want           string
	}{
		{flow, &flow, `vaif.MagicLinkFlow{FlowID: "[redacted]", CodeVerifier: "[redacted]", ExpiresIn: 900}`},
		{confirm, &confirm, `vaif.MagicLinkConfirm{URL: "[redacted]", FlowID: "[redacted]", CodeVerifier: "[redacted]"}`},
		{exchange, &exchange, `vaif.MagicLinkExchange{Code: "[redacted]", FallbackCode: "", FlowID: "[redacted]", CodeVerifier: "[redacted]", EndUserIP: "93.184.216.34"}`},
		{fallback, &fallback, `vaif.MagicLinkExchange{Code: "", FallbackCode: "[redacted]", FlowID: "[redacted]", CodeVerifier: "", EndUserIP: ""}`},
		{callback, &callback, `vaif.MagicLinkCallback{Code: "[redacted]", FlowID: "[redacted]", Confirm: false}`},
		{confirmCallback, &confirmCallback, `vaif.MagicLinkCallback{Code: "", FlowID: "", Confirm: true}`},
	} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d"} {
			for _, arg := range []any{tc.value, tc.pointer} {
				if got := fmt.Sprintf(verb, arg); got != tc.want {
					t.Errorf("Sprintf(%s, %T) = %q, want %q", verb, arg, got, tc.want)
				}
			}
		}
		if got := fmt.Sprint(tc.pointer); got != tc.want {
			t.Errorf("Sprint(%T) = %q, want %q", tc.pointer, got, tc.want)
		}
	}

	noTime := &slog.HandlerOptions{ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
		if len(groups) == 0 && a.Key == slog.TimeKey {
			return slog.Attr{}
		}
		return a
	}}
	var text, js bytes.Buffer
	for _, logger := range []*slog.Logger{slog.New(slog.NewTextHandler(&text, noTime)), slog.New(slog.NewJSONHandler(&js, noTime))} {
		logger.Info("magic", "flow", &flow, "confirm", confirm, "exchange", exchange, "fallback", &fallback, "callback", callback)
	}
	const wantText = `level=INFO msg=magic flow.FlowID=[redacted] flow.CodeVerifier=[redacted] flow.ExpiresIn=900` +
		` confirm.URL=[redacted] confirm.FlowID=[redacted] confirm.CodeVerifier=[redacted]` +
		` exchange.Code=[redacted] exchange.FallbackCode="" exchange.FlowID=[redacted] exchange.CodeVerifier=[redacted] exchange.EndUserIP=93.184.216.34` +
		` fallback.Code="" fallback.FallbackCode=[redacted] fallback.FlowID=[redacted] fallback.CodeVerifier="" fallback.EndUserIP=""` +
		` callback.Code=[redacted] callback.FlowID=[redacted] callback.Confirm=false` + "\n"
	if text.String() != wantText {
		t.Errorf("slog text:\n got %s\nwant %s", text.String(), wantText)
	}
	const wantJSON = `{"level":"INFO","msg":"magic",` +
		`"flow":{"FlowID":"[redacted]","CodeVerifier":"[redacted]","ExpiresIn":900},` +
		`"confirm":{"URL":"[redacted]","FlowID":"[redacted]","CodeVerifier":"[redacted]"},` +
		`"exchange":{"Code":"[redacted]","FallbackCode":"","FlowID":"[redacted]","CodeVerifier":"[redacted]","EndUserIP":"93.184.216.34"},` +
		`"fallback":{"Code":"","FallbackCode":"[redacted]","FlowID":"[redacted]","CodeVerifier":"","EndUserIP":""},` +
		`"callback":{"Code":"[redacted]","FlowID":"[redacted]","Confirm":false}}` + "\n"
	if js.String() != wantJSON {
		t.Errorf("slog JSON:\n got %s\nwant %s", js.String(), wantJSON)
	}
	for _, secret := range []string{code, verifier, flowID, otp, "HHHH", "magic/continue"} {
		if strings.Contains(text.String()+js.String(), secret) {
			t.Errorf("slog printed %q", secret)
		}
	}
}
