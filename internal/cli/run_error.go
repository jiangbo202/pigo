package cli

import "fmt"

// RunError exposes the run status and category with a display-safe message.
type RunError struct {
	Code     int
	Category string
	Message  string
}

func (e *RunError) Error() string {
	return fmt.Sprintf("Pigo exited with status %d: pigo: %s", e.Code, e.Message)
}

func newRunError(code int, err error) *RunError {
	return redactRunError(code, err, nil)
}

func redactRunError(code int, err error, secrets []string) *RunError {
	category := errorCategory(err)
	if code == exitCanceled {
		category = "canceled"
	}
	return &RunError{Code: code, Category: category, Message: terminalText(redact(err.Error(), secrets))}
}
