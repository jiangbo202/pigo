package streamhttp

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/jiangbo202/pigo/internal/model"
)

func doWithIdleTimeout(client *http.Client, request *http.Request, timeout time.Duration) (*http.Response, error) {
	if timeout <= 0 {
		return client.Do(request)
	}
	ctx, cancel := context.WithCancelCause(request.Context())
	expire := func() { cancel(model.ErrModelIdleTimeout) }
	timer := time.AfterFunc(timeout, expire)
	response, err := client.Do(request.WithContext(ctx))
	if !timer.Stop() {
		expire()
	}
	if errors.Is(context.Cause(ctx), model.ErrModelIdleTimeout) {
		if response != nil {
			response.Body.Close()
		}
		return nil, model.ErrModelIdleTimeout
	}
	if err != nil {
		cancel(nil)
		return nil, err
	}
	response.Body = &idleBody{ReadCloser: response.Body, ctx: ctx, cancel: cancel, timeout: timeout}
	return response, nil
}

type idleBody struct {
	io.ReadCloser
	ctx     context.Context
	cancel  context.CancelCauseFunc
	timeout time.Duration
}

func (b *idleBody) Read(data []byte) (int, error) {
	expire := func() { b.cancel(model.ErrModelIdleTimeout) }
	timer := time.AfterFunc(b.timeout, expire)
	n, err := b.ReadCloser.Read(data)
	if !timer.Stop() {
		expire()
	}
	if errors.Is(context.Cause(b.ctx), model.ErrModelIdleTimeout) {
		return n, model.ErrModelIdleTimeout
	}
	return n, err
}

func (b *idleBody) Close() error {
	b.cancel(nil)
	return b.ReadCloser.Close()
}
