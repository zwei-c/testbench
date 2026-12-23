import { Component, type ErrorInfo, type ReactNode } from "react";
import { AlertTriangle, RotateCcw } from "lucide-react";

interface ErrorBoundaryProps {
  children: ReactNode;
  compact?: boolean;
  title?: string;
}

interface ErrorBoundaryState {
  error: Error | null;
}

export class ErrorBoundary extends Component<
  ErrorBoundaryProps,
  ErrorBoundaryState
> {
  state: ErrorBoundaryState = { error: null };

  static getDerivedStateFromError(error: Error): ErrorBoundaryState {
    return { error };
  }

  componentDidCatch(error: Error, info: ErrorInfo) {
    console.error("Testbench UI uncaught error:", error, info);
  }

  render() {
    if (!this.state.error) {
      return this.props.children;
    }

    if (this.props.compact) {
      return (
        <div className="flex h-full w-full items-center justify-center bg-[var(--bg-canvas)] p-4 text-[var(--text-primary)]">
          <div className="w-full max-w-sm space-y-3 rounded-lg border border-[var(--border-strong)] bg-[var(--bg-surface)] p-4 shadow-xl">
            <div className="flex items-center gap-2 text-[var(--status-error)]">
              <AlertTriangle aria-hidden="true" className="h-4 w-4 shrink-0" />
              <span className="text-xs font-semibold">
                {this.props.title || "面板發生未預期錯誤"}
              </span>
            </div>
            <pre className="font-mono-tech max-h-28 overflow-auto whitespace-pre-wrap break-all rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-2 text-[11px] text-[var(--text-muted)]">
              {this.state.error.message || String(this.state.error)}
            </pre>
            <div className="flex justify-end">
              <button
                type="button"
                onClick={() => this.setState({ error: null })}
                className="flex items-center gap-1 rounded bg-[var(--accent)] px-3 py-1 text-xs font-medium text-white hover:bg-[var(--accent-hover)]"
              >
                <RotateCcw aria-hidden="true" className="h-3 w-3" />
                重試渲染
              </button>
            </div>
          </div>
        </div>
      );
    }

    return (
      <div className="flex h-screen w-screen items-center justify-center bg-[var(--bg-canvas)] p-6 text-[var(--text-primary)]">
        <div className="w-full max-w-md space-y-4 rounded-lg border border-[var(--border-strong)] bg-[var(--bg-surface)] p-6 shadow-2xl ring-1 ring-[var(--border-highlight)]">
          <div className="flex items-center gap-2.5 text-[var(--status-error)]">
            <AlertTriangle aria-hidden="true" className="h-5 w-5 shrink-0" />
            <h1 className="text-sm font-semibold">介面發生未預期錯誤</h1>
          </div>
          <p className="text-xs leading-relaxed text-[var(--text-secondary)]">
            應用程式畫面渲染遇到異常，可點擊下方按鈕重新載入介面。
          </p>
          <pre className="font-mono-tech max-h-36 overflow-auto whitespace-pre-wrap break-all rounded border border-[var(--border-subtle)] bg-[var(--bg-canvas)] p-2.5 text-[11px] text-[var(--text-muted)]">
            {this.state.error.message || String(this.state.error)}
          </pre>
          <div className="flex justify-end">
            <button
              type="button"
              onClick={() => window.location.reload()}
              className="flex items-center gap-1.5 rounded bg-[var(--accent)] px-3.5 py-1.5 text-xs font-medium text-white hover:bg-[var(--accent-hover)]"
            >
              <RotateCcw aria-hidden="true" className="h-3.5 w-3.5" />
              重新載入介面
            </button>
          </div>
        </div>
      </div>
    );
  }
}
