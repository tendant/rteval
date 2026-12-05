package functional

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/tendant/rteval/core/scenario"
)

// Without a state_url, the state is the calls the runner answered, in the
// mock's shape; calls to tools the scenario did not offer are not in it.
func TestWorldState(t *testing.T) {
	w := &world{tools: []scenario.Tool{{Name: "calendar.create"}}}
	w.calls = append(w.calls, map[string]any{"name": "calendar.create", "arguments": map[string]any{"time": "15:00"}})
	path := filepath.Join(t.TempDir(), "state.json")
	if err := w.writeState(path); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	var got struct {
		Calls []struct {
			Name      string
			Arguments map[string]any
		}
		Counts map[string]int
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.Counts["calendar.create"] != 1 || got.Calls[0].Arguments["time"] != "15:00" {
		t.Errorf("state %s", b)
	}
}
