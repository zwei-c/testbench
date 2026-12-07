package ssh

import (
	"errors"
	"fmt"
	"testing"
)

func TestIsRetryableDisconnectReason(t *testing.T) {
	retryable := []DisconnectReason{
		ReasonKeepaliveTimeout,
		ReasonRemoteTerminated,
		ReasonTransportClosed,
	}
	for _, r := range retryable {
		if !IsRetryableDisconnectReason(r) {
			t.Errorf("expected reason %q to be retryable", r)
		}
	}

	nonRetryable := []DisconnectReason{
		ReasonCleanExit,
		ReasonUserClosed,
		ReasonHostDeleted,
		ReasonServerShutdown,
		ReasonDetachedExpired,
		DisconnectReason("unknown"),
	}
	for _, r := range nonRetryable {
		if IsRetryableDisconnectReason(r) {
			t.Errorf("expected reason %q to be non-retryable", r)
		}
	}
}

func TestClassifyDialErrorCode(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{name: "nil", err: nil, want: ""},
		{name: "2fa canceled", err: fmt.Errorf("wrap: %w", ErrAuthChallengeCanceled), want: "ssh_auth_canceled"},
		{name: "unable to authenticate", err: errors.New("ssh: handshake failed: ssh: unable to authenticate, attempted methods [none password], no supported methods remain"), want: "ssh_auth_failed"},
		{name: "permission denied", err: errors.New("Permission denied (publickey)"), want: "ssh_auth_failed"},
		{name: "decrypt error", err: errors.New("decrypt ssh private key: cipher: message authentication failed"), want: "ssh_auth_failed"},
		{name: "connection refused", err: errors.New("dial tcp 10.0.0.1:22: connect: connection refused"), want: ""},
		{name: "io timeout", err: errors.New("dial tcp 10.0.0.1:22: i/o timeout"), want: ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyDialErrorCode(tc.err)
			if got != tc.want {
				t.Fatalf("ClassifyDialErrorCode(%v) = %q, want %q", tc.err, got, tc.want)
			}
		})
	}
}
