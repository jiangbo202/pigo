package cli

import (
	"bytes"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/jiangbo202/pigo/internal/resources"
)

func TestPrimaryHistoryPrintsPublicTranscriptWithoutRepeatingIt(t *testing.T) {
	m := newScreen(t.Context(), invocation{App: App{Env: func(string) string { return "" }}}, nil, resources.Theme{})
	m.log.append(screenOutput{text: "会话开始\n"})
	m.log.append(screenOutput{text: "private draft\n", private: true})
	var output bytes.Buffer
	m.writePrimaryHistory(&output, colorImagePreview)
	m.writePrimaryHistory(&output, colorImagePreview)
	m.log.append(screenOutput{text: "会话结尾\n"})
	m.writePrimaryHistory(&output, colorImagePreview)
	if got := ansi.Strip(output.String()); got != "会话开始\n会话结尾\n" {
		t.Fatalf("unexpected primary screen history: %q", got)
	}
}
