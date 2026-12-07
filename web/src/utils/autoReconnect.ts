export interface AutoReconnectPrefs {
  enabled: boolean;
  initialDelaySec: number;
  maxDelaySec: number;
  /** 0 means unlimited retries until manually stopped. */
  maxAttempts: number;
}

export const DEFAULT_AUTO_RECONNECT_PREFS: AutoReconnectPrefs = {
  enabled: true,
  initialDelaySec: 2,
  maxDelaySec: 15,
  maxAttempts: 0,
};

function clampInt(value: unknown, min: number, max: number, fallback: number): number {
  if (typeof value !== "number" || !Number.isFinite(value)) {
    return fallback;
  }
  return Math.max(min, Math.min(max, Math.round(value)));
}

export function sanitizeAutoReconnectPrefs(raw: unknown): AutoReconnectPrefs {
  if (!raw || typeof raw !== "object") {
    return { ...DEFAULT_AUTO_RECONNECT_PREFS };
  }
  const obj = raw as Partial<AutoReconnectPrefs>;
  const enabled =
    typeof obj.enabled === "boolean"
      ? obj.enabled
      : DEFAULT_AUTO_RECONNECT_PREFS.enabled;
  const initialDelaySec = clampInt(
    obj.initialDelaySec,
    1,
    30,
    DEFAULT_AUTO_RECONNECT_PREFS.initialDelaySec
  );
  const maxDelaySec = clampInt(
    obj.maxDelaySec,
    initialDelaySec,
    120,
    Math.max(initialDelaySec, DEFAULT_AUTO_RECONNECT_PREFS.maxDelaySec)
  );
  const maxAttempts = clampInt(
    obj.maxAttempts,
    0,
    100,
    DEFAULT_AUTO_RECONNECT_PREFS.maxAttempts
  );

  return {
    enabled,
    initialDelaySec,
    maxDelaySec,
    maxAttempts,
  };
}

export function computeReconnectDelayMs(
  attempt: number,
  prefs: AutoReconnectPrefs,
  randomFn: () => number = Math.random
): number {
  const safeAttempt = Math.max(1, Math.floor(Number.isFinite(attempt) ? attempt : 1));
  const initialDelaySec = clampInt(
    prefs.initialDelaySec,
    1,
    30,
    DEFAULT_AUTO_RECONNECT_PREFS.initialDelaySec
  );
  const maxDelaySec = clampInt(
    prefs.maxDelaySec,
    initialDelaySec,
    120,
    Math.max(initialDelaySec, DEFAULT_AUTO_RECONNECT_PREFS.maxDelaySec)
  );
  const baseSec = Math.min(
    maxDelaySec,
    initialDelaySec * Math.pow(1.6, safeAttempt - 1)
  );
  const rawRand = randomFn();
  const clampedRand = Number.isFinite(rawRand) ? Math.max(0, Math.min(1, rawRand)) : 0.5;
  const jitter = 0.85 + clampedRand * 0.3;
  return Math.max(1000, Math.round((baseSec * 1000 * jitter) / 100) * 100);
}

export function shouldAutoReconnectAttempt(
  attempt: number,
  prefs: AutoReconnectPrefs
): boolean {
  if (!prefs.enabled) {
    return false;
  }
  if (prefs.maxAttempts <= 0) {
    return true;
  }
  return attempt <= prefs.maxAttempts;
}

const NON_RETRYABLE_CODES = new Set([
  "ssh_auth_failed",
  "ssh_auth_canceled",
  "vnc_auth_required",
  "vnc_auth_failed",
]);

const NON_RETRYABLE_STATUSES = new Set([400, 401, 403, 404, 409]);

const NON_RETRYABLE_MESSAGE_TOKENS = [
  "unable to authenticate",
  "authentication challenge canceled",
  "host deleted",
  "not found",
];

export function isRetryableSessionError(err: unknown): boolean {
  if (!err || typeof err !== "object") {
    return true;
  }
  const obj = err as { status?: unknown; code?: unknown; message?: unknown };
  if (typeof obj.code === "string" && NON_RETRYABLE_CODES.has(obj.code)) {
    return false;
  }
  if (typeof obj.status === "number" && NON_RETRYABLE_STATUSES.has(obj.status)) {
    return false;
  }
  if (typeof obj.message === "string") {
    const lower = obj.message.toLowerCase();
    for (const token of NON_RETRYABLE_MESSAGE_TOKENS) {
      if (lower.includes(token)) {
        return false;
      }
    }
  }
  return true;
}

const NON_RETRYABLE_SSH_REASONS = new Set([
  "clean_exit",
  "user_closed",
  "host_deleted",
  "server_shutdown",
  "detached_expired",
]);

const RETRYABLE_SSH_REASONS = new Set([
  "keepalive_timeout",
  "remote_terminated",
  "transport_closed",
]);

export function isRetryableSshDisconnect(
  reason?: string,
  retryable?: boolean,
  state?: string
): boolean {
  if (typeof retryable === "boolean") {
    return retryable;
  }
  if (reason) {
    if (NON_RETRYABLE_SSH_REASONS.has(reason)) {
      return false;
    }
    if (RETRYABLE_SSH_REASONS.has(reason)) {
      return true;
    }
  }
  return state === "error";
}
