import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import "./styles/tokens.css";
import App from "./App";
import { ErrorBoundary } from "./components/ErrorBoundary";
import { initRuntimeConfig } from "./runtime/desktop";

async function bootstrap() {
  await initRuntimeConfig();
  createRoot(document.getElementById("root")!).render(
    <StrictMode>
      <ErrorBoundary>
        <App />
      </ErrorBoundary>
    </StrictMode>
  );
}

void bootstrap();
