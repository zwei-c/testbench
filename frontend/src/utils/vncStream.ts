import { Stream, type WailsSocket } from "@wailsio/runtime";
import { encodeTerminalControl } from "./terminalFrames";

const decoder = new TextDecoder();

/**
 * WebSocket-like raw channel for noVNC over the fixed Wails "vnc" GoStream.
 *
 * The channel performs an attach handshake first: it sends an attach control
 * frame with the VNC session id, waits for the Go side's ready control frame,
 * then exposes raw RFB bytes to noVNC. RFB bytes that arrive before noVNC
 * attaches its message handler are buffered and replayed.
 */
export class VncStreamChannel {
  private socket: WailsSocket | WebSocket;
  private readonly sessionId: string;
  private attachSent = false;
  private readySeen = false;
  private readySettled = false;
  private resolveReady!: () => void;
  private rejectReady!: (reason: Error) => void;
  private early: ArrayBuffer[] = [];
  private _onopen: ((ev: Event) => void) | null = null;
  private _onmessage: ((ev: MessageEvent) => void) | null = null;
  private _onerror: ((ev: Event) => void) | null = null;
  private _onclose: ((ev: CloseEvent) => void) | null = null;
  private _binaryType: "arraybuffer" | "blob" = "arraybuffer";
  readonly protocol = "";
  ready: Promise<void>;

  constructor(sessionId: string) {
    this.sessionId = sessionId;
    this.ready = new Promise<void>((resolve, reject) => {
      this.resolveReady = resolve;
      this.rejectReady = reject;
    });
    this.socket = Stream("vnc");
    this.socket.binaryType = "arraybuffer";
    this.socket.onopen = () => {
      if (!this.attachSent) {
        this.attachSent = true;
        // WailsSocket.send throws while CONNECTING, so the attach frame must be
        // sent once the runtime reports the stream open.
        this.socket.send(
          encodeTerminalControl({
            type: "attach",
            session_id: this.sessionId,
          })
        );
      }
      if (this.readySeen) {
        this._onopen?.(new Event("open"));
      }
    };
    this.socket.onmessage = (event) => this.handleMessage(event.data);
    this.socket.onclose = (event) => this.handleClose(event);
    this.socket.onerror = (event) => this.fail(new Error("VNC 串流連線失敗"), event);
  }

  get binaryType(): "arraybuffer" | "blob" {
    return this._binaryType;
  }

  set binaryType(value: "arraybuffer" | "blob") {
    this._binaryType = value;
    this.socket.binaryType = value;
  }

  get onopen(): ((ev: Event) => void) | null {
    return this._onopen;
  }

  set onopen(handler: ((ev: Event) => void) | null) {
    this._onopen = handler;
  }

  get onmessage(): ((ev: MessageEvent) => void) | null {
    return this._onmessage;
  }

  set onmessage(handler: ((ev: MessageEvent) => void) | null) {
    this._onmessage = handler;
    this.flushEarly();
  }

  get onerror(): ((ev: Event) => void) | null {
    return this._onerror;
  }

  set onerror(handler: ((ev: Event) => void) | null) {
    this._onerror = handler;
  }

  get onclose(): ((ev: CloseEvent) => void) | null {
    return this._onclose;
  }

  set onclose(handler: ((ev: CloseEvent) => void) | null) {
    this._onclose = handler;
  }

  get readyState(): number {
    if (this.readySeen) {
      if (this.socket.readyState === WebSocket.OPEN) return WebSocket.OPEN;
      if (this.socket.readyState === WebSocket.CLOSING) return WebSocket.CLOSING;
      if (this.socket.readyState === WebSocket.CLOSED) return WebSocket.CLOSED;
    }
    return this.socket.readyState;
  }

  send(data: ArrayBuffer | ArrayBufferView | string): void {
    this.socket.send(data as never);
  }

  close(): void {
    this.socket.close();
  }

  private fail(error: Error, event?: Event): void {
    if (!this.readySettled) {
      this.readySettled = true;
      this.rejectReady(error);
    }
    if (event && this._onerror) {
      this._onerror(event);
    }
  }

  private handleMessage(raw: unknown): void {
    let buffer: ArrayBuffer;
    if (raw instanceof ArrayBuffer) {
      buffer = raw;
    } else if (ArrayBuffer.isView(raw)) {
      buffer = raw.buffer.slice(raw.byteOffset, raw.byteOffset + raw.byteLength) as ArrayBuffer;
    } else {
      return;
    }
    if (!this.readySeen) {
      const bytes = new Uint8Array(buffer);
      if (bytes.length === 0) return;
      if (bytes[0] !== 1) {
        this.fail(new Error("VNC 串流握手回應格式錯誤"));
        return;
      }
      try {
        const message = JSON.parse(decoder.decode(bytes.subarray(1))) as {
          type?: string;
          message?: string;
        };
        if (message.type === "ready") {
          this.readySeen = true;
          if (!this.readySettled) {
            this.readySettled = true;
            this.resolveReady();
          }
          if (this.socket.readyState === WebSocket.OPEN) {
            this._onopen?.(new Event("open"));
          }
          return;
        }
        this.fail(new Error(message.message || "VNC 串流握手失敗"));
        return;
      } catch {
        this.fail(new Error("VNC 串流握手回應無法解析"));
        return;
      }
    }
    if (this._onmessage) {
      this._onmessage(new MessageEvent("message", { data: buffer }));
    } else {
      this.early.push(buffer);
    }
  }

  private flushEarly(): void {
    if (!this._onmessage || this.early.length === 0) return;
    const pending = this.early;
    this.early = [];
    // noVNC attaches its message handler before calling _socketOpen; defer the
    // replay to the next microtask so the socket is marked open first.
    queueMicrotask(() => {
      for (const frame of pending) {
        this._onmessage?.(new MessageEvent("message", { data: frame }));
      }
    });
  }

  private handleClose(event: CloseEvent): void {
    if (!this.readySettled) {
      this.readySettled = true;
      this.rejectReady(new Error("VNC 串流尚未就緒即關閉"));
    }
    this._onclose?.(event);
  }
}
