import { wsUrl } from "../runtime/desktop";

export type EventTopic =
  | "auth"
  | "rdp"
  | "edit"
  | "popout"
  | "updater"
  | "sftp"
  | "snippets";

export interface EventEnvelope<T = unknown> {
  topic: EventTopic;
  type: string;
  data: T;
}

type TopicListener = (envelope: EventEnvelope) => void;

class EventHub {
  private ws: WebSocket | null = null;
  private listeners = new Map<EventTopic, Set<TopicListener>>();
  private reconnectTimer: number | null = null;
  private connectQueued = false;
  private attempt = 0;
  private totalListeners = 0;
  private lifecycleBound = false;

  private bindLifecycle() {
    if (this.lifecycleBound || typeof window === "undefined") return;
    this.lifecycleBound = true;
    const nudge = () => {
      if (this.totalListeners > 0 && (!this.ws || this.ws.readyState === WebSocket.CLOSED)) {
        this.attempt = 0;
        this.clearReconnectTimer();
        this.open();
      }
    };
    window.addEventListener("online", nudge);
    document.addEventListener("visibilitychange", () => {
      if (document.visibilityState === "visible") {
        nudge();
      }
    });
  }

  subscribe<T = unknown>(
    topic: EventTopic,
    listener: (envelope: EventEnvelope<T>) => void
  ): () => void {
    this.bindLifecycle();
    let set = this.listeners.get(topic);
    if (!set) {
      set = new Set();
      this.listeners.set(topic, set);
    }
    const wrapped = listener as TopicListener;
    if (!set.has(wrapped)) {
      set.add(wrapped);
      this.totalListeners += 1;
    }

    if (this.ws && this.ws.readyState === WebSocket.OPEN) {
      try {
        this.ws.send(JSON.stringify({ type: "resync", topic }));
      } catch {
        // Ignore send error; reconnect will resync all topics.
      }
    } else if (!this.ws && !this.connectQueued) {
      this.connectQueued = true;
      queueMicrotask(() => {
        this.connectQueued = false;
        if (this.totalListeners > 0 && !this.ws) {
          this.open();
        }
      });
    }

    return () => {
      const curSet = this.listeners.get(topic);
      if (curSet && curSet.delete(wrapped)) {
        this.totalListeners = Math.max(0, this.totalListeners - 1);
      }
      if (this.totalListeners === 0) {
        this.close();
      }
    };
  }

  private clearReconnectTimer() {
    if (this.reconnectTimer !== null) {
      window.clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
  }

  private scheduleReconnect() {
    if (this.totalListeners === 0 || this.reconnectTimer !== null) return;
    const delay = Math.min(5000, 500 * Math.pow(1.6, this.attempt));
    this.attempt += 1;
    this.reconnectTimer = window.setTimeout(() => {
      this.reconnectTimer = null;
      this.open();
    }, delay);
  }

  private open() {
    if (this.ws && this.ws.readyState === WebSocket.CLOSED) {
      this.ws = null;
    }
    if (this.ws || this.totalListeners === 0) return;
    this.clearReconnectTimer();

    let ws: WebSocket;
    try {
      ws = new WebSocket(wsUrl("/ws/events"));
    } catch {
      this.scheduleReconnect();
      return;
    }
    this.ws = ws;

    ws.onopen = () => {
      if (this.ws !== ws) return;
      this.attempt = 0;
    };

    ws.onmessage = (ev: MessageEvent) => {
      try {
        const parsed = JSON.parse(String(ev.data)) as EventEnvelope;
        if (!parsed?.topic) return;
        const set = this.listeners.get(parsed.topic);
        if (!set) return;
        for (const fn of [...set]) {
          try {
            fn(parsed);
          } catch {
            // Isolate listener errors.
          }
        }
      } catch {
        // Ignore malformed event frames.
      }
    };

    ws.onclose = () => {
      if (this.ws !== ws) return;
      this.ws = null;
      this.scheduleReconnect();
    };

    ws.onerror = () => {
      // onclose handles reconnect.
    };
  }

  private close() {
    this.clearReconnectTimer();
    this.attempt = 0;
    const ws = this.ws;
    this.ws = null;
    if (ws) {
      try {
        ws.close();
      } catch {
        // Ignore close errors.
      }
    }
  }
}

export const eventHub = new EventHub();
