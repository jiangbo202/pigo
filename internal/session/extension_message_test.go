package session

import (
	"testing"

	"github.com/jiangbo202/pigo/internal/agent"
	"github.com/jiangbo202/pigo/internal/model"
)

func TestExtensionMessageDeliveryReopensWithoutReplay(t *testing.T) {
	dir, workspace := t.TempDir(), t.TempDir()
	journal, err := Create(dir, workspace)
	if err != nil {
		t.Fatal(err)
	}
	service := Service{Journal: journal}
	if added, err := service.DeliverExtension("sample/task-1", "Context only", workspace, false); !added || err != nil {
		t.Fatalf("append = %t, %v", added, err)
	}
	if journal.pos.running {
		t.Fatal("context-only delivery started a run")
	}
	if added, err := service.DeliverExtension("sample/task-2", "Follow up", workspace, true); !added || err != nil {
		t.Fatalf("trigger = %t, %v", added, err)
	}
	if _, err := service.DeliverExtension("sample/task-3", "Too early", workspace, false); err == nil {
		t.Fatal("inserted an extension message during the run")
	}
	reply := model.Message{Role: model.Assistant, Blocks: []model.Block{{Value: "Done"}}}
	if err := service.Observe(t.Context(), agent.Event{Type: agent.TurnFinished, Message: &reply}); err != nil {
		t.Fatal(err)
	}
	message := model.Message{Role: model.User, Blocks: []model.Block{{Value: "Child finished"}}}
	steering := agent.Event{Type: agent.ExtensionReceived, RunID: "run-1", ExtensionMessageID: "sample/task-3", Message: &message}
	if err := service.Observe(t.Context(), steering); err != nil {
		t.Fatal(err)
	}
	if err := service.Observe(t.Context(), steering); err != nil {
		t.Fatal(err)
	}
	if err := service.Observe(t.Context(), agent.Event{Type: agent.TurnFinished, Message: &reply}); err != nil {
		t.Fatal(err)
	}
	if err := service.Observe(t.Context(), agent.Event{Type: agent.RunFinished, Status: agent.Succeeded}); err != nil {
		t.Fatal(err)
	}
	id := journal.Header.ID
	journal.Close()
	journal, err = Open(dir, id)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	service.Journal = journal
	if add, err := service.DeliverExtension("sample/task-2", "Duplicate", workspace, true); add || err != nil {
		t.Fatalf("duplicate = %t, %v", add, err)
	}
	if messages := journal.Messages(); len(messages) != 5 || messages[0].Blocks[0].Value != "Context only" ||
		messages[1].Blocks[0].Value != "Follow up" || messages[3].Blocks[0].Value != "Child finished" {
		t.Fatalf("provider projection = %+v", messages)
	}
}
