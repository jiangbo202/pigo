package model

import (
	"context"
	"strings"
	"testing"
)

type stubClient struct{}

func (stubClient) Stream(context.Context, string, Request, func(string) error) (Result, error) {
	panic("registry should not call the model")
}

func TestRegistry(t *testing.T) {
	first := Provider{
		ID: "first", Protocol: "test", Credential: "FIRST_KEY", Client: stubClient{},
		Models: []Metadata{{ID: "example", ContextTokens: 100, MaxOutputTokens: 10}},
	}
	second := first
	second.ID, second.Credential = "second", "SECOND_KEY"
	registry, err := NewRegistry(first, second)
	if err != nil {
		t.Fatal(err)
	}
	result, err := registry.Lookup("second/example")
	if err != nil || result.Credential != "SECOND_KEY" || result.Model != second.Models[0] {
		t.Fatalf("lookup = %+v, error = %v", result, err)
	}
	if _, err := NewRegistry(first, first); err == nil || !strings.Contains(err.Error(), "duplicate provider") {
		t.Errorf("duplicate provider error = %v", err)
	}
}
