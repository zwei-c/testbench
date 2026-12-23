import { Events } from "@wailsio/runtime";

import * as EventService from "../../bindings/testbench/internal/desktop/eventservice";
import type { EventEnvelope as ServiceEventEnvelope } from "../../bindings/testbench/internal/desktop/models";
import "../../bindings/events/index";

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
  subscribe<T = unknown>(
    topic: EventTopic,
    listener: (envelope: EventEnvelope<T>) => void
  ): () => void {
    let disposed = false;
    let snapshotApplied = false;
    const pending: EventEnvelope[] = [];
    const wrapped = listener as TopicListener;

    const deliver = (envelope: EventEnvelope) => {
      if (disposed) return;
      try {
        wrapped(envelope);
      } catch {
        // Isolate listener errors.
      }
    };

    const off = Events.On(topic, (event) => {
      const envelope = event.data as ServiceEventEnvelope | undefined;
      if (!envelope) return;
      const typed = envelope as unknown as EventEnvelope;
      if (!snapshotApplied) {
        pending.push(typed);
        return;
      }
      deliver(typed);
    });

    void EventService.Snapshot(topic)
      .then((snapshot) => {
        if (disposed) return;
        if (snapshot) {
          deliver(snapshot as unknown as EventEnvelope);
        }
        snapshotApplied = true;
        for (const event of pending.splice(0)) deliver(event);
      })
      .catch(() => {
        // Keep receiving live events even when the snapshot RPC is
        // unavailable (for example during unit-test imports).
        snapshotApplied = true;
        for (const event of pending.splice(0)) deliver(event);
      });

    return () => {
      disposed = true;
      off();
    };
  }
}

export const eventHub = new EventHub();
