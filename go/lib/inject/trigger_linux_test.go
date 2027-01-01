package inject

import (
	"errors"
	"syscall"
	"testing"
)

func TestRCMTriggerResult(t *testing.T) {
	if err := rcmTriggerResult(2, 0, 0); err != nil {
		t.Fatalf("a pending trigger is not a confirmed failure: %v", err)
	}
	if err := rcmTriggerResult(1, 0, 0); err != nil {
		t.Fatalf("disconnect during trigger: %v", err)
	}
	if err := rcmTriggerResult(0, 0, 0); err == nil {
		t.Fatal("an unexpected USB response should still fail")
	}
	if err := rcmTriggerResult(-int(syscall.EACCES), 0, 0); !errors.Is(err, syscall.EACCES) {
		t.Fatalf("USB access failure should be preserved: %v", err)
	}
}
