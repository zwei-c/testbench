import assert from "node:assert/strict";
import test from "node:test";
import { installMouseProtocolGuard } from "./terminalMouse.ts";
import type { MouseProtocolState } from "./terminalMouse.ts";

class FakeMouseService {
  readonly _protocols = {
    NONE: { events: 0 },
    VT200: { events: 19 },
    DRAG: { events: 23 },
    ANY: { events: 31 },
  } as Record<string, { events: number }>;
  _activeProtocol = "NONE";
  protocolEvents: number[] = [];

  get activeProtocol(): string {
    return this._activeProtocol;
  }

  set activeProtocol(next: string) {
    if (!(next in this._protocols)) {
      throw new Error(`unknown protocol "${next}"`);
    }
    this._activeProtocol = next;
    this.protocolEvents.push(this._protocols[next].events);
  }

  get areMouseEventsActive(): boolean {
    return this._protocols[this._activeProtocol].events !== 0;
  }
}

test("installMouseProtocolGuard passes through app requests when not suppressed", () => {
  const service = new FakeMouseService();
  const states: MouseProtocolState[] = [];
  const guard = installMouseProtocolGuard(service, (state) => states.push(state));
  assert.ok(guard);

  service.activeProtocol = "ANY";
  assert.equal(service.areMouseEventsActive, true);
  assert.equal(service.activeProtocol, "ANY");
  assert.deepEqual(guard.requestedProtocol, "ANY");
  assert.deepEqual(guard.suppressed, false);
  assert.deepEqual(states, [
    { requestedProtocol: "ANY", suppressed: false },
  ]);
});

test("setSuppressed forces NONE and restores the app-requested protocol", () => {
  const service = new FakeMouseService();
  const guard = installMouseProtocolGuard(service);
  assert.ok(guard);

  service.activeProtocol = "DRAG";
  assert.equal(guard.setSuppressed(true), true);
  assert.equal(service.areMouseEventsActive, false);
  assert.equal(service._activeProtocol, "NONE");
  assert.equal(guard.requestedProtocol, "DRAG");
  assert.equal(guard.suppressed, true);

  // The application changes its request while suppressed; it stays suppressed.
  service.activeProtocol = "ANY";
  assert.equal(service.areMouseEventsActive, false);
  assert.equal(service._activeProtocol, "NONE");
  assert.equal(guard.requestedProtocol, "ANY");
  assert.equal(guard.suppressed, true);

  assert.equal(guard.setSuppressed(false), true);
  assert.equal(service.areMouseEventsActive, true);
  assert.equal(service._activeProtocol, "ANY");
  assert.equal(guard.suppressed, false);
  assert.deepEqual(service.protocolEvents, [23, 0, 31]);
});

test("application releasing the mouse ends the override", () => {
  const service = new FakeMouseService();
  const guard = installMouseProtocolGuard(service);
  assert.ok(guard);

  service.activeProtocol = "VT200";
  guard.setSuppressed(true);
  service.activeProtocol = "NONE";

  assert.equal(guard.requestedProtocol, "NONE");
  assert.equal(guard.suppressed, false);
  assert.equal(service.areMouseEventsActive, false);

  // A subsequent app request is no longer blocked.
  service.activeProtocol = "VT200";
  assert.equal(service.areMouseEventsActive, true);
});

test("setSuppressed is a no-op when the app is not capturing the mouse", () => {
  const service = new FakeMouseService();
  const guard = installMouseProtocolGuard(service);
  assert.ok(guard);

  assert.equal(guard.setSuppressed(true), false);
  assert.equal(guard.suppressed, false);
  assert.equal(service._activeProtocol, "NONE");
});

test("unknown protocols still throw and leave the guard state untouched", () => {
  const service = new FakeMouseService();
  const guard = installMouseProtocolGuard(service);
  assert.ok(guard);

  assert.throws(() => {
    service.activeProtocol = "BOGUS";
  }, /unknown protocol/);
  assert.equal(guard.requestedProtocol, "NONE");
  assert.equal(service._activeProtocol, "NONE");
});
