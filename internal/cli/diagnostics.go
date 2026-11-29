package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"runtime"
	"time"

	"github.com/jiangbo202/pigo/internal/agent"
)

type diagnosticReport struct {
	Version       int    `json:"schema_version"`
	PigoVersion   string `json:"pigo_version"`
	Commit        string `json:"commit,omitempty"`
	OS            string `json:"os"`
	Arch          string `json:"arch"`
	Mode          string `json:"mode"`
	Model         string `json:"model,omitempty"`
	Protocol      string `json:"protocol,omitempty"`
	RunID         string `json:"run_id,omitempty"`
	Status        string `json:"status"`
	ErrorCategory string `json:"error_category,omitempty"`
	ElapsedMS     int64  `json:"elapsed_ms"`
	ExitCode      int    `json:"exit_code"`
	Turns         int    `json:"turns"`
	Tools         int    `json:"tools"`
	InputTokens   int    `json:"input_tokens"`
	OutputTokens  int    `json:"output_tokens"`
	TotalTokens   int    `json:"total_tokens"`
	started       time.Time
}

func startDiagnosticReport(mode string) *diagnosticReport {
	return &diagnosticReport{Version: 1, PigoVersion: Version, Commit: Commit, OS: runtime.GOOS, Arch: runtime.GOARCH, Mode: mode, started: time.Now()}
}

var diagnosticLabel = regexp.MustCompile(`^[a-zA-Z0-9._:/-]{1,128}$`)

func diagnosticModel(value string, secrets []string) string {
	if !diagnosticLabel.MatchString(value) || redact(value, secrets) != value {
		return "[redacted]"
	}
	return value
}

func (r *diagnosticReport) observe(_ context.Context, event agent.Event) error {
	switch event.Type {
	case agent.RunStarted:
		r.RunID = event.RunID
	case agent.TurnStarted:
		r.Turns++
	case agent.TurnFinished:
		if usage := event.Usage; usage != nil {
			r.InputTokens += usage.InputTokens
			r.OutputTokens += usage.OutputTokens
			r.TotalTokens += usage.TotalTokens
		}
	case agent.ToolFinished:
		r.Tools++
	case agent.RunFinished:
		r.Status = string(event.Status)
		r.ErrorCategory = errorCategory(event.Err)
	}
	return nil
}

func (r *diagnosticReport) finish(file *os.File, code int) error {
	r.ElapsedMS = time.Since(r.started).Milliseconds()
	r.ExitCode = code
	switch {
	case code == exitOK && r.Status == "":
		r.Status = "succeeded"
	case code == exitUsage:
		r.Status, r.ErrorCategory = "failed", "configuration"
	case code == exitCanceled && r.ErrorCategory == "":
		r.Status, r.ErrorCategory = "canceled", "canceled"
	case code == exitRun && r.ErrorCategory == "":
		r.Status, r.ErrorCategory = "failed", "run"
	}
	err := json.NewEncoder(file).Encode(r)
	if err == nil {
		err = file.Sync()
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return fmt.Errorf("write diagnostic report: %w", err)
	}
	return nil
}
