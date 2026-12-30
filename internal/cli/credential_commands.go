package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jiangbo202/pigo/internal/config"
	"github.com/jiangbo202/pigo/internal/model"
	"github.com/jiangbo202/pigo/internal/model/chatgpt"
)

var errCredentialCommand = errors.New("stored key did not resolve")

type credentialCommandResult struct {
	done chan struct{}
	key  string
	err  error
}

type credentialCommands struct {
	mu      sync.Mutex
	results map[string]*credentialCommandResult
}

func (r invocation) modelCredentials(ctx context.Context, modelName string, selection model.Selection) (string, []string, *RunError) {
	credentials, err := config.LoadCredentials(r.modelDir())
	if err != nil {
		return "", nil, newRunError(exitUsage, err)
	}
	provider, _, _ := strings.Cut(modelName, "/")
	var key string
	switch {
	case selection.NoAuth:
	case selection.Protocol == chatgpt.Protocol:
		tokens, err := r.chatGPTToken(ctx)
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return "", nil, newRunError(exitCanceled, errors.New("request canceled"))
			}
			return "", nil, newRunError(exitRun, err)
		}
		key = tokens.Access
	default:
		key, err = r.resolveAPIKey(ctx, credentials[provider], selection.Credential)
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return "", nil, newRunError(exitCanceled, errors.New("request canceled"))
			}
			return "", nil, newRunError(exitRun, fmt.Errorf("%w for %s. Re-enter the command with /login %s or restart Pigo", err, provider, provider))
		}
	}
	secrets := r.runSecrets(key, selection.Credential, credentials)
	if key == "" && !selection.NoAuth {
		return "", secrets, newRunError(exitUsage, fmt.Errorf("set %s to use model %s or run /login %s in the interactive terminal", selection.Credential, modelName, provider))
	}
	return key, secrets, nil
}

func (r invocation) resolveAPIKey(ctx context.Context, stored, variable string) (string, error) {
	if config.IsCredentialCommand(stored) {
		if r.modelProfile != "" {
			return "", errors.New("a password-manager command requires the active parent model")
		}
		key, err := r.credentialCommands.resolve(ctx, stored)
		if !errors.Is(err, errCredentialCommand) {
			return key, err
		}
		if fallback := strings.TrimSpace(r.Env(variable)); fallback != "" {
			return fallback, nil
		}
		return "", err
	}
	if stored != "" {
		return stored, nil
	}
	return strings.TrimSpace(r.Env(variable)), nil
}

func (c *credentialCommands) resolve(ctx context.Context, reference string) (string, error) {
	if c == nil {
		return "", errCredentialCommand
	}
	c.mu.Lock()
	if result, ok := c.results[reference]; ok {
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-result.done:
			return result.key, result.err
		}
	}
	if c.results == nil {
		c.results = make(map[string]*credentialCommandResult)
	}
	result := &credentialCommandResult{done: make(chan struct{})}
	c.results[reference] = result
	c.mu.Unlock()

	result.key, result.err = readCredentialCommand(ctx, strings.TrimSpace(reference[1:]))
	c.mu.Lock()
	if ctx.Err() != nil && c.results[reference] == result {
		delete(c.results, reference)
	}
	close(result.done)
	c.mu.Unlock()
	return result.key, result.err
}

func (c *credentialCommands) reset(reference string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.results, reference)
}

func (c *credentialCommands) values() []string {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var keys []string
	for _, result := range c.results {
		select {
		case <-result.done:
			if result.key != "" {
				keys = append(keys, result.key)
			}
		default:
		}
	}
	return keys
}

func (c *credentialCommands) failed(reference string) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if result := c.results[reference]; result != nil {
		select {
		case <-result.done:
			return result.err != nil
		default:
		}
	}
	return false
}

func readCredentialCommand(parent context.Context, command string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || command == "" {
		return "", errCredentialCommand
	}
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", command)
	cmd.Dir = home // A project cannot choose the working directory of a credential command.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = 500 * time.Millisecond
	var output credentialOutput
	cmd.Stdout = &output
	// In particular, credential-manager error output may contain secrets.
	err = cmd.Run()
	if parent.Err() != nil {
		return "", parent.Err()
	}
	if err != nil || ctx.Err() != nil {
		return "", errCredentialCommand
	}
	key := strings.TrimSpace(output.buffer.String())
	if !config.ValidAPIKey(key) {
		return "", errCredentialCommand
	}
	return key, nil
}

type credentialOutput struct {
	buffer bytes.Buffer
}

func (w *credentialOutput) Write(p []byte) (int, error) {
	const max = 16 << 10
	if len(p) > max-w.buffer.Len() {
		return 0, errCredentialCommand
	}
	return w.buffer.Write(p)
}
