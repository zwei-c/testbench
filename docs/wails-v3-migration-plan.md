# Testbench 遷移至 Wails v3 計畫（Clean Cut）

- 文件狀態：草案 v3（Clean Cut；依使用者回饋移除所有 legacy 相容與過渡設計）
- 制定日期：2026-12-22
- 目前基準：Testbench `v0.3.6`、Wails `v2.17.1`
- 目標框架：Wails `v3.1.x`（`v3.0.0` 已於 2026-10-25 發布；截至本文件日期 `v3.1.0` 為最新穩定版，不採用 nightly）
- 原則：**不再維護 v2 路徑、不再引入過渡相容層；Wails v3 是唯一的桌面執行環境、唯一的視窗系統、唯一的 Go↔前端傳輸層。**
- 執行方式：由 agent 依 Phase 相依順序連續實作。

---

## 1. 決策摘要

這次遷移不是把 UI 外殼換掉而已。舊架構中為了繞過 Wails v2 單視窗限制而存在的整套機制，會一併刪除，而不是搬到 v3 後繼續保留：

- 刪除 loopback HTTP/SSE/WebSocket server、認證 token、CORS / Origin 白名單與 `StaticFS`
- 刪除 Wails v2 bindings、`window.go` 與所有 `wailsrt.*` 用法
- 刪除 Popout runtime 注入、外部連結 bridge、自訂 WebView2 視窗與 Popout HTTP API
- 刪除自訂 updater 的自我替換流程，改用 Wails v3 `app.Updater`
- 刪除靠視窗 class / 標題尋找主視窗、restore guard 等 Wails v2 時代的 Win32 繞路
- 刪除前端 browser-only / desktop 雙模式，前端只在 Wails v3 runtime 執行
- 刪除不再使用的 Desktop bindings 與 wrapper（例如沒有呼叫端的 SFTP save bindings）

不保留「Phase 中間先雙軌」、「v3 主視窗 + 舊 Popout」、「純瀏覽器 fallback」這類折衷方案。遷移在獨立分支進行；在完成前不合併、不發布，完成後舊路徑直接消失。

仍然保留的是**產品需求與平台必要**，不是 legacy 相容：

- SQLite schema、備份格式、資料目錄與 Portable 行為（避免使用者資料遷移風險）
- SSH / SFTP / VNC / RDP / Edit 的核心 Go 邏輯
- RDP 的 `mstscax.dll` ActiveX 嵌入（Windows / Wails 無法取代這部分，只能更換視窗整合方式）
- Windows-only 桌面定位與純 Go 核心的零 CGO 建置邊界

---

## 2. 目標架構

```text
Testbench Process（唯一 Wails v3 Application）
│
├─ Wails v3 Application
│   ├─ Window "main"
│   ├─ Window "popout-<windowId>"
│   ├─ Services（generated bindings）
│   │   ├─ HostsService / CredentialsService / FoldersService
│   │   ├─ SettingsService / SnippetsService
│   │   ├─ SessionsService / SftpService / BackupService
│   │   ├─ RdpService / VncService / EditService
│   │   ├─ AuthChallengeService / PopoutService / DesktopService
│   │   └─ （必要的）UpdaterService：薄封裝 app.Updater
│   ├─ Event Bus（typed Wails events）
│   ├─ GoStreams（Wails v3 StreamConn）
│   │   ├─ terminal I/O（取代 /ws/sessions/{id}）
│   │   └─ VNC（noVNC WebSocket-like adapter；Phase 0 驗證）
│   ├─ app.Updater（GitHub Releases provider + SHA-256 驗證）
│   ├─ app.Dialog / app.Clipboard / app.Browser / app.SingleInstance
│   └─ Window event hooks（closing / move / resize / focus）
│
└─ Go Core（不含桌面傳輸與 Wails 依賴）
    ├─ internal/ssh、internal/rdp、internal/vnc、internal/edit
    ├─ internal/store、internal/crypto、internal/config
    └─ internal/version
```

### 2.1 通訊邊界

| 舊機制 | Wails v3 目標 |
| :--- | :--- |
| REST `/api/*` | Wails v3 Service methods + generated bindings |
| SSE（auth / RDP / Edit / Popout / SFTP / Updater 等） | Wails v3 Events |
| WebSocket `/ws/events` | Wails v3 Events |
| WebSocket `/ws/sessions/{id}`（PTY binary） | Wails v3 GoStream（雙向 binary stream）；固定 stream name + 握手帶 session id |
| WebSocket `/ws/vnc/{id}` | Wails v3 GoStream + noVNC 的 WebSocket-like adapter；需驗證 `_rawChannel` 與高頻輸入延遲 |
| SFTP 上傳 | Wails v3 `EnableFileDrop` + `WindowFilesDropped`（原生絕對路徑）或 `app.Dialog`；由 Go 直接讀取本機檔案並串流上傳，進度/取消用 Events |
| SFTP 下載 / ZIP | 由 Service 直接寫入 Wails native dialog 選定的本機路徑；不再經 frontend Blob 或 GoStream |
| 檔案對話框 / 資料夾選擇 | `app.Dialog`（資料夾用 `OpenFileWithOptions` 的 directory 選項） |
| 剪貼簿 / 開外部連結 | `app.Clipboard` / `app.Browser` |
| 自訂 updater API / SSE / apply helper | `app.Updater` + GitHub provider（`ChecksumAsset: "SHA256SUMS.txt"`；Release 資產改用包含 platform/arch 的標準命名，例如 `testbench-windows-amd64.exe`，使用預設 AssetMatcher） |
| Popout HTTP API / SSE | `PopoutService` + Wails Events + `app.Window` |
| loopback token、CORS、`AllowedOrigins` | 全部刪除；改由 Wails v3 的 asset-server-bound transport 保護 |

**前端不再有「沒有 Wails runtime 也能跑」的模式。** 開發時使用 `wails3 dev`；一般瀏覽器不再是支援的執行環境。前端單元測試以 service mock 進行，不保留 `isDesktop()` / `hasDesktopBindings()` / `window.open` fallback。

GoStream 不支援動態 URL 路由；terminal / VNC 各自註冊固定 stream name，連線後以首個控制 frame（或 service method）帶入 `session_id` / `panel_id` 完成握手與驗證，不暴露任何本機 TCP port。

### 2.2 視窗與 Popout

- 主視窗與所有 Popout 都是 Wails v3 `WebviewWindow`，由 `PopoutService` / 視窗管理層建立與管理。
- Popout 仍使用 `?popout=1&...` query 載入同一個前端，但不再需要 runtime injection、token 或 bridge。
- 關閉流程：
  - 主視窗關閉 = 關閉整個 App；需有全域 `appShuttingDown` 狀態與關閉 hook，避免已確認的退出被 Popout 的 `close_requested` 擋住。
  - 主視窗與 Popout 的關閉確認、未上傳編輯確認都用 Wails v3 的 window closing hook 與對話框完成。
- Wails v3 的視窗 API 以 `NativeWindow()` 提供原生 HWND；主視窗 HWND 在 `ApplicationStarted` / 視窗建立完成後取得，Popout 要等 HWND 非零後才交給 xRDP。
- Popout 既有產品行為要重新實作在 Wails v3 事件上，而不是保留舊 Win32 message loop：
  - xRDP 疊加視窗要在 `WindowDidMove` / `WindowDidResize` / `WindowMinimise` / `WindowRestore` / DPI 變更時呼叫 `NotifyPopoutMoved`。
  - xRDP Popout 關閉前要先隱藏並切回 `WindowModeEmbedded`，再讓 Wails 關閉視窗。
  - 原生暗色標題列、最小尺寸、初始位置與多螢幕位置限制使用 Wails v3 window options / window events。
  - Popout 的 WebView2 設定（`ClipboardRead`、預設右鍵選單、瀏覽器快捷鍵、`msSmartScreenProtection` 等）以 Wails v3 的 permissions / window options / Windows feature options 重新設定。
- 跨視窗拖放需要判斷 Z-order 與游標所在的最上層視窗；Wails v3 的 Window / Screen 矩形不足以處理被其他視窗或 RDP host 遮擋的情況。允許保留最小 Win32 `GetCursorPos` + `WindowFromPoint` + `VK_ESCAPE` 呼叫，但比對對象改為 Wails `NativeWindow()` HWND 集合，**不沿用**舊的 class / title 判斷流程。

### 2.3 RDP / xRDP

- 只保留 `mstscax.dll` ActiveX 嵌入與相關 COM/Win32 程式碼，這是 Windows RDP 整合的平台必要實作。
- 移除 `findMainWindowHWND()` 的「標題等於 Testbench」搜尋；主視窗與 Popout 的 HWND 都由 Wails v3 明確提供。
- 移除舊 `window_restore_windows.go`（燈號式最小化還原 workaround）；先在 Phase 0 實機確認 Wails v3 是否已處理 WebView2 還原問題。
  - 若仍發生，實作 Wails v3 的 window event / `WndProcInterceptor` 解法，不把舊 class-name 列舉程式碼搬進來。
- `UseVisualHosting` 等 v3 Windows 選項需針對 `mstscax` 疊加視窗、DPI、Popout 嵌入做實機驗證。

### 2.4 建置與前端

- 採用 Wails v3 官方建置流程（`wails3` / `Taskfile.yml`）；移除 go-winres、v2 `desktop` build tags 與 Makefile 內的 v2 建置流程。CI 改用 v3 任務；如保留 Makefile，只能作 CI 呼叫任務的薄入口，不得再保有 v2 建置邏輯。
- 前端目錄改為 Wails v3 慣例的 `frontend/`（由目前 `web/` 遷移）；建置產物由 Wails v3 標準流程處理，移除自訂 `web/embed.go` 與 v2 AssetServer 設定。
- 加入 `@wailsio/runtime`，bindings 產生到 `frontend/bindings`（或 Wails v3 標準位置）；generated files 提交版控並在 CI 檢查無 drift。
- 移除 `window.go`、`apiBaseUrl`、`X-Testbench-Token`、`localStorage` 中的舊 runtime 設定與所有 `/api`、`/ws` 路徑。
- 前端狀態管理改為呼叫 generated service bindings；server push 改為 `Events.On`；terminal/VNC 改接 Wails v3 Stream API。

### 2.5 官方 API 對齊原則

所有新程式碼以 Wails v3.1.x 官方文件（<https://wails.io/reference/application/>）與同版本原始碼的公開 API 為準，不直接依賴私有欄位或未文件化行為：

- 應用程式建立：`application.New(application.Options{...})`、`app.Run()`
- 服務註冊：`application.NewService`、`application.Options.Services`
- 視窗：`app.Window.NewWithOptions`、`WebviewWindowOptions`、`WebviewWindow` 公開方法
- 事件：`app.Event.Emit` / `app.Event.On`、`application.RegisterEvent[T]`
- 串流：`app.HandleStream`、`application.StreamConn` 公開方法
- 對話框：`app.Dialog.SaveFileWithOptions` / `OpenFileWithOptions` / `MessageDialog`
- 剪貼簿與瀏覽器：`app.Clipboard`、`app.Browser`
- Updater：`app.Updater` 與 `pkg/updater`
- 生命週期：`Window.RegisterHook(events.Common.WindowClosing, ...)` 的 `Cancel()`、`app.OnShutdown`、`ShouldQuit`

服務層若需要 Wails 能力，透過 `internal/desktop` 的 adapter interface 注入（例如 `EventSink`、`StreamRegistrar`、`SavePathPicker`），不把 Wails runtime 帶入核心 Go 套件；`internal/desktop` 的 service struct 保持純 Go，方便跨平台測試。

---

## 3. 必須刪除的 legacy 清單

| 現有檔案 / 機制 | 處置 |
| :--- | :--- |
| `internal/server` 的 HTTP/SSE/WS、`loopbackAuthMiddleware`、token、CORS、`AllowedOrigins`、`StaticFS` | 刪除；handler 內的業務邏輯移到 Wails v3 Services / domain layer |
| `web/src/api/client.ts`、`web/src/api/eventHub.ts`、所有 SSE / WebSocket / fetch('/api') 呼叫 | 刪除，改用 generated bindings、Events、Streams |
| `cmd/desktop/app_windows.go` 的 `DesktopApp` Wails v2 binding 與所有 `wailsrt.*` | 刪除，改為 Wails v3 Services |
| `cmd/desktop/main_windows.go` 的 `wails.Run(&options.App{...})`、`OnStartup`/`OnBeforeClose`/`OnShutdown` v2 lifecycle | 改寫為 `application.New` + window hooks + `app.Run` |
| Popout runtime 注入、`__TESTBENCH_POPOUT_RUNTIME__`、`__TESTBENCH_OPEN_EXTERNAL_URL__`、`RuntimeInjectConfig`、`popoutRuntimePayload`、`e.Init` 注入腳本 | 刪除 |
| `internal/popout/popout_windows.go` / `popout_other.go` 的自訂視窗建立、Win32 message loop、restore guard、外部連結 message bridge | 刪除；Popout 改由 Wails v3 視窗與 `PopoutService` 管理 |
| `/api/popout/*`、`popout` SSE events、popout event hub | 刪除，改為 `PopoutService` 方法與 Wails Events |
| `cmd/desktop/window_restore_windows.go` 的 class name 搜尋與 1px nudge workaround | 刪除；以 Wails v3 window event / native behavior 取代，必要時另寫 v3 原生 workaround |
| `internal/rdp/embed_windows.go` 的 `findMainWindowHWND()` 標題搜尋 | 刪除；改由 Wails 主視窗 `NativeWindow()` 注入 |
| 自訂 `internal/updater` HTTP API / SSE / `cmd/desktop/updater_windows.go` apply helper / `--apply-update` 流程 | 改用 Wails v3 `app.Updater` + GitHub provider + `SHA256SUMS.txt`；移除自訂自我替換程式 |
| `window.go`、`DesktopAppBindings`、`hasDesktopBindings()`、`isDesktop()`、browser-only fallback、Popout runtime fallback | 刪除；前端假設 Wails v3 runtime 永遠存在 |
| 未使用的 `SaveSFTPFile` / `SaveSFTPDirectoryZip` wrappers 與 Go 方法 | 刪除，不搬進 v3 Service |
| `go-winres`、v2 `-tags desktop,production`、Makefile 內的 v2 建置流程、`web/embed.go` 自訂 embedding | 改為 Wails v3 標準 build / assets / Taskfile |
| `github.com/wailsapp/wails/v2`、`github.com/wailsapp/go-webview2` | 無條件從 go.mod 與程式碼移除；repo 內只剩 `internal/popout` 使用 go-webview2，該套件遷移後即無需保留 |

**CI 加入禁止回歸的 grep gate**：不得再出現 `/api/`、`/ws/`、`X-Testbench-Token`、`window.go`、`wailsrt.`、`__TESTBENCH_POPOUT_RUNTIME__`、`RuntimeInjectConfig`、`wails/v2`、`go-webview2`、`wailsWindow`、`findMainWindowHWND` 等舊機制（測試資料除外需明確 allowlist）。

---

## 4. 分階段計畫

> 這是 Clean Cut 遷移：Phase 1 之後到 Phase 4 之間，主線功能可能暫時無法完整啟動；所有工作都在獨立分支進行，不維護可發布的中間版本。

### Phase 0 — Wails v3 能力 Spike

**驗證項目**

1. `application.New` / `app.Run` / 多視窗建立 / window options / frameless / `--wails-draggable`。
2. `application.New` 的 single-instance 鎖時機與 `UniqueID` 依 `cfg.DataDir` 雜湊；第二實例不得先初始化 core/SQLite；主視窗關閉與 Popout 關閉狀態機；Wails Updater 重啟時跳過未存檔確認。
3. `WebviewWindow.NativeWindow()` 的可用時機；主視窗與 Popout HWND 注入 `mstscax` RDP 嵌入與 xRDP 疊加。
4. Wails v3 GoStream 雙向 binary 串流（終端 PTY 流量與 backpressure）；固定 stream name 傳入 `session_id` 的握手方式。
5. noVNC 接上 Wails v3 GoStream 的 WebSocket-like adapter，量測延遲抖動並檢查 `_rawChannel` 相容性。
6. Wails v3 Events 取代所有 SSE/WS 事件流（注意：部分舊 SSE handler 目前已是死碼，刪除即可）。
7. Wails v3 `app.Updater` GitHub provider + `SHA256SUMS.txt`；確認 release 資產改為標準 platform/arch 命名（例如 `testbench-windows-amd64.exe`）可被預設 AssetMatcher 選擇，以及檢查/下載/套用三段 UX、唯讀目錄/更新失敗處理。
8. Wails v3 dialogs（file/folder/message）、clipboard、browser、single instance、window events。
9. Wails v3 視窗的 minimize/restore 行為；確認不需再搬 `window_restore_windows.go`。
10. 純 Go core 套件與 Wails v3 的 build tag / Linux CI / Windows cross compile 邊界。
11. SFTP 上傳的 `EnableFileDrop` / `WindowFilesDropped` / Dialog 原生檔案路徑流程，取代 XHR FormData 與 browser 目錄拖放。
12. cross-window 拖放的 Z-order hit-test 與 `UseVisualHosting` 對 `mstscax` owned `WS_POPUP` 的相容性。

**完成條件**

- 每個項目都有可運作的 Spike 或明確否決理由。
- 任何硬阻斷（特別是 GoStream/noVNC、RDP HWND、Updater）必須先解決或重新評估，不進入後續 Phase。
- 不保留 v2 fallback 作為 Phase 0 失敗的替代方案。

### Phase 1 — 專案結構與工具鏈重置

- 加入 `github.com/wailsapp/wails/v3`、`@wailsio/runtime`，產生 bindings。
- 前端目錄由 `web/` 遷移至 `frontend/`；建立 Wails v3 標準 `build/` 與 Taskfile。
- 移除 go-winres、v2 `desktop` tags、Makefile v2 build 流程、自訂 asset embedding；更新 CI 與 AGENTS/README。
- 設定 `wails3 dev` / `wails3 build`、bindings 產生與 Windows resource build。
- 建立 `frontend` 的 service/event/stream 型別 contract（Go structs + TypeScript types）與 service layer 骨架。
- 先建立最小可運作的 v3 Shell（主視窗 + 一個 service + 一個 event + 一個 stream），再進入功能切片。
- 確認 Linux 上仍可 `go test`、`go vet`，Windows 可交叉編譯；Wails-only 程式碼維持 Windows-only 邊界。

### Phase 2 — Services / Events / Streams 垂直切片重寫

> 不要先做完所有後端再改前端。以下每個 domain 採垂直切片：Go service + generated binding + 前端 store/component + 事件/串流 + 測試一起完成，再進入下一個 domain。Phase 3 只保留跨切面的 transport 清理與前端收尾。

依 domain 逐個把 HTTP handler 內的商業邏輯抽成 Wails v3 Services，最後刪除 `internal/server`：

1. **Settings / Snippets / Folders / Credentials / Hosts**
   - CRUD、驗證、錯誤碼與服務層單元測試；generated bindings。
2. **Sessions / Terminal**
   - Session lifecycle、PTY 建立/重連、binary GoStream、resize/input/output、cancellation/cleanup。
   - 取代 `/ws/sessions/{id}` 與所有 session REST endpoints。
3. **SFTP / Downloads / Transfers / Backup**
   - SFTP list/mkdir/rename/remove/chmod/edit、進度事件。
   - 上傳改用 Wails v3 `EnableFileDrop` + `WindowFilesDropped` 或 native dialog 取得本機路徑，由 Go 串流讀取，不再用瀏覽器 FormData/XHR；目錄拖放需另驗證。
   - 下載/ZIP 直接寫入 Wails dialog 選定的本機路徑；移除 browser Blob / save-token 流程。
   - 備份匯出/匯入改為 Service + Wails Dialog。
4. **RDP**
   - EmbedManager 操作改為 Service；狀態/事件改 Wails Events；主視窗 HWND 明確注入；移除 title lookup。
5. **VNC**
   - RFB 驗證、session、noVNC stream adapter、事件。
6. **Edit**
   - 外部編輯器開啟、檔案監控、衝突/同步事件改用 Wails Events；移除 SSE。
7. **Auth challenges**
   - 認證挑戰事件與回應改 Service + Events。
8. **Popout**
   - 多分頁/多視窗狀態機、Wails window 建立/焦點/關閉、事件；移除 `/api/popout/*`。
9. **Updater**
   - 以 `app.Updater` + GitHub provider + `SHA256SUMS.txt` 取代自訂 updater；Release 資產改用 platform/arch 標準命名並使用預設 AssetMatcher；前端改接收 Wails 更新事件並維持三段式 UX（檢查/下載/套用）。

**完成條件**

- `internal/server` 不再存在於桌面執行路徑；全部 Go 單元測試改為 service-level 測試。
- 沒有 `/api/*`、`/ws/*`、`/sse` 或 loopback token 的 Go 程式碼。
- Event payloads / stream protocols 有明確型別與測試。

### Phase 3 — 前端 transport 全面重寫

- 刪除 `api/client.ts`、`api/eventHub.ts`、所有 fetch/SSE/WebSocket 與 token/API base URL 處理（依 Phase 2 的垂直切片逐 domain 移除）。
- 所有 Zustand stores / components 改呼叫 generated bindings。
- 所有 server push 改為 `Events.On`；移除輪詢與 SSE fallback。
- 終端機 xterm.js 改接 GoStream（binary frame、backpressure、reconnect）。
- noVNC 改接 Wails v3 Stream adapter（Phase 0 結果）。
- 移除 `isDesktop()`、`hasDesktopBindings()`、`isPopoutWindow()` 的 runtime 雙模式分支；Popout 只由 URL 判斷。
- 移除所有瀏覽器下載 Blob / localStorage token / `window.open` fallback。
- 前端測試改以 service mock 與事件模擬，不再依賴瀏覽器或 loopback server。

### Phase 4 — 視窗、Popout、RDP 與 Windows 整合

- 完成 Wails v3 主視窗啟動與所有 window options。
- 完成 Wails v3 Popout 視窗管理（取代 `internal/popout` 自訂視窗實作與 HTTP API）。
- RDP / xRDP 以 `NativeWindow()` HWND 與 Wails window events 整合；實作關閉回收、移動/縮放/DPI 同步。
- 移除 `window_restore_windows.go` 舊 workaround；如有需要，實作 v3 原生解法。
- 設計並實作跨視窗拖放（Wails Window/Screen API 優先；必要時最小 Win32 cursor API）。
- 移除 `go-webview2` 與舊 WebView2 初始化設定；以 Wails v3 options 重建等價安全/體驗設定。
- 驗證 Fake backend 不再需要；Popout 測試改為 Wails v3 可測的狀態機與 service 測試。
- 補上 Wails Updater 重啟時的關閉流程 bypass、Portable `UniqueID` 依 DataDir 雜湊與不同資料目錄並存驗證。

### Phase 5 — Legacy 清除與一致性稽核

- 全 repo 搜尋並刪除 legacy 清單中的所有檔案、import、依賴、設定與文件描述。
- CI grep gates、dependency check、建置與交叉編譯。
- 更新 AGENTS.md、README、CHANGELOG、架構文件；更新所有「Wails v2 / loopback server / Popout bridge」敘述。
- 確認 go.mod / go.sum 只剩 Wails v3 與實際需要的依賴。

### Phase 6 — 驗收、穩定性與發布

- 第 5 節完整驗收；Windows 實機測試矩陣。
- 多視窗、多分頁、長時間執行與資源洩漏測試。
- Updater 端到端（GitHub release、SHA256SUMS.txt、替換、重啟）。
- 安全檢查：正式版關閉 DevTools/右鍵檢查、無 loopback port/token、無 CORS 白名單、無敏感資訊外洩。
- 發布 `v0.4.0`（或團隊決定版本）。

---

## 5. 測試與驗收

### 5.1 CI 必過

```bash
# 前端（frontend/）
npm run build
npm test

# Go
go test -race -count=1 ./...
go vet ./...
GOOS=windows GOARCH=amd64 go vet -tags production ./...

# Wails v3 建置（含 bindings、syso、frontend、Windows binary）
make build-windows

# bindings 一致性
# 產生 bindings 後 git diff 應為空（以固定 Wails CLI 版本）
```

另加入：
- Linux CI 使用 `GOOS=windows` 產生 bindings 的方式（Service 型別需可被 generator 掃到）。
- legacy grep gate（見第 3 節）。
- Windows runner 上實際啟動與基本 smoke test（若 CI 成本可接受）。

### 5.2 Windows 手動驗收清單

1. **啟動與資料**
   - 首次啟動、Portable、資料目錄、WebView2 未安裝錯誤。
   - 第二實例啟動會喚起主視窗；不同 Portable 資料目錄可同時啟動。
2. **主視窗與視窗控制**
   - Frameless 拖拉、最大化/最小化/還原、DPI 125%/150%、雙擊標題列不重複觸發。
   - 關閉主視窗確認流程；關閉後所有 Popout 一起結束。
3. **SSH / 終端**
   - 多分頁、固定尺寸、字體縮放、搜尋、同步輸入、斷線自動重連。
   - xterm 透過 GoStream 的輸入/輸出/重連與 backpressure。
   - TUI 滑鼠選取模式、Shift 拖曳、複製/貼上、右鍵。
   - 一般 URL / OSC 8 連結以系統預設瀏覽器開啟。
4. **Popout**
   - SSH 分頁彈出、附加、拖出/拖入、收回、關閉確認、多個 Popout。
   - 獨立 SFTP 側邊欄、剪貼簿、文字選取模式、最小化/還原、多螢幕位置。
   - Popout WebView2 右鍵/快捷鍵/剪貼簿權限行為。
5. **RDP / xRDP**
   - 主視窗內嵌 RDP、Popout xRDP、native/embedded 模式切換、動態解析度。
   - 移動/縮放/最小化/還原/DPI 時 RDP 疊加視窗同步。
   - xRDP Popout 關閉前收回 RDP host window。
   - 鍵盤/滑鼠焦點、`Ctrl+Alt+Home`、密碼不落地。
6. **VNC**
   - VNC 驗證、noVNC 影像/滑鼠/鍵盤/剪貼簿、與 SFTP 側邊欄連動、輸入延遲。
7. **SFTP / Backup / Edit**
   - SFTP 列表/上傳/下載/ZIP/轉移/進度/取消/重試。
   - 上傳使用 native file drop / dialog；下載直接寫入 native dialog 路徑，不再有 browser Blob。
   - 備份匯出/匯入、外部編輯器同步、衝突處理、未同步關閉確認。
8. **Updater**
   - 檢查 GitHub Releases、下載、SHA-256 驗證、替換、重啟；失敗/取消/網路中斷處理。
9. **安全與邊界**
   - 無 loopback HTTP/SSE/WS 端點，也沒有 token 或 CORS 白名單可供其他行程存取。
   - 正式版 DevTools/右鍵檢查關閉。
   - 多視窗關閉、主機刪除、備份還原、程式退出後無殘留 goroutine/hwnd/session。

### 5.3 效能與資源

- 主視窗 + 3 個 Popout 閒置 CPU/記憶體正常。
- GoStream 吞吐/延遲與原本 WebSocket 接近；高流量終端不卡 UI、不無界成長。
- 視窗開關、重連、Stream 關閉後無洩漏。

### 5.4 Windows 實機驗證結果（2026-12-22）

環境：Windows Server 2022 Datacenter（Build 20348，`WINDOWS-VQFMUP9`）、WebView2 Runtime 159.0.4402.78、Testbench v0.4.0（`bin/testbench.exe`，約 20.6 MB）、RDP 1024×768 互動工作階段；RDP 目標以同機第二個本機帳號 `rdptest` 實測，VNC 目標為 Linux TigerVNC 1.9.0（`Xvnc`，經反向 SSH 隧道映射至 Windows `127.0.0.1:5902`）。

已驗證：
- **啟動與 UI**：Wails v3/WebView2 首次啟動、Asset Server 載入新前端、主要版面/深色主題/版本顯示（v0.4.0）、主機與憑證建立、設定與 Updater 頁面。
- **SSH / SFTP / 終端**：SSH 終端輸入輸出；`for /L %i in (1,1,5000)` 大量輸出約 4 秒內完成且提示字元恢復；視窗最大化/還原後終端 cols/rows 同步（86×37），確認 resize 控制框正常。SFTP 列表、搜尋、原生上傳對話框（檔案）與資料夾選擇取消、原生儲存對話框下載（26 bytes 內容一致）、傳輸佇列完成狀態。
- **RDP / xRDP**：以 `rdptest` 內嵌 Windows RDP 成功顯示遠端桌面；native popout 可切出並自動回到 embedded；xRDP 模式使用 Wails v3 Web Popout，RDP host 以 `NativeWindow()` HWND 疊加、popout 內 SFTP 側邊欄可用；關閉 popout 後 RDP host 回到主視窗 embedded 且 App 持續運作；主視窗最大化/還原時 RDP 疊加區域同步，日誌無新錯誤。
- **Popout**：SSH Popout 終端可輸入、SFTP 側邊欄可用；close_requested 確認可取消後再次關閉；收回主視窗後面板回主視窗；主視窗關閉（WM_CLOSE）會同步關閉已開啟的 SSH Popout 並結束行程（無殘留）。
- **VNC**：VNC 憑證帶入、RFB 握手成功、noVNC 固定 stream 連線，以 Xvnc 背景色變更確認畫面即時更新。
- **Updater**：Wails `app.Updater` + GitHub provider 檢查成功（顯示 v0.4.0 已是最新、上次檢查時間與自動檢查設定）。發布 v0.4.0 後另以 Wails GitHub provider 對真實 Release 驗證：`CurrentVersion=0.3.9` 可選中 `v0.4.0` 的 `testbench-windows-amd64.exe`，`SHA256SUMS.txt` digest 與下載檔 SHA-256 相符。
- **生命週期**：同一互動工作階段啟動第二實例，第二實例退出且僅保留原行程與單一主視窗；Portable 模式以 `<exe>/data` 建立 DB/log/WebView2 資料並顯示 `Portable · v0.4.0`；原生檔案對話框附掛作用中視窗，能顯示於 topmost 上方；RDP 連線初期不再對 `updateBounds` 產生 `not found` binding 錯誤。
- **bounds 競態修正後複測**：修正 `embedLaunchingPanels` 期間的 bounds 同步與 `connected/active` 補同步後，於 RDP 連線期間立即最大化/還原主視窗，連線完成後 RDP 疊加區域仍正確對齊面板，日誌無新錯誤。

尚未涵蓋（後續或發布前補驗）：
- Wails Updater helper 替換與重啟（已以 Wails GitHub provider 對真實 v0.4.0 Release 驗證檢查、下載與 SHA-256 比對；Windows helper 自我替換與重啟流程未實測）。
- Linux xrdp 實際伺服器（本次以 Windows 目標強制 xrdp 模式驗證 popout/HWND 路徑）；RDP 遠端鍵盤/滑鼠、`Ctrl+Alt+Home` 與遠端剪貼簿。
- VNC 滑鼠/鍵盤/剪貼簿與延遲、App 內建 SSH tunnel 路徑、VNC Popout。
- DPI 125%/150% 與多螢幕、Popout 拖曳/縮放/最小化/還原與多 Popout 同時開啟。
- TUI 滑鼠選取/複製貼上、終端搜尋/同步輸入/斷線重連。
- SFTP 資料夾上傳、ZIP、OS 拖放上傳、遠端互傳、取消/重試；Backup 匯出/匯入；外部編輯器同步/衝突/未同步關閉確認。
- Portable 與預設資料目錄同時啟動（不同 UniqueID）與跨工作階段單一實例（Wails 單一實例以工作階段為界，跨 session 啟動非產品使用情境）。
- xRDP Popout 內 WebView 的「收回主視窗」按鈕在點擊遠端桌面後受 ActiveX 滑鼠擷取影響，未能在遠端自動化中成功點擊；已改用視窗關閉 X 驗證同一收回路徑（RDP host 回到 embedded、App 存活）。
- RDP `open()` 返回時 state 仍可能是 `connecting`；`launching` 期間被略過的 bounds 會等 `connected`/`active` 事件才補同步，最長約 1 幀 + IPC 的短暫時序（不造成持續錯位或 occlusion 追蹤失效，列為已知低風險）。

---

## 6. 主要風險

| 風險 | 影響 | 對策 |
| :--- | :--- | :--- |
| Wails v3 GoStream 對終端 binary 流量/backpressure 不適合 | 高 | Phase 0 先做 PTY 吞吐、重連與固定 stream 握手 Spike；不足時先在 Phase 0 解決或重新評估 |
| noVNC 無法直接接 Wails v3 Stream 或延遲過高 | 高 | Phase 0 驗證 WebSocket-like adapter / `_rawChannel`；若不可行，設計另一個不暴露 loopback port 的 Wails-native transport，不得退回舊 loopback WebSocket |
| 將 loopback API 全部改為 Services 工程量大 | 高 | 依 domain 分階段抽取；每階段保留 service 單元測試；不分心做 UI 重設計 |
| Wails v3 Updater 與現有更新流程/資產命名有差異 | 中高 | Phase 0 比對 GitHub provider/checksum/replace 行為與資產匹配；以 Wails v3 API 重做 UI，不搬舊 helper |
| RDP ActiveX 與 Wails v3 視窗整合 | 高 | 使用 `NativeWindow()` 與 window events；Phase 0 實機驗證 embed/popout/close/DPI |
| 跨視窗拖放與游標命中（Z-order） | 中 | Wails Window/Screen API 不足以判斷被遮擋視窗；保留最小 Win32 `GetCursorPos` + `WindowFromPoint`，但以 Wails HWND 集合判斷 |
| 高併發事件同步（原本 SSE/WS 行為） | 中高 | Wails Events 有序派送；大型 payload 用 Stream，不經 event；補壓力測試 |
| 遷移期間主線不可用 | 中 | 在獨立分支完成；不發布中間版本；以 v0.3.x tag 作為唯一回滾點 |
| 框架 API 變動 | 中 | 固定 v3.1.x；不追 nightly；避免私有 API |
| 重複程式碼/舊測試 | 中 | Phase 5 強制 legacy grep gate；舊 HTTP handler 測試隨 server 一起刪除 |

---

## 7. 回滾策略

- 單一 feature branch，Phase 1–5 期間不合併主線。
- 不提供 v2/v3 雙軌執行、混合視窗或 runtime fallback。
- SQLite schema / 備份格式不變；若需回滾，直接回到 `v0.3.x` release tag，使用者資料可沿用。
- 若 Phase 0 或 Phase 2 發現硬阻斷，停止遷移並重新評估，不以 temporary workaround 出貨。

---

## 8. 待確認決策

1. 是否接受這次 Clean Cut 的範圍；特別是移除 loopback API、自訂 updater 與自訂 Popout 視窗實作。
2. Wails v3 Updater 是否作為唯一更新機制（推薦：是）；若產品必須保留現有更新 UI，則只保留 UI，底層仍全面改用 `app.Updater`。
3. 前端目錄是否改為 Wails v3 慣例 `frontend/`（推薦：是；一次機械式遷移）。
4. 建置是否全面改用 Wails v3 Taskfile/CLI，移除 Makefile 內的 v2 建置流程與 go-winres（推薦：是）。
5. 若 GoStream 在 Phase 0 證明無法滿足 VNC 即時性或終端吞吐，需另外設計不暴露 loopback port 的 Wails-native transport（不得退回舊 loopback WebSocket）；此決策需在 Phase 0 定案。

---

## 9. 起始工作清單

- [ ] 建立 v0.3.6 baseline 與分支，凍結新功能。
- [ ] 開始 Phase 0 Spike（Service/Event/Stream、GoStream terminal、noVNC adapter、Updater、NativeWindow/RDP、window lifecycle）。
- [ ] 確認所有 Phase 0 阻斷項的結論與決策，再開始 Phase 1。

---

## 10. 審查與修訂紀錄

- 2026-12-22：`agy -p` 獨立審查指出原計畫過度保留 v2 生命週期假設、Popout/xRDP 細節不足與階段順序問題；已於 v2 修訂。
- 2026-12-22：使用者回饋「不希望有遷就 legacy 的作法」；本版（v3）全面移除以下折衷：
  - 不再保留 loopback HTTP/SSE/WS API、token/CORS/StaticFS
  - 不再保留 Popout runtime injection、外部連結 bridge、舊 Popout backend 或過渡雙軌
  - 不再保留自訂 updater、go-winres/v2 build flags、class/title-based HWND 搜尋與舊 restore guard
  - 不再保留 browser-only / `isDesktop()` fallback
  - 不再以「Phase 中間先相容」作為交付方式；改為單一分支 Clean Cut 遷移
- 2026-12-22：`agy -p` 第二輪審查（Clean Cut v3）指出 SFTP 上傳/原生拖放、GoStream 動態路由與 noVNC 延遲、Updater 資產命名/UX、Phase 0 範圍與垂直切片順序、cross-window Z-order 等遺漏；已併入本版。
- 2026-12-22：`agy -p` Phase 0 review 指出 Spike 僅完成編譯層、缺少 typed event 發出 / Stream context / close hook / helper mode / file drop / updater control-flow 驗證，且不應以自訂 AssetMatcher 遷就舊資產命名；Spike、報告與本計畫已修正。Windows 實機驗證項目仍列為 Phase 0 尚未完成部分。
- 2026-12-22：依使用者要求，新增「2.5 官方 API 對齊原則」；新程式碼只使用 Wails v3.1.x 公開的 `application` API（服務、事件、Stream、Dialogs、Clipboard、Browser、Updater、視窗生命週期），Wails adapter 透過介面注入，不將 runtime 依賴帶入核心套件。
- 2026-12-22：完成 Services/Events/Streams 主幹、Wails v3 root entry（`main_windows.go`）、generated bindings 與前端 transport 重寫；移除 `cmd/desktop`、`internal/server`、`internal/updater`、自訂 Popout backend、title-based HWND 搜尋與 browser fallback。`wails3 task build` 已可產出 `bin/testbench.exe`。
- 2026-12-22：`agy -p` Phase 2/3 review 發現 Critical C-1..C-5、High H-1..H-5；已修正並補測試：
  - C-1：terminal `fitAndSync` 送出未加控制框前綴的 resize 訊息 → 統一走 `sendTerminalControl`，新增 `terminalFrames.test.ts`。
  - C-2：VNC GoStream 緩衝區零拷貝損毀與遠端斷線死鎖 → `WriteBinary` 複製 frame、`BinaryStreamConn.Close`、remote EOF 時關閉 stream、`ServeVNCHandshake` 先取得 session 才回 ready。
  - C-3：主視窗關閉／Updater 重啟／Popout 關閉狀態機 → 全域 `shuttingDown` 與 Popout `SetShutdownCheck`、SSH Popout 取消後可再次關閉、`CloseAll` 同步等待、主視窗關閉確認防重入並附掛主視窗。
  - C-4：原生檔案 drop 全域廣播重複上傳 → `EmitSFTFilesDropped` 單播來源視窗，前端再以 `mountedSurfaces` 過濾。
  - C-5：Windows 對話框取消被當成 500 → Picker 統一將 `cancelled by user` 正規化為取消。
  - H-1：GoStream 改固定 `terminal` / `vnc` stream + attach/ready 握手，移除動態 handler 註冊與 `StreamRegistrar`。
  - H-2：終端 remote 結束時關閉 StreamConn，前端收到 disconnected/error 即停止 ping 並關閉 socket。
  - H-3：Updater 補齊 download-started/verifying/installing 事件、`CantSelfUpdateReason`、canSelf 檢查與錯誤包裝。
  - H-4：CI 加入 bindings drift 檢查、以 `scripts/stamp-windows-version.py` 戳記版本、鎖定 amd64、修正 Wails CLI 安裝受 GOOS=windows 污染。
  - H-5：補 `internal/desktop` service/stream/error 測試與前端 stream frame/VNC handshake 測試。
  - 另修正 Medium：DualSftpPanel surface 註冊與衝突彈窗、第二實例 pendingShow、移除 `beforeunload`、Updater 靜默錯誤覆寫、高 DPI Popout 定位、eventHub snapshot/事件亂序，以及安裝目錄可寫性檢查。
  - SFTP 上傳改為 Wails native dialog / `WindowFilesDropped` 取得本機路徑，Go 端以 `UploadLocalFile` 串流讀取並發送進度事件；已移除瀏覽器 File/base64 上傳與 `UploadLocalFile(s)` 舊 API。
- 2026-12-22：完成上述修正後，`go test ./...`、`make test`（race）、`make vet`、`make vet-windows`、`npm run build`、`npm test`、`make bindings` drift 與 `make build-windows VERSION=0.4.0` 均通過。
- 2026-12-22：`agy -p` 小型複審確認 C-1（resize 控制框前綴）、C-2（VNC Send 複製與斷線死鎖）、C-3（Updater/Popout/main 關閉狀態機）、H-1（固定 stream + attach/ready 握手）、H-2（終端關閉與前端停 ping/close）均已修正；另發現 WailsSocket 在 CONNECTING 時 `send()` 會拋錯，已將 terminal/VNC attach 改至 `onopen` 送出並補前端測試。複審結論：無新 Critical/High。
- 2026-12-22：Windows 實機驗證（v0.4.0）完成上述主要桌面路徑（詳見 5.4）；修正 RDP 連線初期 `updateBounds` 造成的 `not found` binding 錯誤，並於新版本確認不再出現；另確認原生效檔案對話框附掛作用中視窗後可正常顯示於 topmost 上方。仍待補驗：Updater 真實 Release 替換、Linux xrdp 實機、DPI/多螢幕與多 Popout、TUI/SFTP/Backup/Edit 未列於 5.4 的細項。
- 2026-12-22：Windows 驗證後 `agy -p` 複審發現 1 個 High（`connecting` 期間跳過 bounds 且刪除 `embedVisiblePanels`，可能造成 RDP 蓋頁/錯位與 occlusion 失效）；已改為僅在 `embedLaunchingPanels` 期間略過 RPC、持續同步 visible，並於 launching 結束及 `connected`/`active` 時重新同步；修正後 agy 複審確認 High 已解決、無新 Critical/High（僅提出上述非阻斷的 1 幀時序細項），並於 Windows 以「RDP 連線期間最大化/還原」複測對齊與日誌無錯誤。
- 2026-12-23：提交 `499900c`、推送 `main` 與 lightweight tag `v0.4.0`；GitHub Actions `Build Testbench Desktop`（run 51216003599）build/release jobs 全數成功，發布 [v0.4.0](https://github.com/zwei-c/testbench/releases/tag/v0.4.0)，資產為 `testbench-windows-amd64.exe`（20,652,544 bytes）與 `SHA256SUMS.txt`，SHA-256 為 `88668d12b00645776d246b5e201db60dd9143162e9fe726ef4b8012dd36f30af`（與本地 `bin/testbench.exe` 相同）。另以 Wails GitHub provider 對真實 Release 驗證檢查、下載與 digest 比對通過。
- 2026-12-23：新增本機終端功能（`internal/localterm` ConPTY、`SessionsService.CreateLocalSession`、固定 `terminal` GoStream resolver、Popout/Snippet 整合、關閉回收）；雙欄傳輸改為開啟不自動建立 SFTP 連線；修正跳板 TOTP replay key 為 per-host/account；修正 Popout dispose 時本機終端 session 未回收。已於 Windows Server 2022 實機驗證本機終端、Popout、Snippet、雙欄延遲連線與 shell 回收。
- 2026-12-23：提交 `acbc7cf`、推送 `main` 與 lightweight tag `v0.4.1`；首次 CI（run 51247399877）在 Go tests 失敗，補上失敗測試 annotation（commit `7b96039`）並重跑（run 51248507414）成功後發布 [v0.4.1](https://github.com/zwei-c/testbench/releases/tag/v0.4.1)，資產為 `testbench-windows-amd64.exe`（20,728,320 bytes）與 `SHA256SUMS.txt`，SHA-256 為 `fb7ee26090db591a11548e0547f05be94bd292d25e0e90e383e8ccd6307bc16b`（與本地 `bin/testbench.exe` 相同）。

---

## 參考資料

- Wails v3 正式發布公告：<https://wails.io/blog/wails-v3-released/>
- v2 → v3 遷移指南：<https://v3.wails.io/migration/v2-to-v3/>
- 多視窗說明：<https://v3.wails.io/features/windows/multiple/>
- 視窗選項：<https://v3.wails.io/features/windows/options/>
- Frameless / `--wails-draggable`：<https://v3.wails.io/features/windows/frameless/>
- 前端 runtime：<https://v3.wails.io/reference/frontend-runtime/>
- 單實例：<https://v3.wails.io/guides/single-instance/>
- CLI flags（`generate bindings` 的 `-d` 等）：<https://wails.io/guides/cli/>
- 套件文件（`application.WebviewWindow.NativeWindow` 等）：<https://pkg.go.dev/github.com/wailsapp/wails/v3@v3.1.0/pkg/application>
- Updater 指南：<https://v3.wails.io/guides/updater/>
