import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import "./styles/tokens.css";
import { ErrorBoundary } from "./components/ErrorBoundary";
import { initRuntimeConfig } from "./runtime/desktop";

async function bootstrap() {
  await initRuntimeConfig();
  const isPopout =
    new URLSearchParams(window.location.search).get("popout") === "1";
  const RootComponent = isPopout
    ? (await import("./components/Popout/PopoutApp")).PopoutApp
    : (await import("./App")).default;
  createRoot(document.getElementById("root")!).render(
    <StrictMode>
      <ErrorBoundary>
        <RootComponent />
      </ErrorBoundary>
    </StrictMode>
  );
}

void bootstrap();
