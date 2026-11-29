package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jiangbo202/pigo/internal/model"
)

func TestDiagnosticReportContainsOnlyStructuredMetadata(t *testing.T) {
	for _, remoteFailure := range []bool{false, true} {
		t.Run(map[bool]string{true: "remote-failure", false: "success"}[remoteFailure], func(t *testing.T) {
			privatePath := t.TempDir()
			t.Chdir(privatePath)
			const content = "DO_NOT_REPORT_PROMPT"
			const answer = "DO_NOT_REPORT_ANSWER"
			client := modeClient(func(_ context.Context, _ model.Request, onText func(string) error) (model.Result, error) {
				if remoteFailure {
					return model.Result{}, errors.Join(model.ErrRemote, errors.New("DO_NOT_REPORT_RAW_ERROR private-fake-key"))
				}
				res, err := textReply(answer, onText)
				res.Usage = &model.Usage{InputTokens: 10, OutputTokens: 2, TotalTokens: 12}
				return res, err
			})
			var out, diag bytes.Buffer
			app := stage4App(t, client, "", &out, &diag)
			path := filepath.Join(t.TempDir(), "report.json")
			args := []string{"--agent-dir", t.TempDir(), "--no-session", "--mode", "json", "--diagnostic-report", path, "-p", content}
			want := exitOK
			if remoteFailure {
				want = exitRun
			}
			if code := app.Run(t.Context(), args); code != want {
				t.Fatalf("exit=%d, stderr=%s", code, diag.String())
			}
			report, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			for _, secret := range []string{content, answer, privatePath, "DO_NOT_REPORT_RAW_ERROR", "private-fake-key"} {
				if strings.Contains(string(report), secret) {
					t.Fatal("private data leaked into diagnostic file")
				}
			}
			var wire diagnosticReport
			if err := json.Unmarshal(report, &wire); err != nil {
				t.Fatal(err)
			}
			end := parseEvents(t, out.String())
			if wire.RunID != end[len(end)-1].RunID || wire.ExitCode != want || wire.Model != "fake/model" || wire.Turns != 1 {
				t.Fatalf("metadata = %+v", wire)
			}
			if remoteFailure {
				if wire.Status != "failed" || wire.ErrorCategory != "provider" {
					t.Fatalf("failure = %+v", wire)
				}
			} else if wire.TotalTokens != 12 || wire.Status != "succeeded" {
				t.Fatalf("success = %+v", wire)
			}
			info, err := os.Stat(path)
			if err != nil || info.Mode().Perm() != 0600 {
				t.Fatalf("diagnostic mode: %v, %v", info, err)
			}
			if code := app.Run(t.Context(), args); code != exitUsage {
				t.Fatal("overwrote an existing diagnostic report")
			}
			unchanged, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(unchanged, report) {
				t.Fatal("existing diagnostic report changed")
			}
		})
	}
}
