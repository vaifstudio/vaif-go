package vaif

import (
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

// Printing a client, in any verb and from the option or the environment,
// never shows the project API key or the server sign-in key.
func TestPrintingAClientShowsNoKey(t *testing.T) {
	const want = `vaif.Client{projectID: "proj_1", baseURL: "https://api.example.test"}`
	for _, via := range []string{"option", "environment"} {
		var opts []Option
		if via == "option" {
			setKeyEnv(t, "")
			opts = append(opts, WithServerSignInKey(testSignInKey))
		} else {
			setKeyEnv(t, testSignInKey)
		}
		c, _, err := newRecordingClient(t, signInAnswers, opts...)
		if err != nil {
			t.Fatal(err)
		}
		if c.serverSignInKey != testSignInKey {
			t.Fatalf("%s: the client holds no server sign-in key", via)
		}
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d"} {
			for _, arg := range []any{c, *c} {
				got := fmt.Sprintf(verb, arg)
				if got != want {
					t.Errorf("%s: Sprintf(%s, %T) = %q, want %q", via, verb, arg, got, want)
				}
			}
		}
		var log strings.Builder
		slog.New(slog.NewTextHandler(&log, nil)).Info("start", "client", c)
		if text := log.String(); strings.Contains(text, testSignInKey) || strings.Contains(text, testPubKey) {
			t.Errorf("%s: slog printed a key: %q", via, text)
		}
		if got := fmt.Sprint(c); got != want {
			t.Errorf("%s: Sprint = %q, want %q", via, got, want)
		}
	}
}
