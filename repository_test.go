package vaif_test

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// The module requires one dependency, at a version with no known advisory,
// plus that version's own dependency. v1.5.3 has GO-2026-6278 (a weak PRNG
// for the WebSocket mask key): it reverted the v1.5.1 fix, v1.5.2 is
// retracted, and no later release is tagged, so the module requires the
// first fixed commit. The go directive names the first Go 1.26 release
// without the standard-library advisories govulncheck reports for earlier
// ones. Changing either is a deliberate change to this test.
func TestModuleRequirements(t *testing.T) {
	raw, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatal(err)
	}
	mod := string(raw)
	if got := regexp.MustCompile(`(?m)^go (\S+)$`).FindStringSubmatch(mod); got == nil || got[1] != "1.27.5" {
		t.Fatalf("go directive = %v; want 1.27.5", got)
	}
	var requires []string
	for _, m := range regexp.MustCompile(`(?m)^require (\S+ \S+)(?: // indirect)?$`).FindAllStringSubmatch(mod, -1) {
		requires = append(requires, m[1])
	}
	// The fixed websocket pseudo-version requires golang.org/x/net (for its
	// proxy support). x/net is pinned above that minimum because v0.26.0 has
	// advisories of its own; govulncheck's module scan in CI checks it.
	const want = "github.com/gorilla/websocket v1.5.4-0.20240701034025-d67f41855da4, golang.org/x/net v0.64.0"
	if strings.Contains(mod, "require (") || strings.Join(requires, ", ") != want {
		t.Fatalf("requirements = %q; want %s", requires, want)
	}
	if !strings.Contains(mod, "require golang.org/x/net v0.64.0 // indirect") {
		t.Fatalf("golang.org/x/net must stay an indirect requirement (it is the websocket module's dependency, not ours)")
	}
}

// CI fails on any known vulnerability: govulncheck's default scan fails only
// when vulnerable code is reachable, so the workflow also runs the module
// scan, which fails on any advisory for a required module version or the Go
// release in use.
func TestCIFailsOnAnyKnownVulnerability(t *testing.T) {
	const path = ".github/workflows/ci.yml"
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []string{
		"run: go run golang.org/x/vuln/cmd/govulncheck@v1.9.0 ./...",
		"run: go run golang.org/x/vuln/cmd/govulncheck@v1.9.0 -scan module",
	} {
		if !strings.Contains(string(raw), step) {
			t.Errorf("%s has no step %q", path, step)
		}
	}
}
