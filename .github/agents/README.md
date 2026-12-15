# Testbench Workspace Agents

本目錄提供 VS Code Copilot 的工作區自訂 Agent。它們以根目錄 `AGENTS.md` 為共同規範，透過職責分離降低上下文干擾，並讓跨前後端任務可以由協調 Agent 委派。

## Agent 分工

| Agent | 用途 | 工具角色 |
| --- | --- | --- |
| `testbench-orchestrator` | 拆解跨層級任務、委派專家、整合與驗收（`disable-model-invocation: true`，不作為 subagent 被自動呼叫） | 協調與委派；不配置 `edit` 與 `execute` |
| `testbench-go-backend` | Go 核心、SSH/SFTP、VNC、SQLite、憑證、備份、`internal/app/`、`internal/server/`（含全部 `handlers_*.go`）、`go.mod`、`web/embed.go` | 實作與驗證（含 `handoffs` 至審查） |
| `testbench-react-frontend` | `web/src/`（含 `web/src/runtime/desktop.ts` Wails 前端串接）、`web/package.json`、`tsconfig.json`、`vite.config.ts`、`index.html` | 實作與驗證（含 `handoffs` 至審查） |
| `testbench-windows-platform` | `cmd/desktop/`、`internal/{rdp,popout,edit,updater}/`（含套件內跨平台純 Go 邏輯與 `*_windows.go`/`*_other.go` stub）、`Makefile`、`.github/workflows/build.yml` | 實作與驗證（含 `handoffs` 至審查） |
| `testbench-qa-reviewer` | 功能正確性、跨層 API／Wails 契約、回歸、測試涵蓋、競態、雙平台建置邊界與資源生命週期（`Critical`–`Low`） | 唯讀審查；不配置 `edit`、不執行覆寫產物建置 |
| `testbench-security-reviewer` | Loopback 認證、機密隔離、注入、路徑穿越、協定安全與 Updater 供應鏈威脅分析（`Critical`–`Low`） | 唯讀審查；不配置 `edit`、不執行覆寫產物建置 |

## 使用方式

- 在 Chat 的 Agent 選單直接選擇專家，適合範圍明確的任務；三個實作專家皆設定 `handoffs`，完成實作後可直接一鍵切換至 QA 或安全審查。
- 跨前後端或需要實作後審查的任務，請手動從下拉選單選擇 `testbench-orchestrator`（已設定 `disable-model-invocation: true` 以避免被自動巢狀呼叫）。
- 可用自然語言要求協調，例如：「新增一個主機設定欄位，包含 SQLite 遷移、API、React 表單與備份相容，完成後做 QA 與安全審查。」
- 文件檔（`AGENTS.md`、`CHANGELOG.md`、`README.md`、`docs/`）依變更所屬主要領域，由負責該功能的實作專家同步維護。
- Agent 不指定 model，沿用 Copilot Agent 選單目前可用的模型。
- 所有 Agent 預設設定 `reasoning-effort: xhigh`；若目前模型不支援 `xhigh`，VS Code 會自動回退至該模型預設或支援的層級。需要較快回應時，實作專家也可視需求調降為 `high`。
- 審查 Agent 僅執行非破壞性唯讀命令（`make test`、`make vet`、`make vet-windows`、`npx tsc -b --noEmit`、`npm test`），不執行會覆寫 `web/dist/`、`*.syso` 或 `bin/testbench.exe` 的建置命令。
- 這些 Agent 不會自動執行 `git push`，也不會覆寫工作區中無關的既有變更（Go 格式化僅對本次修改檔案執行 `gofmt -w <files>`）。

## Skills 整合與優先順序

- 本專案的本地 Agent Skills 安裝於 `.agents/skills/`（透過 `skills-lock.json` 管理，兩者皆已列入 `.gitignore` 而不進版控）；VS Code 新版會自動探索 `.agents/skills/`（部分舊版或外部 Copilot 環境僅讀取 `.github/skills/`）。
- 各 `.agent.md` 對 `.agents/skills/*/SKILL.md` 的引用皆為**選用且具備優雅退回機制**：若工作區不存在對應 Skill 檔案，Agent 會直接依 `AGENTS.md` 執行。
- **`AGENTS.md` 與工作區規範永遠優先於任何第三方 Skill**，已於對應 Agent 明定衝突裁決：
  - `golang-database`：僅參考參數化查詢與交易原則；略過禁止手寫 schema／SQLite migration、強制 `sqlx`/`pgx` 與 `SELECT ... FOR UPDATE` 的規則。
  - `golang-project-layout`：維持 `module testbench`（不改為 URL），略過自動寫入未安裝 `golang-how-to` 指示的要求。
  - `golang-security` / `golang-concurrency`：略過要求派發 subagent、開 worktree、寫入 inline comment（審查員）或呼叫未配置工具的段落。
  - `vercel-react-best-practices`：僅套用客戶端 React／Vite SPA 規則，略過 Next.js、RSC、SSR、`next/dynamic` 與 SWR 規則。
  - `frontend-design`：僅作版面層次與互動參考，不得覆蓋 `web/src/styles/tokens.css` 硬體實驗室深色主題。

## 維護原則

- `AGENTS.md` 仍是架構與驗證規則的單一事實來源；規則改變時同步更新相關 Agent。
- 每個 Agent 只保留完成其角色所需的工具；審查 Agent 不配置 `edit`，僅執行非破壞性唯讀驗證。
- 新增 Agent 時使用 `.github/agents/<name>.agent.md`，並提供包含觸發情境的 `description`。
