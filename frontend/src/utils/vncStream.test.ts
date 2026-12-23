import assert from "node:assert/strict";
import test from "node:test";
import { registerHooks } from "node:module";

const runtimeStub = `data:text/javascript,export function Stream(name){const s=globalThis.__vncFake.create(name);return s;}`;

registerHooks({
  resolve(specifier, context, nextResolve) {
    if (specifier === "@wailsio/runtime") {
      return { url: runtimeStub, shortCircuit: true };
    }
    if (specifier.endsWith(".js")) {
      try {
        return nextResolve(specifier.replace(/\.js$/, ".ts"), context);
      } catch {
        // Fall through.
      }
    }
    try {
      return nextResolve(specifier, context);
    } catch (err) {
      if (
        (specifier.startsWith("./") || specifier.startsWith("../")) &&
        !/\.[a-z]+$/i.test(specifier)
      ) {
        return nextResolve(`${specifier}.ts`, context);
      }
      throw err;
    }
  },
});

class FakeSocket {
  readyState = 1;
  binaryType = "arraybuffer";
  protocol = "";
  sent: Uint8Array[] = [];
  onopen: ((ev: Event) => void) | null = null;
  onmessage: ((ev: MessageEvent) => void) | null = null;
  onerror: ((ev: Event) => void) | null = null;
  onclose: ((ev: CloseEvent) => void) | null = null;
  send(data: ArrayBuffer | ArrayBufferView | string) {
    this.sent.push(new Uint8Array(data as ArrayBuffer));
  }
  close() {
    this.readyState = 3;
  }
  emit(data: Uint8Array) {
    this.onmessage?.({ data: data.buffer.slice(data.byteOffset, data.byteOffset + data.byteLength) } as MessageEvent);
  }
  open() {
    this.onopen?.(new Event("open"));
  }
}

const fake = {
  socket: null as FakeSocket | null,
  create(_name: string) {
    this.socket = new FakeSocket();
    return this.socket;
  },
};
(globalThis as unknown as { __vncFake: typeof fake }).__vncFake = fake;

const {
  TERMINAL_FRAME_CONTROL,
  encodeTerminalControl,
} = await import("./terminalFrames.ts");
const { VncStreamChannel } = await import("./vncStream.ts");

test("VncStreamChannel sends attach and resolves on ready", async () => {
  const channel = new VncStreamChannel("session-1");
  const socket = fake.socket!;
  assert.equal(socket.sent.length, 0, "must not send while CONNECTING");
  socket.open();
  assert.equal(socket.sent.length, 1);
  assert.equal(socket.sent[0][0], TERMINAL_FRAME_CONTROL);
  const attach = JSON.parse(new TextDecoder().decode(socket.sent[0].subarray(1)));
  assert.deepEqual(attach, { type: "attach", session_id: "session-1" });

  socket.emit(encodeTerminalControl({ type: "ready", session_id: "session-1" }));
  await channel.ready;
  assert.equal(channel.readyState, WebSocket.OPEN);

  const received: number[][] = [];
  socket.emit(new Uint8Array([1, 2, 3]));
  channel.onmessage = (event) => {
    received.push(Array.from(new Uint8Array(event.data as ArrayBuffer)));
  };
  await Promise.resolve();
  assert.deepEqual(received, [[1, 2, 3]]);
  channel.close();
});

test("VncStreamChannel rejects ready when the handshake reports an error", async () => {
  const channel = new VncStreamChannel("session-2");
  fake.socket!.open();
  fake.socket!.emit(
    encodeTerminalControl({ type: "error", message: "session expired" })
  );
  await assert.rejects(channel.ready, /session expired/);
});
