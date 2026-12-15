package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	appSSH "testbench/internal/ssh"
)

type fakeTransferMaintenance struct {
	cancelHostAndWait func(string) error
	unblockHost       func(string)
	pauseAndCancelAll func() (func(), error)
	reset             func()
}

func (f *fakeTransferMaintenance) CancelHostAndWait(hostID string) error {
	if f.cancelHostAndWait != nil {
		return f.cancelHostAndWait(hostID)
	}
	return nil
}

func (f *fakeTransferMaintenance) UnblockHost(hostID string) {
	if f.unblockHost != nil {
		f.unblockHost(hostID)
	}
}

func (f *fakeTransferMaintenance) PauseAndCancelAll() (func(), error) {
	if f.pauseAndCancelAll != nil {
		return f.pauseAndCancelAll()
	}
	return func() {}, nil
}

func (f *fakeTransferMaintenance) Reset() {
	if f.reset != nil {
		f.reset()
	}
}

func TestDeleteHostClearsTransferDeletionBlock(t *testing.T) {
	env := setupHTTPTestServer(t)

	req := httptest.NewRequest(http.MethodDelete, "/api/hosts/"+env.hostID, nil)
	rec := httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d, body=%s", rec.Code, rec.Body.String())
	}

	// The deleted host ID must not remain blocked, otherwise restoring the
	// same ID from a backup would be rejected until restart.
	_, err := env.srv.transferMgr.PlanTransfer(context.Background(), appSSH.TransferRequest{
		SourceHostID: env.hostID,
		DestHostID:   env.hostID,
		Items:        []appSSH.TransferItem{{Path: "/a.txt"}},
	})
	if errors.Is(err, appSSH.ErrTransferHostDeleting) {
		t.Fatalf("deleted host ID is still admission-blocked: %v", err)
	}
}

func TestDeleteHostAbortsWhenTransferCleanupTimesOut(t *testing.T) {
	env := setupHTTPTestServer(t)

	unblocked := false
	env.srv.transferMaintenance = &fakeTransferMaintenance{
		cancelHostAndWait: func(string) error { return appSSH.ErrTransferCleanupTimeout },
		unblockHost:       func(string) { unblocked = true },
	}

	req := httptest.NewRequest(http.MethodDelete, "/api/hosts/"+env.hostID, nil)
	rec := httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("delete status = %d, want 503, body=%s", rec.Code, rec.Body.String())
	}
	if !unblocked {
		t.Fatal("expected handler to release the deletion block after abort")
	}
	if _, err := env.srv.store.GetHost(context.Background(), env.hostID); err != nil {
		t.Fatalf("host must not be deleted when cleanup times out: %v", err)
	}
}
