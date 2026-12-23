import { useEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import type { IDockviewHeaderActionsProps } from "dockview-react";
import { AppWindow, ExternalLink, Layers, PlusSquare } from "lucide-react";
import { usePopoutStore } from "../../stores/popoutStore";
import { terminalPopoutTitle } from "../../utils/localTerminal";
import { useTerminalStore } from "../../stores/terminalStore";
import { terminalRegistry } from "../../terminal/terminalRegistry";
import { groupSshPopoutWindows } from "../../utils/popoutGroups";
import { clampMenuPosition } from "../../utils/sftpHelpers";

interface PopoutCandidatePanel {
  panelId: string;
  hostId: string;
  hostName: string;
  hostAddress: string;
  sessionId: string;
}

interface PopoutTriggerMenuProps {
  panelId: string;
  group: IDockviewHeaderActionsProps["group"];
  onOpenChange?: (open: boolean) => void;
  onError?: (message: string) => void;
}

export function PopoutTriggerMenu({
  panelId,
  group,
  onOpenChange,
  onError,
}: PopoutTriggerMenuProps) {
  const [open, setOpen] = useState(false);
  const [menuPos, setMenuPos] = useState<{ left: number; top: number } | null>(
    null
  );
  const [groupPanelsSnapshot, setGroupPanelsSnapshot] = useState<
    PopoutCandidatePanel[]
  >([]);

  const triggerRef = useRef<HTMLButtonElement>(null);
  const menuRef = useRef<HTMLDivElement>(null);
  const onOpenChangeRef = useRef(onOpenChange);
  onOpenChangeRef.current = onOpenChange;

  const meta = useTerminalStore((s) => s.panels[panelId]);
  const popouts = usePopoutStore((s) => s.popouts);
  const popoutOpening = usePopoutStore((s) => Boolean(s.openingPanels[panelId]));
  const sshPopoutWindows = useMemo(
    () => groupSshPopoutWindows(popouts),
    [popouts]
  );

  const status = meta?.status ?? "connecting";
  const canPopout =
    !popouts[panelId] &&
    Boolean(meta?.sessionId) &&
    (status === "active" || status === "connecting");

  useEffect(() => {
    onOpenChangeRef.current?.(open);
    return () => {
      onOpenChangeRef.current?.(false);
    };
  }, [open]);

  useEffect(() => {
    if (!canPopout && open) {
      setOpen(false);
    }
  }, [canPopout, open]);

  useEffect(() => {
    if (!open) return;

    function onMouseDown(e: MouseEvent) {
      const target = e.target as Node;
      if (
        triggerRef.current?.contains(target) ||
        menuRef.current?.contains(target)
      ) {
        return;
      }
      setOpen(false);
    }

    function onKeyDown(e: KeyboardEvent) {
      if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        setOpen(false);
        terminalRegistry.focus(panelId);
      }
    }

    function onBlur() {
      setOpen(false);
    }

    document.addEventListener("mousedown", onMouseDown, true);
    window.addEventListener("keydown", onKeyDown, true);
    window.addEventListener("blur", onBlur);
    return () => {
      document.removeEventListener("mousedown", onMouseDown, true);
      window.removeEventListener("keydown", onKeyDown, true);
      window.removeEventListener("blur", onBlur);
    };
  }, [open, panelId]);

  if (!canPopout || !meta) {
    return null;
  }

  function getEligibleGroupPanels(): PopoutCandidatePanel[] {
    const groupPanels = group?.panels ?? [];
    const termPanels = useTerminalStore.getState().panels;
    const currentPopouts = usePopoutStore.getState().popouts;
    const eligible: PopoutCandidatePanel[] = [];
    for (const p of groupPanels) {
      const m = termPanels[p.id];
      if (!m || !m.sessionId || currentPopouts[p.id]) continue;
      if (m.status !== "active" && m.status !== "connecting") continue;
      eligible.push({
        panelId: m.panelId,
        hostId: m.hostId,
        hostName: m.hostName,
        hostAddress: m.hostAddress,
        sessionId: m.sessionId,
      });
    }
    return eligible;
  }

  async function handlePopoutSingle(targetWindowId?: string) {
    setOpen(false);
    const curMeta = useTerminalStore.getState().panels[panelId];
    if (!curMeta?.sessionId) return;
    const detached = terminalRegistry.detachForPopout(panelId);
    if (!detached) return;
    try {
      await usePopoutStore.getState().openPopout({
        kind: "ssh",
        window_id: targetWindowId,
        panel_id: panelId,
        host_id: curMeta.hostId,
        host_name: curMeta.hostName,
        host_address: curMeta.hostAddress,
        session_id: detached.sessionId,
        title: terminalPopoutTitle(curMeta.hostName, curMeta.hostId),
        origin: "main",
      });
    } catch (err) {
      terminalRegistry.reattachFromPopout(panelId);
      onError?.(err instanceof Error ? err.message : "無法開啟獨立視窗");
    }
  }

  async function handlePopoutGroup(candidates: PopoutCandidatePanel[]) {
    setOpen(false);
    const detachedList: PopoutCandidatePanel[] = [];
    for (const c of candidates) {
      const detached = terminalRegistry.detachForPopout(c.panelId);
      if (detached) {
        detachedList.push({
          ...c,
          sessionId: detached.sessionId,
        });
      }
    }
    if (detachedList.length === 0) return;

    const first = detachedList[0];
    let targetWindowId: string;
    try {
      const firstInfo = await usePopoutStore.getState().openPopout({
        kind: "ssh",
        panel_id: first.panelId,
        host_id: first.hostId,
        host_name: first.hostName,
        host_address: first.hostAddress,
        session_id: first.sessionId,
        title: terminalPopoutTitle(first.hostName, first.hostId),
        origin: "main",
      });
      targetWindowId = firstInfo.window_id || first.panelId;
    } catch (err) {
      for (const item of detachedList) {
        terminalRegistry.reattachFromPopout(item.panelId);
      }
      onError?.(err instanceof Error ? err.message : "無法彈出分頁群組");
      return;
    }

    let firstAttachError: string | null = null;
    for (let i = 1; i < detachedList.length; i++) {
      const item = detachedList[i];
      try {
        await usePopoutStore.getState().openPopout({
          kind: "ssh",
          window_id: targetWindowId,
          panel_id: item.panelId,
          host_id: item.hostId,
          host_name: item.hostName,
          host_address: item.hostAddress,
          session_id: item.sessionId,
          title: terminalPopoutTitle(item.hostName, item.hostId),
          origin: "main",
        });
      } catch (err) {
        terminalRegistry.reattachFromPopout(item.panelId);
        if (!firstAttachError) {
          firstAttachError =
            err instanceof Error ? err.message : "部分分頁加入獨立視窗失敗";
        }
      }
    }
    if (firstAttachError) {
      onError?.(firstAttachError);
    }
  }

  function handleTriggerClick() {
    if (open) {
      setOpen(false);
      return;
    }
    const eligible = getEligibleGroupPanels();
    if (sshPopoutWindows.length === 0 && eligible.length <= 1) {
      void handlePopoutSingle();
      return;
    }
    const rect = triggerRef.current?.getBoundingClientRect();
    if (rect) {
      setMenuPos(
        clampMenuPosition(
          rect.right - 256,
          rect.bottom + 4,
          window.innerWidth,
          window.innerHeight,
          256,
          300
        )
      );
    }
    setGroupPanelsSnapshot(eligible);
    setOpen(true);
  }

  return (
    <>
      <button
        ref={triggerRef}
        type="button"
        disabled={popoutOpening}
        onClick={handleTriggerClick}
        aria-haspopup={sshPopoutWindows.length > 0 ? "menu" : undefined}
        aria-expanded={open ? true : undefined}
        title="彈出獨立視窗或加入現有終端獨立視窗"
        aria-label="彈出獨立視窗"
        className={`rounded p-1 transition-colors disabled:opacity-40 ${
          open
            ? "bg-[var(--accent)]/20 text-[var(--accent)]"
            : "text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
        }`}
      >
        <ExternalLink aria-hidden="true" className="h-3.5 w-3.5" />
      </button>

      {open &&
        menuPos &&
        createPortal(
          <div
            ref={menuRef}
            role="menu"
            aria-label="選擇彈出目標視窗"
            style={{ left: menuPos.left, top: menuPos.top }}
            className="fixed z-[100] w-64 rounded-md border border-[var(--border-strong)] bg-[var(--bg-elevated)] p-1 shadow-2xl ring-1 ring-[var(--border-highlight)]"
          >
            {sshPopoutWindows.length > 0 && (
              <>
                <div className="px-2 py-1 text-[10px] font-medium text-[var(--text-muted)]">
                  加入現有獨立視窗
                </div>
                {sshPopoutWindows.map((win) => (
                  <button
                    key={win.windowId}
                    type="button"
                    role="menuitem"
                    onClick={() => void handlePopoutSingle(win.windowId)}
                    className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left text-xs text-[var(--text-secondary)] transition-colors hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
                  >
                    <AppWindow
                      aria-hidden="true"
                      className="h-3.5 w-3.5 shrink-0 text-[var(--protocol-ssh)]"
                    />
                    <span className="min-w-0 flex-1 truncate font-medium text-[var(--text-primary)]">
                      {win.label}
                    </span>
                    <span className="shrink-0 rounded bg-[var(--bg-surface)] px-1.5 py-0.5 text-[10px] text-[var(--text-muted)]">
                      {win.tabCount} 分頁
                    </span>
                  </button>
                ))}
                <div className="my-1 border-t border-[var(--border-subtle)]" />
              </>
            )}

            <button
              type="button"
              role="menuitem"
              onClick={() => void handlePopoutSingle()}
              className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left text-xs text-[var(--text-secondary)] transition-colors hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
            >
              <PlusSquare
                aria-hidden="true"
                className="h-3.5 w-3.5 shrink-0 text-[var(--accent)]"
              />
              <span className="min-w-0 flex-1 font-medium text-[var(--text-primary)]">
                彈出至新獨立視窗
              </span>
            </button>

            {groupPanelsSnapshot.length >= 2 && (
              <button
                type="button"
                role="menuitem"
                onClick={() => void handlePopoutGroup(groupPanelsSnapshot)}
                className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left text-xs text-[var(--text-secondary)] transition-colors hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
              >
                <Layers
                  aria-hidden="true"
                  className="h-3.5 w-3.5 shrink-0 text-[var(--protocol-ssh)]"
                />
                <span className="min-w-0 flex-1 font-medium text-[var(--text-primary)]">
                  彈出整個分頁群組 ({groupPanelsSnapshot.length} 個 SSH)
                </span>
              </button>
            )}
          </div>,
          document.body
        )}
    </>
  );
}
