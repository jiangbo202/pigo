package extensions

import (
	"testing"

	"github.com/jiangbo202/pigo/internal/resources"
)

func TestReviewReadyUsesPackageThreshold(t *testing.T) {
	e := Extension{Manifest: Manifest{SessionReview: true}, Item: resources.Item{AutoStart: true}}
	if e.ReviewReady(0) || !e.ReviewReady(1) {
		t.Fatal("a package with no minimum should be eligible after its first successful turn")
	}
	e.ReviewMinTurns = 5
	if e.ReviewReady(4) || !e.ReviewReady(5) {
		t.Fatal("host ignored the package's minimum turn count")
	}
	e.Item.AutoStart = false
	if e.ReviewReady(5) {
		t.Fatal("an inactive package should never be eligible")
	}
}
