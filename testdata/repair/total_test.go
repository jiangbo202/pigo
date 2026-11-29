package repair

import "testing"

func TestTotal(t *testing.T) {
	if got := Total(7, 3); got != 10 {
		t.Errorf("Total(7, 3) = %d, want 10", got)
	}
}
