package streamhttp

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"strconv"
	"syscall"
	"time"

	"github.com/jiangbo202/pigo/internal/model"
)

const maxAttempts = 3

func ClientWithoutRedirect(client *http.Client) *http.Client {
	clientCopy := *client
	clientCopy.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &clientCopy
}

func transportCategory(err error) string {
	var dns *net.DNSError
	var record tls.RecordHeaderError
	var certificate *tls.CertificateVerificationError
	var unknown x509.UnknownAuthorityError
	var op *net.OpError
	var timeout net.Error
	switch {
	case errors.As(err, &dns):
		return "DNS lookup failed"
	case errors.As(err, &certificate), errors.As(err, &record), errors.As(err, &unknown):
		return "TLS handshake or certificate failed"
	case errors.As(err, &op) && op.Op == "proxyconnect":
		return "proxy connection failed"
	case errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.EPIPE):
		return "connection reset"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection refused"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "connection closed before response"
	case errors.As(err, &timeout) && timeout.Timeout():
		return "network timeout"
	default:
		return "failed before response headers"
	}
}
func Send(ctx context.Context, client *http.Client, endpoint string, headers http.Header, body []byte) (*http.Response, error) {
	idle, managed := model.ManagedHTTPRetry(ctx)
	for attempt := 1; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return nil, fmt.Errorf("%w: cannot create HTTP request", model.ErrRemote)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "text/event-stream")
		for name, values := range headers {
			req.Header[name] = values
		}
		resp, err := doWithIdleTimeout(client, req, idle)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if errors.Is(err, model.ErrModelIdleTimeout) {
				return nil, err
			}
			failure := fmt.Errorf("%w: HTTP transport error (%s)", model.ErrRemote, transportCategory(err))
			var temporary net.Error
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) ||
				(errors.As(err, &temporary) && temporary.Timeout()) {
				return nil, fmt.Errorf("%w (%w)", failure, model.ErrTransient)
			}
			return nil, failure
		}
		status := resp.StatusCode
		if status == http.StatusOK {
			mediaType, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
			if err == nil && mediaType == "text/event-stream" {
				return resp, nil
			}
			resp.Body.Close()
			return nil, fmt.Errorf("%w: expected text/event-stream", model.ErrProtocol)
		}

		failure := httpError(status)
		// Inspect only a bounded structured error and never surface provider text.
		if status == http.StatusBadRequest || status == http.StatusRequestEntityTooLarge || status == http.StatusUnprocessableEntity || status == http.StatusTooManyRequests {
			var payload struct{ Error json.RawMessage }
			if json.NewDecoder(io.LimitReader(resp.Body, 32<<10)).Decode(&payload) == nil {
				category := ClassifyStreamError(payload.Error)
				switch {
				case status != http.StatusTooManyRequests && errors.Is(category, model.ErrContextOverflow):
					failure = fmt.Errorf("%w (HTTP %d)", model.ErrContextOverflow, status)
				case status == http.StatusTooManyRequests && errors.Is(category, model.ErrQuota):
					failure = fmt.Errorf("%w: %w", failure, model.ErrQuota)
				}
			}
		}
		resp.Body.Close()
		if !retryable(status) || errors.Is(failure, model.ErrQuota) {
			return nil, failure
		}
		after := retryAfter(resp.Header.Get("Retry-After"))
		if managed {
			return nil, &model.RetryAfterError{Err: fmt.Errorf("%w (%w)", failure, model.ErrTransient), After: after}
		}
		if attempt == maxAttempts {
			return nil, failure
		}
		delay := max(time.Duration(attempt)*100*time.Millisecond, after)
		if err := wait(ctx, delay); err != nil {
			return nil, err
		}
	}
}

func httpError(status int) error {
	category := model.ErrRemote
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		category = model.ErrAuthentication
	case http.StatusTooManyRequests:
		category = model.ErrRateLimit
	}
	return fmt.Errorf("%w (HTTP %d)", category, status)
}

func retryable(status int) bool {
	switch status {
	case http.StatusRequestTimeout, http.StatusTooManyRequests, http.StatusInternalServerError,
		http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout, 529:
		return true
	default:
		return false
	}
}

func retryAfter(value string) time.Duration {
	if seconds, err := strconv.ParseUint(value, 10, 64); err == nil {
		const maxSeconds = uint64((1<<63 - 1) / time.Second)
		return time.Duration(min(seconds, maxSeconds)) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil {
		return time.Until(at)
	}
	return 0
}

func wait(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
