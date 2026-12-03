import { useEffect, useRef, type RefObject } from "react";

const FOCUSABLE_SELECTOR = [
  "a[href]",
  "button:not([disabled])",
  "input:not([disabled]):not([type='hidden'])",
  "select:not([disabled])",
  "textarea:not([disabled])",
  "[tabindex]:not([tabindex='-1'])",
].join(", ");

const dialogStack: symbol[] = [];

function getFocusableElements(container: HTMLElement): HTMLElement[] {
  return Array.from(container.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR)).filter(
    (el) => {
      if (el.hasAttribute("disabled")) return false;
      if (el.getAttribute("aria-hidden") === "true") return false;
      return el.offsetParent !== null || el === document.activeElement;
    }
  );
}

export interface UseDialogA11yOptions {
  open: boolean;
  onClose: () => void;
  disabled?: boolean;
  containerRef: RefObject<HTMLElement | null>;
  initialFocusRef?: RefObject<HTMLElement | null>;
}

/**
 * Provides Escape-to-close, focus trapping, initial focus placement,
 * and focus restoration for modal dialogs, safely supporting stacked dialogs.
 */
export function useDialogA11y({
  open,
  onClose,
  disabled = false,
  containerRef,
  initialFocusRef,
}: UseDialogA11yOptions) {
  const onCloseRef = useRef(onClose);
  const disabledRef = useRef(disabled);
  onCloseRef.current = onClose;
  disabledRef.current = disabled;

  useEffect(() => {
    if (!open) return;

    const dialogToken = Symbol("dialog");
    dialogStack.push(dialogToken);

    const previousActive =
      document.activeElement instanceof HTMLElement ? document.activeElement : null;

    const rafId = window.requestAnimationFrame(() => {
      if (dialogStack[dialogStack.length - 1] !== dialogToken) return;
      const container = containerRef.current;
      if (!container) return;

      const explicitTarget = initialFocusRef?.current;
      if (explicitTarget && container.contains(explicitTarget)) {
        explicitTarget.focus();
        return;
      }

      if (container.contains(document.activeElement)) {
        return;
      }

      const focusables = getFocusableElements(container);
      if (focusables.length > 0) {
        focusables[0].focus();
      } else {
        container.focus();
      }
    });

    function onKeyDown(e: KeyboardEvent) {
      if (dialogStack[dialogStack.length - 1] !== dialogToken) return;

      if (e.key === "Escape") {
        if (!disabledRef.current) {
          e.preventDefault();
          e.stopPropagation();
          onCloseRef.current();
        }
        return;
      }

      if (e.key === "Tab") {
        const container = containerRef.current;
        if (!container) return;
        const focusables = getFocusableElements(container);
        if (focusables.length === 0) {
          e.preventDefault();
          return;
        }
        const first = focusables[0];
        const last = focusables[focusables.length - 1];
        const active = document.activeElement;

        if (e.shiftKey) {
          if (active === first || !container.contains(active)) {
            e.preventDefault();
            last.focus();
          }
        } else {
          if (active === last || !container.contains(active)) {
            e.preventDefault();
            first.focus();
          }
        }
      }
    }

    window.addEventListener("keydown", onKeyDown);

    return () => {
      window.cancelAnimationFrame(rafId);
      window.removeEventListener("keydown", onKeyDown);
      const idx = dialogStack.lastIndexOf(dialogToken);
      if (idx !== -1) {
        dialogStack.splice(idx, 1);
      }
      if (previousActive && document.contains(previousActive)) {
        window.requestAnimationFrame(() => {
          if (document.contains(previousActive)) {
            previousActive.focus();
          }
        });
      }
    };
  }, [open, containerRef, initialFocusRef]);
}
