import assert from "node:assert/strict";
import test from "node:test";
import { registerHooks } from "node:module";
import type { CommandSnippet } from "../api/types.ts";

// Stub the xterm packages: terminalRegistry only needs their constructors at
// runtime inside the browser, and Node cannot load the browser bundles.
const moduleStubs: Record<string, string> = {
  "@wailsio/runtime": "data:text/javascript,export class CancellablePromise extends Promise{cancel(){}};export const Call={ByID:()=>Promise.resolve()};export const Create={Any:()=>null,Map:()=>null,Array:()=>null,Nullable:()=>null,Struct:()=>null,Slice:()=>null,String:()=>null,Bool:()=>null,Time:()=>null};export const Events={On:()=>()=>{}};export const Stream=()=>{throw new Error('stream unavailable in tests')};export const Window={Minimise:async()=>{},ToggleMaximise:async()=>{},IsMaximised:async()=>false,Close:async()=>{}};",
  "@xterm/xterm": "data:text/javascript,export class Terminal {}",
  "@xterm/addon-search": "data:text/javascript,export class SearchAddon {}",
  "@xterm/addon-web-links":
    "data:text/javascript,export class WebLinksAddon {}",
};

registerHooks({
  resolve(specifier, context, nextResolve) {
    const stub = moduleStubs[specifier];
    if (stub) {
      return { url: stub, shortCircuit: true };
    }
    if (specifier.endsWith(".js")) {
      try {
        return nextResolve(specifier.replace(/\.js$/, ".ts"), context);
      } catch {
        // Fall through to the regular resolver.
      }
    }
    try {
      return nextResolve(specifier, context);
    } catch (err) {
      if (
        (specifier.startsWith("./") || specifier.startsWith("../")) &&
        !/\.[a-z]+$/i.test(specifier)
      ) {
        return nextResolve(`${specifier}.ts`, context);
      }
      throw err;
    }
  },
});

const clipboardWrites: string[] = [];

Object.defineProperty(globalThis, "window", {
  value: {
    setTimeout: setTimeout.bind(globalThis),
    clearTimeout: clearTimeout.bind(globalThis),
    addEventListener() {},
    removeEventListener() {},
  },
  configurable: true,
  writable: true,
});

Object.defineProperty(globalThis, "navigator", {
  value: {
    clipboard: {
      writeText: async (text: string) => {
        clipboardWrites.push(text);
      },
    },
  },
  configurable: true,
  writable: true,
});

const { useSnippetStore, isResolvedSnippetCommandEmpty } = await import(
  "../stores/snippetStore.ts"
);
const { terminalRegistry } = await import(
  "../terminal/terminalRegistry.ts"
);

const snippet: CommandSnippet = {
  id: "snippet-1",
  name: "Empty expansion",
  category: "",
  command: "{{value}}",
  description: "",
  tags: [],
  send_enter: true,
  pinned: false,
  sort_order: 0,
  use_count: 0,
  last_used_at: null,
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
};

function resetNotice() {
  useSnippetStore.getState().clearNotice();
}

test("isResolvedSnippetCommandEmpty detects blank expansions after normalization", () => {
  assert.equal(isResolvedSnippetCommandEmpty(""), true);
  assert.equal(isResolvedSnippetCommandEmpty("\r\n\n"), true);
  assert.equal(isResolvedSnippetCommandEmpty("\n\n"), true);
  assert.equal(isResolvedSnippetCommandEmpty("   "), true);
  assert.equal(isResolvedSnippetCommandEmpty("\n \n"), true);
  assert.equal(isResolvedSnippetCommandEmpty("\t \t"), true);
  assert.equal(isResolvedSnippetCommandEmpty("echo ok"), false);
  assert.equal(isResolvedSnippetCommandEmpty("echo {{value}}"), false);
});

test("executeResolvedSnippet reports empty expansion without copying or sending", async () => {
  for (const command of ["", "\n\n", "\r\n\r\n", "   ", "\n \n"]) {
    clipboardWrites.length = 0;
    resetNotice();

    const result = await useSnippetStore
      .getState()
      .executeResolvedSnippet(snippet, command, {
        panelId: null,
        execute: true,
      });

    assert.deepEqual(result, { action: "none" });
    const notice = useSnippetStore.getState().notice;
    assert.equal(notice?.kind, "error");
    assert.equal(notice?.title, "展開後指令為空");
    assert.deepEqual(clipboardWrites, []);
  }
  resetNotice();
});

test("executeResolvedSnippet still copies a non-empty command when no terminal is active", async () => {
  clipboardWrites.length = 0;
  resetNotice();

  const result = await useSnippetStore
    .getState()
    .executeResolvedSnippet(snippet, "ls -la", {
      panelId: null,
      execute: true,
    });

  assert.deepEqual(result, { action: "copied" });
  assert.deepEqual(clipboardWrites, ["ls -la"]);
  assert.equal(
    useSnippetStore.getState().notice?.title,
    "目前無作用中 SSH 終端，已複製指令"
  );
  resetNotice();
});

test("sendSnippetCommand distinguishes an empty command from a missing target", () => {
  assert.deepEqual(
    terminalRegistry.sendSnippetCommand("missing-panel", "\r\n", false),
    { sent: false, targetCount: 0, reason: "empty" }
  );
  assert.deepEqual(
    terminalRegistry.sendSnippetCommand("missing-panel", "ls -la", false),
    { sent: false, targetCount: 0, reason: "no_target" }
  );
});
