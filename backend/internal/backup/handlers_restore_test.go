package backup

import (
	"context"
	"testing"
	"time"
)

// The work of a confirmed Restore outlives its request, and never the transfer
// bound counted from the request's start (#408).
func TestTheWorkOfARestoreOutlivesTheClientAndNeverTheTransferBound(t *testing.T) {
	// The request's deadline was set when it started, a while ago.
	deadline := time.Now().Add(TransferHandlerBound - 2*time.Minute)
	request, leave := context.WithDeadline(context.Background(), deadline)
	work, cancel := outlivingTheClient(request)
	defer cancel()
	leave()
	if err := work.Err(); err != nil {
		t.Errorf("the client left and the work ended: %v", err)
	}
	if got, ok := work.Deadline(); !ok || !got.Equal(deadline) {
		t.Errorf("deadline = %v (%t), want the request's %v", got, ok, deadline)
	}

	// With none to keep, it is still bounded.
	work, cancel = outlivingTheClient(context.Background())
	defer cancel()
	if got, ok := work.Deadline(); !ok || time.Until(got) > TransferHandlerBound {
		t.Errorf("deadline = %v (%t), want one within TransferHandlerBound", got, ok)
	}
}
