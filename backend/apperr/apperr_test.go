package apperr

import (
	"errors"
	"testing"
)

func TestWithRefs(t *testing.T) {
	cause := errors.New("constraint")
	base := Wrap(InUse, "delete blocked", cause)
	err := WithRefs(base, []string{"a", "b"})
	if !Is(err, InUse) || !errors.Is(err, cause) {
		t.Fatalf("domain error was not preserved: %v", err)
	}
	if len(err.Refs) != 2 || err.Refs[0] != "a" || err.Refs[1] != "b" {
		t.Fatalf("refs = %v", err.Refs)
	}
	if len(base.Refs) != 0 {
		t.Fatal("WithRefs must not mutate the original error")
	}
}
