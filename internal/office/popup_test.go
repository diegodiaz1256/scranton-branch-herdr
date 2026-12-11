package office

import (
	"errors"
	"os"
	"testing"

	"scranton-branch-herdr/internal/herdr"
	"scranton-branch-herdr/internal/hive"
)

// The review popup opens once per new request; a busy UI retries on the
// next pass; no request, no popup.
func TestPopHireReview(t *testing.T) {
	h, _ := testHive(t)
	opened, busy := 0, true
	HireReviewPopup = func(*herdr.Client, *hive.Hive) error {
		if busy {
			return errors.New("ui_busy")
		}
		opened++
		return nil
	}
	defer func() { HireReviewPopup = nil }()
	c := &herdr.Client{}
	if PopHireReview(c, h) {
		t.Fatal("popup with no request")
	}
	queue := func(name string) {
		_ = os.MkdirAll(pendingDir(h), 0o755)
		_ = hive.WriteJSONAtomic(pendingPath(h, name), PendingHire{HireRequest: HireRequest{Name: name, Role: "qa"}, From: "god"})
	}
	queue("pam")
	if PopHireReview(c, h) || opened != 0 {
		t.Fatal("busy UI counted as shown")
	}
	busy = false
	if !PopHireReview(c, h) || opened != 1 {
		t.Fatal("not opened")
	}
	if PopHireReview(c, h) || opened != 1 {
		t.Fatal("opened twice for the same request")
	}
	queue("rex")
	if !PopHireReview(c, h) || opened != 2 {
		t.Fatal("new request: no popup")
	}
	if len(PendingHires(h)) != 2 {
		t.Fatal("the popup marker is not a request")
	}
}
