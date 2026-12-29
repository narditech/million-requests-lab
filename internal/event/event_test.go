package event

import "testing"

func TestSeqIsTheInverseOfID(t *testing.T) {
	for _, n := range []int{0, 7, 999_999, 1_000_000} {
		if got, err := Seq("run-a", ID("run-a", n)); err != nil || got != n {
			t.Errorf("Seq(ID(%d)) = %d, %v", n, got, err)
		}
	}
	for _, id := range []string{"run-b-000000001", "run-a-x", "run-a--01", ""} {
		if _, err := Seq("run-a", id); err == nil {
			t.Errorf("Seq accepted %q", id)
		}
	}
}
