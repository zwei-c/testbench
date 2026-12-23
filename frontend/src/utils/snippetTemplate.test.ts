import assert from "node:assert/strict";
import test from "node:test";
import {
  UNCATEGORIZED_KEY,
  extractSnippetCategories,
  extractSnippetVariables,
  filterAndSortSnippets,
  isMultilineCommand,
  normalizeSnippetCommand,
  renderSnippetCommand,
  type SnippetLike,
} from "./snippetTemplate.ts";

test("extractSnippetVariables parses unique ordered variables and defaults", () => {
  const cmd =
    "journalctl -u {{service}} -n {{lines:100}} --since '{{since:1 hour ago}}' && systemctl status {{service:nginx}}";
  const vars = extractSnippetVariables(cmd);
  assert.deepEqual(vars, [
    { name: "service", defaultValue: "nginx" },
    { name: "lines", defaultValue: "100" },
    { name: "since", defaultValue: "1 hour ago" },
  ]);
});

test("extractSnippetVariables supports CJK variable names", () => {
  const vars = extractSnippetVariables("docker exec -it {{容器名稱:web}} {{shell:/bin/bash}}");
  assert.deepEqual(vars, [
    { name: "容器名稱", defaultValue: "web" },
    { name: "shell", defaultValue: "/bin/bash" },
  ]);
});

test("renderSnippetCommand replaces variables with provided values or defaults", () => {
  const tpl = "rsync -avz {{src}} {{host}}:{{dest:/tmp/}}";
  assert.equal(
    renderSnippetCommand(tpl, { src: "./dist", host: "gpu01" }),
    "rsync -avz ./dist gpu01:/tmp/"
  );
  assert.equal(
    renderSnippetCommand(tpl, { src: "./dist", host: "gpu01", dest: "/data/" }),
    "rsync -avz ./dist gpu01:/data/"
  );
});

test("normalizeSnippetCommand strips trailing newlines and detects multiline", () => {
  assert.equal(normalizeSnippetCommand("ls -la\r\n\r\n"), "ls -la");
  assert.equal(isMultilineCommand("ls -la\n"), false);
  assert.equal(isMultilineCommand("cd /app\r\ngit status\n"), true);
});

test("filterAndSortSnippets supports category, search, pinned, recent and frequent", () => {
  const list: SnippetLike[] = [
    {
      id: "1",
      name: "Disk",
      category: "System",
      command: "df -h",
      description: "Check disk",
      tags: ["storage"],
      send_enter: true,
      pinned: false,
      sort_order: 0,
      use_count: 10,
      last_used_at: "2026-01-02T00:00:00Z",
    },
    {
      id: "2",
      name: "GPU",
      category: "GPU",
      command: "nvidia-smi",
      description: "",
      tags: ["cuda"],
      send_enter: true,
      pinned: true,
      sort_order: 0,
      use_count: 2,
      last_used_at: "2026-01-05T00:00:00Z",
    },
    {
      id: "3",
      name: "Quick",
      category: "",
      command: "uptime",
      description: "",
      tags: [],
      send_enter: false,
      pinned: false,
      sort_order: 0,
      use_count: 5,
      last_used_at: null,
    },
  ];

  const cats = extractSnippetCategories(list);
  assert.equal(cats.uncategorizedCount, 1);
  assert.deepEqual(cats.categories, [
    { name: "GPU", count: 1 },
    { name: "System", count: 1 },
  ]);

  assert.deepEqual(
    filterAndSortSnippets(list, { sortBy: "default" }).map((x) => x.id),
    ["2", "1", "3"]
  );
  assert.deepEqual(
    filterAndSortSnippets(list, { sortBy: "frequent" }).map((x) => x.id),
    ["1", "3", "2"]
  );
  assert.deepEqual(
    filterAndSortSnippets(list, { sortBy: "recent" }).map((x) => x.id),
    ["2", "1", "3"]
  );
  assert.deepEqual(
    filterAndSortSnippets(list, { category: UNCATEGORIZED_KEY }).map((x) => x.id),
    ["3"]
  );
  assert.deepEqual(
    filterAndSortSnippets(list, { query: "cuda" }).map((x) => x.id),
    ["2"]
  );
});
