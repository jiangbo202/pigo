package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jiangbo202/pigo/internal/config"
	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/session"
)

const betaFixtures = "../../testdata/compat/v0.2.0-beta.1"

func fixtureBytes(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(betaFixtures, path))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestBetaSessionAndSettingsCompatibility(t *testing.T) {
	root := t.TempDir()
	workspace, err := config.FindWorkspace(root)
	if err != nil {
		t.Fatal(err)
	}
	settings, _, err := config.LoadSettings(betaFixtures, workspace, func(string) string { return "" }, "default/model")
	if err != nil || settings.Model != "fixture/local" || settings.MaxTurns != 5 {
		t.Fatalf("previous configuration = %+v, %v", settings, err)
	}
	models, _, err := config.LoadCatalog(betaFixtures)
	if err != nil || len(models) != 1 || models[0].ID != "fixture" || models[0].CredentialEnv != "BETA_FIXTURE_KEY" || !models[0].Models[0].Tools {
		t.Fatalf("previous model catalog = %+v, %v", models, err)
	}

	old := fixtureBytes(t, "session.jsonl")
	first, _, _ := bytes.Cut(old, []byte("\n"))
	var header session.Header
	if err := json.Unmarshal(first, &header); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, header.ID+".jsonl")
	if err := os.WriteFile(file, old, 0600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		journal, err := session.Open(root, header.ID)
		if err != nil {
			t.Fatal(err)
		}
		if notices, err := journal.Recover(); err != nil || len(notices) != 0 {
			t.Fatalf("complete previous session changed on recovery: %v %v", notices, err)
		}
		active := contextText(model.Request{Messages: journal.Messages()})
		if !strings.Contains(active, "right branch") || strings.Contains(active, "left branch") {
			t.Fatalf("incorrect active beta branch: %s", active)
		}
		if err := journal.Close(); err != nil {
			t.Fatal(err)
		}
	}
	rewritten, err := os.ReadFile(file)
	if err != nil || !bytes.Equal(rewritten, old) {
		t.Fatal("opening old format rewrote it")
	}
}

func TestBetaJSONAndRPCContracts(t *testing.T) {
	events := parseEvents(t, string(fixtureBytes(t, "events.jsonl")))
	if len(events) < 5 || events[len(events)-1].Status != "succeeded" {
		t.Fatalf("invalid previous event stream: %+v", events)
	}
	var hadTool bool
	for _, e := range events {
		if e.Tool != nil && e.Tool.Name == "read" && e.Tool.Status == model.ToolOK {
			hadTool = true
		}
	}
	if !hadTool {
		t.Fatal("missing previous tool outcome")
	}
	var out, diag bytes.Buffer
	client := modeClient(nil)
	peer := newPeer(t, stage4App(t, client, "", &out, &diag), "--agent-dir", t.TempDir())
	for _, line := range bytes.Split(bytes.TrimSpace(fixtureBytes(t, "rpc.jsonl")), []byte("\n")) {
		var pair struct {
			Request struct {
				ID     any            `json:"id"`
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			} `json:"request"`
			Response map[string]any `json:"response"`
		}
		if err := json.Unmarshal(line, &pair); err != nil {
			t.Fatal(err)
		}
		pair.Request.Params["future_client_field"] = "ignored"
		request := map[string]any{"id": pair.Request.ID, "method": pair.Request.Method, "params": pair.Request.Params}
		if err := json.NewEncoder(peer.in).Encode(request); err != nil {
			t.Fatal(err)
		}
		actual := peer.next()
		if actual["id"] != pair.Response["id"] || actual["error"] != nil {
			t.Fatalf("response = %+v", actual)
		}
		old, now := pair.Response["result"].(map[string]any), actual["result"].(map[string]any)
		for key, value := range old {
			if key == "version" || key == "commit" {
				continue
			}
			if key == "capabilities" {
				current := map[string]bool{}
				for _, item := range now[key].([]any) {
					current[item.(string)] = true
				}
				for _, item := range value.([]any) {
					if !current[item.(string)] {
						t.Fatalf("lost RPC capability %s", item)
					}
				}
				continue
			}
			marshaled, _ := json.Marshal(value)
			got, _ := json.Marshal(now[key])
			if !bytes.Equal(marshaled, got) {
				t.Fatalf("%s field %s = %s, want %s", pair.Request.Method, key, got, marshaled)
			}
		}
	}
	if code := <-peer.done; code != exitOK {
		t.Fatalf("RPC exit %d", code)
	}
}
