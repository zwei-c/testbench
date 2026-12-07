import assert from "node:assert/strict";
import test from "node:test";
import {
  DEFAULT_AUTO_RECONNECT_PREFS,
  computeReconnectDelayMs,
  isRetryableSessionError,
  isRetryableSshDisconnect,
  sanitizeAutoReconnectPrefs,
  shouldAutoReconnectAttempt,
} from "./autoReconnect.ts";

test("sanitizeAutoReconnectPrefs defaults to enabled with unlimited retries", () => {
  assert.deepEqual(sanitizeAutoReconnectPrefs(null), DEFAULT_AUTO_RECONNECT_PREFS);
  assert.deepEqual(
    sanitizeAutoReconnectPrefs({
      enabled: false,
      initialDelaySec: 0,
      maxDelaySec: 1,
      maxAttempts: 999,
    }),
    {
      enabled: false,
      initialDelaySec: 1,
      maxDelaySec: 1,
      maxAttempts: 100,
    }
  );
  assert.equal(
    sanitizeAutoReconnectPrefs({ initialDelaySec: 10, maxDelaySec: 4 }).maxDelaySec,
    10
  );
});

test("computeReconnectDelayMs applies exponential backoff, jitter bounds, and caps", () => {
  const prefs = { ...DEFAULT_AUTO_RECONNECT_PREFS, initialDelaySec: 2, maxDelaySec: 15 };
  assert.equal(computeReconnectDelayMs(1, prefs, () => 0), 1700);
  assert.equal(computeReconnectDelayMs(1, prefs, () => 1), 2300);
  // Attempt 10 hits maxDelaySec=15 before jitter (15*0.85=12.75 -> 12800ms, 15*1.15=17.25 -> 17300ms)
  assert.equal(computeReconnectDelayMs(10, prefs, () => 0), 12800);
  assert.equal(computeReconnectDelayMs(10, prefs, () => 1), 17300);
  // Minimum floor of 1000ms even if initialDelaySec is 1 and randomFn is 0
  assert.equal(
    computeReconnectDelayMs(1, { ...prefs, initialDelaySec: 1 }, () => 0),
    1000
  );
});

test("shouldAutoReconnectAttempt honors disabled, unlimited (0), and capped limits", () => {
  assert.equal(
    shouldAutoReconnectAttempt(1, { ...DEFAULT_AUTO_RECONNECT_PREFS, enabled: false }),
    false
  );
  assert.equal(
    shouldAutoReconnectAttempt(500, { ...DEFAULT_AUTO_RECONNECT_PREFS, maxAttempts: 0 }),
    true
  );
  assert.equal(
    shouldAutoReconnectAttempt(10, { ...DEFAULT_AUTO_RECONNECT_PREFS, maxAttempts: 10 }),
    true
  );
  assert.equal(
    shouldAutoReconnectAttempt(11, { ...DEFAULT_AUTO_RECONNECT_PREFS, maxAttempts: 10 }),
    false
  );
});

test("isRetryableSessionError rejects auth, validation, and missing host errors", () => {
  assert.equal(
    isRetryableSessionError({ status: 401, code: "ssh_auth_failed", message: "auth failed" }),
    false
  );
  assert.equal(
    isRetryableSessionError({ status: 401, code: "ssh_auth_canceled", message: "canceled" }),
    false
  );
  assert.equal(
    isRetryableSessionError({ status: 401, code: "vnc_auth_required", message: "password needed" }),
    false
  );
  assert.equal(isRetryableSessionError({ status: 404, message: "host not found" }), false);
  assert.equal(
    isRetryableSessionError({ message: "ssh: handshake failed: ssh: unable to authenticate" }),
    false
  );
  assert.equal(
    isRetryableSessionError({ status: 502, message: "dial tcp 10.0.0.1:22: connection refused" }),
    true
  );
  assert.equal(isRetryableSessionError(new Error("i/o timeout")), true);
});

test("isRetryableSshDisconnect uses retryable flag, reason, and state fallback", () => {
  assert.equal(isRetryableSshDisconnect("clean_exit", false, "disconnected"), false);
  assert.equal(isRetryableSshDisconnect("user_closed", undefined, "disconnected"), false);
  assert.equal(isRetryableSshDisconnect("host_deleted", undefined, "error"), false);
  assert.equal(isRetryableSshDisconnect("keepalive_timeout", undefined, "error"), true);
  assert.equal(isRetryableSshDisconnect("transport_closed", true, "error"), true);
  assert.equal(isRetryableSshDisconnect(undefined, undefined, "disconnected"), false);
  assert.equal(isRetryableSshDisconnect(undefined, undefined, "error"), true);
});
