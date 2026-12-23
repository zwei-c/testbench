// Guards xterm.js mouse-protocol state so the user can temporarily suppress
// application mouse reporting and select/copy text from TUI programs.
//
// xterm disables its SelectionService whenever an application enables mouse
// reporting (DECSET 1000/1002/1003). This wrapper shadows the
// CoreMouseService.activeProtocol setter, remembers what the application asked
// for, and lets the UI force the effective protocol to "NONE" while keeping the
// requested protocol for restoring later.

export interface MouseProtocolState {
  requestedProtocol: string;
  suppressed: boolean;
}

export interface MouseProtocolGuard {
  readonly requestedProtocol: string;
  readonly suppressed: boolean;
  /**
   * Toggles the override. Returns false when the application is not requesting
   * mouse reporting (nothing to suppress) or the state did not change.
   */
  setSuppressed(suppressed: boolean): boolean;
  dispose(): void;
}

export interface MouseProtocolService {
  activeProtocol: string;
}

interface MouseProtocolServiceInternals {
  _protocols?: Record<string, unknown>;
}

function isKnownProtocol(
  service: MouseProtocolService,
  protocol: string
): boolean {
  const protocols = (service as MouseProtocolService & MouseProtocolServiceInternals)
    ._protocols;
  if (!protocols) return true;
  return Object.prototype.hasOwnProperty.call(protocols, protocol);
}

export function installMouseProtocolGuard(
  service: MouseProtocolService,
  onChange?: (state: MouseProtocolState) => void
): MouseProtocolGuard | null {
  const prototype = Object.getPrototypeOf(service) as object | null;
  const descriptor = prototype
    ? Object.getOwnPropertyDescriptor(prototype, "activeProtocol")
    : undefined;
  if (!descriptor?.get || !descriptor?.set) {
    return null;
  }
  const getProtocol = descriptor.get;
  const setProtocol = descriptor.set;

  let requestedProtocol = String(getProtocol.call(service));
  let suppressed = false;

  const notify = () => {
    onChange?.({ requestedProtocol, suppressed });
  };

  Object.defineProperty(service, "activeProtocol", {
    configurable: true,
    enumerable: descriptor.enumerable,
    get() {
      return requestedProtocol;
    },
    set(next: string) {
      if (!isKnownProtocol(service, next)) {
        // Delegate to xterm's setter so invalid protocols keep throwing.
        setProtocol.call(service, next);
        return;
      }
      requestedProtocol = next;
      if (suppressed) {
        // The application released the mouse while we were overriding it.
        // Drop the override so future requests behave normally again.
        if (next === "NONE") {
          suppressed = false;
        }
      } else {
        setProtocol.call(service, next);
      }
      notify();
    },
  });

  return {
    get requestedProtocol() {
      return requestedProtocol;
    },
    get suppressed() {
      return suppressed;
    },
    setSuppressed(next: boolean): boolean {
      if (next && requestedProtocol === "NONE") return false;
      if (suppressed === next) return false;
      suppressed = next;
      // Call the original setter directly so xterm's onProtocolChange fires
      // and the SelectionService is disabled/enabled accordingly.
      setProtocol.call(service, next ? "NONE" : requestedProtocol);
      notify();
      return true;
    },
    dispose() {
      // Remove the own accessor to restore the prototype setter.
      Reflect.deleteProperty(service, "activeProtocol");
    },
  };
}
