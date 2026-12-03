package model

import (
	"context"
	"errors"
	"fmt"
	"time"
)

var (
	ErrTransient        = errors.New("temporary provider failure")
	ErrModelIdleTimeout = errors.New("model request timed out waiting for provider activity")
	ErrQuota            = errors.New("provider quota exhausted")
)

type RetryAfterError struct {
	Err   error
	After time.Duration
}

func (e *RetryAfterError) Error() string { return e.Err.Error() }
func (e *RetryAfterError) Unwrap() error { return e.Err }

type retryHTTPKey struct{}

// ManagedHTTPRetry reports whether request retries are handled by RetryClient.
func ManagedHTTPRetry(ctx context.Context) (idleTimeout time.Duration, managed bool) {
	idleTimeout, managed = ctx.Value(retryHTTPKey{}).(time.Duration)
	return idleTimeout, managed
}

type RetryClient struct {
	Client
	MaxRetries  int
	BaseDelay   time.Duration
	IdleTimeout time.Duration
	Notify      func(ctx context.Context, attempt int, delay time.Duration, cause error) error
}

func (c RetryClient) Stream(ctx context.Context, key string, request Request, onText func(string) error) (Result, error) {
	ctx = context.WithValue(ctx, retryHTTPKey{}, c.IdleTimeout)
	streamed := false
	var callbackErr error
	observe := func(send func(string) error) func(string) error {
		if send == nil {
			return nil
		}
		return func(value string) error {
			streamed = streamed || value != ""
			callbackErr = send(value)
			return callbackErr
		}
	}
	request.OnReasoning = observe(request.OnReasoning)
	onText = observe(onText)
	for attempt := 0; ; attempt++ {
		result, err := c.Client.Stream(ctx, key, request, onText)
		if err == nil || streamed || callbackErr != nil || attempt >= c.MaxRetries || ctx.Err() != nil || !retryableModelError(err) {
			return result, err
		}
		const capDelay = time.Minute
		delay := min(c.BaseDelay*(1<<attempt), capDelay)
		var requested *RetryAfterError
		if errors.As(err, &requested) {
			if requested.After > capDelay {
				return result, fmt.Errorf("provider requested a retry delay of %s (limit %s): %w", requested.After, capDelay, err)
			}
			delay = max(delay, requested.After)
		}
		if c.Notify != nil {
			if err := c.Notify(ctx, attempt+1, delay, err); err != nil {
				return Result{}, err
			}
		}
		if err := waitRetry(ctx, delay); err != nil {
			return Result{}, err
		}
	}
}

func retryableModelError(err error) bool {
	if errors.Is(err, ErrQuota) || errors.Is(err, ErrContextOverflow) {
		return false
	}
	return errors.Is(err, ErrTransient) || errors.Is(err, ErrRateLimit) || errors.Is(err, ErrInterrupted) ||
		errors.Is(err, ErrModelIdleTimeout) || errors.Is(err, context.DeadlineExceeded)
}

func waitRetry(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return ctx.Err()
	}
}
