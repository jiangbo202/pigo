package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jiangbo202/pigo/internal/agent"
)

func BenchmarkOpenLongJournal(b *testing.B) {
	dir := b.TempDir()
	j := NewMemory(dir)
	service := Service{Journal: j}
	payload := strings.Repeat("The session result contains user-visible output.\n", 110)
	for range 1000 {
		if err := service.Begin("Inspect the workspace", dir); err != nil {
			b.Fatal(err)
		}
		msg := assistant(payload).Message
		for _, event := range []agent.Event{
			{Type: agent.TurnFinished, Message: &msg},
			{Type: agent.RunFinished, Status: agent.Succeeded},
		} {
			if err := service.Observe(b.Context(), event); err != nil {
				b.Fatal(err)
			}
		}
	}
	file, err := os.OpenFile(filepath.Join(dir, j.Header.ID+".jsonl"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		b.Fatal(err)
	}
	encoder := json.NewEncoder(file)
	if err := encoder.Encode(j.Header); err != nil {
		file.Close()
		b.Fatal(err)
	}
	for _, record := range j.entries {
		if err := encoder.Encode(record); err != nil {
			file.Close()
			b.Fatal(err)
		}
	}
	if err := file.Close(); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		journal, err := Open(dir, j.Header.ID)
		if err != nil {
			b.Fatal(err)
		}
		if err := journal.Close(); err != nil {
			b.Fatal(err)
		}
	}
}
