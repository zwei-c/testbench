import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import "./styles/tokens.css";
import App from "./App";
import { ErrorBoundary } from "./components/ErrorBoundary";
import { PopoutApp } from "./components/Popout/PopoutApp";
import { initRuntimeConfig } from "./runtime/desktop";

async function bootstrap() {
  await initRuntimeConfig();
  const isPopout =
    new URLSearchParams(window.location.search).get("popout") === "1";
  createRoot(document.getElementById("root")!).render(
    <StrictMode>
      <ErrorBoundary>{isPopout ? <PopoutApp /> : <App />}</ErrorBoundary>
    </StrictMode>
  );
}

void bootstrap();
