import { useEffect, useRef, useState } from "react";
import { ArrowDown, ArrowUp, CaseSensitive, X } from "lucide-react";
import { terminalRegistry } from "../../terminal/terminalRegistry";

interface SearchBarProps {
  panelId: string;
  onClose: () => void;
}

export function SearchBar({ panelId, onClose }: SearchBarProps) {
  const inputRef = useRef<HTMLInputElement>(null);
  const [query, setQuery] = useState("");
  const [caseSensitive, setCaseSensitive] = useState(false);
  const [found, setFound] = useState<boolean | null>(null);

  useEffect(() => {
    inputRef.current?.focus();
    inputRef.current?.select();
    return () => {
      terminalRegistry.clearSearch(panelId);
    };
  }, [panelId]);

  useEffect(() => {
    if (query) {
      setFound(terminalRegistry.searchNext(panelId, query, caseSensitive));
    } else {
      terminalRegistry.clearSearch(panelId);
      setFound(null);
    }
  }, [panelId, query, caseSensitive]);

  function handleKeyDown(e: React.KeyboardEvent<HTMLInputElement>) {
    if (e.key === "Escape") {
      e.preventDefault();
      onClose();
      terminalRegistry.focus(panelId);
    } else if (e.key === "Enter" && query) {
      e.preventDefault();
      if (e.shiftKey) {
        setFound(terminalRegistry.searchPrevious(panelId, query, caseSensitive));
      } else {
        setFound(terminalRegistry.searchNext(panelId, query, caseSensitive));
      }
    }
  }

  return (
    <div
      role="search"
      aria-label="搜尋終端輸出"
      className="absolute top-2 right-3 z-20 flex items-center gap-1 rounded border border-[var(--border-strong)] bg-[var(--bg-elevated)] px-2 py-1 shadow-xl ring-1 ring-[var(--border-highlight)]"
    >
      <input
        ref={inputRef}
        type="text"
        name="terminal-search"
        aria-label="搜尋終端輸出"
        autoComplete="off"
        spellCheck={false}
        value={query}
        onChange={(e) => setQuery(e.target.value)}
        onKeyDown={handleKeyDown}
        placeholder="搜尋終端輸出…"
        className="w-44 rounded bg-transparent px-1 text-xs text-[var(--text-primary)] placeholder:text-[var(--text-muted)]"
      />
      {query && found === false && (
        <span
          role="status"
          aria-live="polite"
          className="px-1 text-[11px] text-[var(--status-error)]"
        >
          無符合
        </span>
      )}
      <button
        type="button"
        onClick={() => setCaseSensitive((v) => !v)}
        title="區分大小寫"
        aria-label="區分大小寫"
        aria-pressed={caseSensitive}
        className={`rounded p-1 ${
          caseSensitive
            ? "bg-[var(--accent)]/20 text-[var(--accent)]"
            : "text-[var(--text-muted)] hover:bg-[var(--bg-hover)]"
        }`}
      >
        <CaseSensitive aria-hidden="true" className="h-3.5 w-3.5" />
      </button>
      <button
        type="button"
        disabled={!query}
        onClick={() =>
          setFound(terminalRegistry.searchPrevious(panelId, query, caseSensitive))
        }
        title="上一個 (Shift+Enter)"
        aria-label="上一個符合項目"
        className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] disabled:opacity-40"
      >
        <ArrowUp aria-hidden="true" className="h-3.5 w-3.5" />
      </button>
      <button
        type="button"
        disabled={!query}
        onClick={() =>
          setFound(terminalRegistry.searchNext(panelId, query, caseSensitive))
        }
        title="下一個 (Enter)"
        aria-label="下一個符合項目"
        className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)] disabled:opacity-40"
      >
        <ArrowDown aria-hidden="true" className="h-3.5 w-3.5" />
      </button>
      <button
        type="button"
        onClick={() => {
          onClose();
          terminalRegistry.focus(panelId);
        }}
        title="關閉 (Esc)"
        aria-label="關閉搜尋列"
        className="rounded p-1 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
      >
        <X aria-hidden="true" className="h-3.5 w-3.5" />
      </button>
    </div>
  );
}
