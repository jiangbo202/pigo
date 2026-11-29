package extensions

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/resources"
)

func TestBetaExtensionHandshakeAndCall(t *testing.T) {
	const beta = "../../testdata/compat/v0.2.0-beta.1"
	manifest, err := os.ReadFile(filepath.Join(beta, "extension.json"))
	if err != nil {
		t.Fatal(err)
	}
	fixtures, err := os.ReadFile(filepath.Join(beta, "extension-wire.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var replies []string
	for _, line := range bytes.Split(bytes.TrimSpace(fixtures), []byte("\n")) {
		var pair struct {
			Response json.RawMessage `json:"response"`
		}
		if err := json.Unmarshal(line, &pair); err != nil {
			t.Fatal(err)
		}
		var response map[string]any
		if err := json.Unmarshal(pair.Response, &response); err != nil {
			t.Fatal(err)
		}
		response["future_extension_field"] = true
		modified, err := json.Marshal(response)
		if err != nil {
			t.Fatal(err)
		}
		replies = append(replies, string(modified))
	}
	user := t.TempDir()
	dir := filepath.Join(user, "extensions", "essentials")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "extension.json"), manifest, 0600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nIFS= read -r line\nprintf '%s\\n' '" + replies[0] + "'\nIFS= read -r line\ncase \"$line\" in *shutdown*) exit;; esac\nprintf '%s\\n' '" + replies[1] + "'\nIFS= read -r line\n"
	if err := os.WriteFile(filepath.Join(dir, "inspect-text"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	catalog, err := resources.Discover(user, "")
	if err != nil {
		t.Fatal(err)
	}
	item, err := catalog.Find("extensions", "essentials")
	if err != nil {
		t.Fatal(err)
	}
	extension, err := Load(item)
	if err != nil {
		t.Fatal(err)
	}
	if err := extension.Probe(t.Context()); err != nil {
		t.Fatal(err)
	}
	result := extension.call(t.Context(), "inspect_text", json.RawMessage(`{"text":"Pigo SDK"}`))
	if result.Status != model.ToolOK || result.Output != "1 lines, 8 characters" {
		t.Fatalf("previous extension outcome: %+v", result)
	}
}
