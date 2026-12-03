package model

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

type retryFixture func(context.Context, Request, func(string) error) (Result, error)

func (f retryFixture) Stream(ctx context.Context, _ string, req Request, onText func(string) error) (Result, error) {
	return f(ctx, req, onText)
}

func TestRetryClient(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		output bool
		cancel bool
		want   int
	}{
		{name: "three additional attempts", err: ErrTransient, want: 4},
		{name: "no duplicate partial output", err: ErrInterrupted, output: true, want: 1},
		{name: "quota is terminal", err: errors.Join(ErrRateLimit, ErrQuota), want: 1},
		{name: "overflow uses separate recovery", err: ErrContextOverflow, want: 1},
		{name: "honor long Retry-After by stopping", err: &RetryAfterError{Err: ErrRateLimit, After: 61 * time.Second}, want: 1},
		{name: "cancel during backoff", err: ErrModelIdleTimeout, cancel: true, want: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			attempts := 0
			var delays []time.Duration
			client := RetryClient{
				MaxRetries: 3, BaseDelay: time.Millisecond,
				Notify: func(_ context.Context, attempt int, delay time.Duration, _ error) error {
					if attempt != len(delays)+1 {
						t.Fatalf("retry number = %d", attempt)
					}
					delays = append(delays, delay)
					if tc.cancel {
						cancel()
					}
					return nil
				},
				Client: retryFixture(func(_ context.Context, _ Request, onText func(string) error) (Result, error) {
					attempts++
					if tc.output {
						_ = onText("partial")
					}
					return Result{}, tc.err
				}),
			}
			_, err := client.Stream(ctx, "", Request{}, func(string) error { return nil })
			want := tc.err
			if tc.cancel {
				want = context.Canceled
			}
			if attempts != tc.want || !errors.Is(err, want) {
				t.Fatalf("attempts = %d, error = %v; want %d, %v", attempts, err, tc.want, want)
			}
			if tc.want == 4 && !reflect.DeepEqual(delays, []time.Duration{time.Millisecond, 2 * time.Millisecond, 4 * time.Millisecond}) {
				t.Fatalf("retry delays = %v", delays)
			}
		})
	}
}
