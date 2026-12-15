package daemon

import (
	"encoding/json"
	"strings"
	"testing"
)

func containsStr(list []string, want string) bool {
	for _, m := range list {
		if m == want {
			return true
		}
	}
	return false
}

func TestModelsAddAppearsInHarnessList(t *testing.T) {
	d := newTestDaemon(t)
	c, _ := dialWS(t, d)

	var added struct {
		Harness string   `json:"harness"`
		Models  []string `json:"models"`
	}
	json.Unmarshal(call(t, c, "1", "models.add", map[string]any{
		"harness": "opencode",
		"model":   "my-provider/model-x",
	}), &added)
	if !containsStr(added.Models, "my-provider/model-x") {
		t.Fatalf("added model missing: %v", added.Models)
	}

	var listed struct {
		Models map[string][]string `json:"models"`
	}
	json.Unmarshal(call(t, c, "2", "harness.list", nil), &listed)
	if !containsStr(listed.Models["opencode"], "my-provider/model-x") {
		t.Fatalf("harness.list missing custom model: %v", listed.Models["opencode"])
	}
}

// Claude has no listing command of its own, so a refresh lists the shared
// catalog's anthropic models instead — and reports no error. (When the
// catalog is unreachable the list is empty, which is the pre-catalog
// behavior; this asserts the catalog path, not the offline one.)
func TestModelsRefreshWithoutDiscoveryListsNothing(t *testing.T) {
	d := newTestDaemon(t)
	c, _ := dialWS(t, d)

	var res struct {
		Harness string   `json:"harness"`
		Models  []string `json:"models"`
		Error   string   `json:"error"`
	}
	json.Unmarshal(call(t, c, "1", "models.refresh", map[string]any{"harness": "claude"}), &res)
	if len(res.Models) == 0 {
		t.Fatal("expected the catalog to fill claude's list, got no models")
	}
	for _, m := range res.Models {
		if !strings.HasPrefix(m, "anthropic/") {
			t.Fatalf("claude model %q is not an anthropic catalog slug", m)
		}
	}
	if res.Error != "" {
		t.Fatalf("unexpected discovery error: %s", res.Error)
	}
}
