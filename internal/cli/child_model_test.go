package cli

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jiangbo202/pigo/internal/model"
)

func TestChildModelProfileGuards(t *testing.T) {
	parent, child := t.TempDir(), t.TempDir()
	for _, args := range [][]string{{"--allow-write"}, {"--allow-bash"}, {"--read-only=false"}, {"--mode", "interactive"}, {"--agent-dir", parent}, {"--session-dir", filepath.Join(parent, "sessions")}, {"--list-models"}} {
		var diag strings.Builder
		models, _ := model.NewRegistry()
		app := App{Models: models, Input: strings.NewReader(""), Output: io.Discard, Diagnostics: &diag}
		base := []string{"--agent-dir", child, "--model-profile", parent, "--read-only", "--mode", "rpc"}
		if app.Run(t.Context(), append(base, args...)) != exitUsage || !strings.Contains(diag.String(), "model-profile") && !strings.Contains(diag.String(), "model profile") {
			t.Errorf("%v: %s", args, diag.String())
		}
	}
}

func TestChildModelRejectsOtherModelsAndTools(t *testing.T) {
	e := childEndpoint{selection: model.Selection{Model: model.Metadata{ID: "fixture"}}}
	for _, body := range []string{`{"Request":{"ModelID":"other","OutputTokens":1}}`, `{"Request":{"ModelID":"fixture","OutputTokens":1,"Tools":[{"Name":"bash"}]}}`} {
		w := httptest.NewRecorder()
		e.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)))
		if w.Code != 400 {
			t.Fatal("invalid child request accepted")
		}
	}
}
