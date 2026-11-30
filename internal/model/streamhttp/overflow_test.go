package streamhttp

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jiangbo202/pigo/internal/model"
)

func TestSendClassifiesContextOverflowWithoutExposingProviderBody(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want error
	}{
		{name: "explicit code", body: `{"error":{"code":"context_length_exceeded","message":"private fixture"}}`, want: model.ErrContextOverflow},
		{name: "messages error", body: `{"error":{"type":"invalid_request_error","message":"Prompt is too long: private fixture"}}`, want: model.ErrContextOverflow},
		{name: "other bad request", body: `{"error":{"message":"private fixture"}}`, want: model.ErrRemote},
		{name: "oversized body", body: strings.Repeat(" ", 33<<10) + `{"error":{"code":"context_length_exceeded"}}`, want: model.ErrRemote},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			_, err := Send(t.Context(), server.Client(), server.URL, nil, []byte(`{}`))
			if !errors.Is(err, tc.want) || strings.Contains(err.Error(), "private fixture") {
				t.Fatalf("got %v, want %v without provider text", err, tc.want)
			}
		})
	}
}
