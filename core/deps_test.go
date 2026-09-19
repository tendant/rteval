package core_test

import (
	"os/exec"
	"strings"
	"testing"
)

// TestDependencyBoundary enforces design §6: core must never import an
// adapter, transport, runner, evaluator, the mock target, or a provider SDK.
func TestDependencyBoundary(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}}", "./...").Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	const mod = "github.com/tendant/rteval/"
	forbidden := []string{mod + "adapter/", mod + "transport/", mod + "runner/", mod + "evaluator/", mod + "testtarget", mod + "artifact", mod + "fault"}
	allowedThirdParty := map[string]bool{"gopkg.in/yaml.v3": true}

	for _, dep := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		for _, f := range forbidden {
			if strings.HasPrefix(dep, f) {
				t.Errorf("core imports %s (forbidden by design §6)", dep)
			}
		}
		if strings.Contains(dep, ".") && !strings.HasPrefix(dep, mod) && !allowedThirdParty[dep] {
			// Stdlib paths have no dot in the first element; module paths do.
			first := strings.SplitN(dep, "/", 2)[0]
			if strings.Contains(first, ".") {
				t.Errorf("core imports third-party package %s; add it to the allow list only with a design-doc justification", dep)
			}
		}
	}
}
