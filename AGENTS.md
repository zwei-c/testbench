# AGENTS.md — Testbench Repository Guide

本文件提供給 AI Coding Agents 與協作開發者快速掌握 Testbench 的架構邊界、必須維護的不變量與驗證流程。

---

## 1. 專案定位與目錄地圖

Testbench 是一個 **純 Windows 桌面端（Wails v3 + WebView2）** 的工程連線工作台。Go 端以 Wails v3 `application.New` 啟動，前端 `frontend/dist` 由 Wails Asset Server 內嵌提供；所有桌面 API、事件與資料串流都走 Wails v3 Services / Events / GoStreams，**不再啟動 loopback HTTP/SSE/WebSocket 伺服器、也不需要 token 或 CORS 設定**。

```text
main_windows.go       Wails v3 桌面入口（application.New、主視窗、Services、Updater helper）
main_other.go         Linux 建置 stub（僅用於 go test ./...）
internal/app/         純 Go Core 組合與嚴格逆序優雅關閉（Close）；不含傳輸層
internal/config/      DesktopConfig 與 Portable / %APPDATA% 資料目錄解析
internal/crypto/      AES-256-GCM 憑證加解密、master.key 載入、RFC 6238 TOTP
internal/store/       SQLite (modernc.org/sqlite) 持久化、冪等遷移、加密備份快照進出
internal/ssh/         統一跳板連線池、2FA/TOTP 防重放、PTY Session（RingBuffer）、SFTPManager
internal/rdp/         SSH LocalForwarder（127.0.0.1）與 Windows 內嵌 mstscax.dll ActiveX STA 管理
internal/vnc/         純 Go RFB 3.x 握手驗證（含 VeNCrypt X509 TLS）與 WebSocket-RFB 橋接
internal/edit/        Windows 外部編輯器下載、檔案監控、雜湊衝突偵測與安全同步
internal/popout/      Popout 狀態機與 Backend 介面（Wails v3 視窗實作位於 internal/desktop）
internal/sftpdownloads/ 不依賴 HTTP 的背景 SFTP 下載管理器
internal/localterm/   App 內本機終端（Windows ConPTY 與非 Windows pipe fallback）
internal/desktop/     Wails v3 Services、WailsHost、Events、GoStreams、Popout/Updater/Dialog adapters
internal/version/     編譯期注入的語意化版本常數
frontend/             React 19 + TypeScript + Tailwind CSS v4 + Dockview + xterm.js + @novnc/novnc
frontend/bindings/    Wails v3 generated bindings（由 `make bindings` 產生）
build/                Wails v3 Taskfile、Windows 圖示/資訊/Manifest 與封裝設定
scripts/              Wails v3 CLI 固定版本 wrapper 與 bindings 產生腳本
```

`internal/ssh`、`internal/vnc`、`internal/crypto`、`internal/store` 不依賴 Wails 或 Windows API，維持跨平台可測試與可複用。Wails 依賴只能出現在 `main_windows.go` 與 `internal/desktop/*_windows.go` 的 adapter 層。

---

## 2. 關鍵架構不變量（變更時不可破壞）

1. **零 CGO 與雙平台可驗證**
   - 嚴格維持 `CGO_ENABLED=0`（SQLite 使用純 Go `modernc.org/sqlite`）。
   - Windows 限定程式碼置於 `*_windows.go`（`//go:build windows`）；Linux `go test ./...` 仍須通過。
2. **Wails v3 Clean Cut 邊界（禁止回歸）**
   - 不得恢復 loopback HTTP/SSE/WebSocket server、`/api/*`、`/ws/*`、`X-Testbench-Token`、CORS/Origin 白名單、StaticFS。
   - 不得恢復 `window.go`、`wailsrt.*`、Wails v2 bindings、Popout runtime injection（`__TESTBENCH_POPOUT_RUNTIME__`）、`__TESTBENCH_OPEN_EXTERNAL_URL__`、外部連結 bridge、瀏覽器 fallback。
   - 不得恢復自訂 Win32 + go-webview2 Popout 視窗、手動 message loop、restore guard、以 class/title 搜尋主視窗 HWND。
   - 不得恢復自訂更新器（`internal/updater`、`--apply-update` helper）；更新走 Wails v3 `app.Updater` + GitHub provider。
   - 前端只能透過 generated bindings、`@wailsio/runtime` Events、GoStream 與 Wails runtime API 存取桌面能力。
   - 新增或修改 Wails 功能時，只使用 Wails v3.1.x 公開 API（`application`、`events`、`pkg/updater` 等），不得依賴私有欄位或反射 hack。
3. **機密隔離**
   - 所有密碼、私鑰、Passphrase、TOTP Secret 一律以 AES-256-GCM 加密存於 SQLite，僅於 Go 行程記憶體內解密使用，**禁止透過 Service 回傳明文機密給前端，禁止寫入磁碟暫存檔或 `localStorage`**。
4. **SQLite 遷移與備份向下相容**
   - 修改 `ssh_hosts` / `credentials` / `folders` 表結構時，必須在 `internal/store/sqlite.go` 實作冪等遷移（表重建時須於交易內執行 `PRAGMA foreign_key_check`）。
   - 不可在 `schemaDDL` 中對尚未遷移的舊欄位建立索引（應放於對應 migration 之後）。
   - 所有主機／憑證欄位變更必須同步更新 `internal/store/backup.go` 並確保能無痛匯入舊版備份 JSON；`app_settings` 僅用於非機密跨視窗偏好設定。
5. **協議與跳板約束**
   - 僅 `protocol == "ssh"` 的主機可作為 Jump Host；禁止把已被跳板鏈引用的 SSH 主機改成 `rdp` 或 `vnc`（回傳 `ErrConflict`）。
   - **RDP**：僅維持純內嵌 `mstscax.dll`（嚴格 `127.0.0.1` loopback 轉發、純記憶體傳遞密碼）；支援原生獨立彈出視窗、動態解析度調整與獨立 SSH／SFTP 後端設定（`SupportsSFTP` 連動 `EmbedSessionInfo.sftp_available`）。主視窗與 Popout 的 HWND 由 Wails v3 `NativeWindow()` 明確注入（`EmbedManager.SetMainWindowHWND` / `SetWindowModeWithHWND`）。前端新增任何蓋過工作區的 Modal／選單時須呼叫 `useRdpStore.getState().setOcclusionReason(...)` 避讓原生視窗。
   - **Popout**：Wails v3 `WebviewWindow` 實作於 `internal/desktop/wails_popout_windows.go`；xRDP 需在 move/resize/minimise/restore/DPI 事件通知 `NotifyPopoutMoved`，關閉前切回 `WindowModeEmbedded`；SSH Popout 手動關閉前由 `close_requested` 事件確認。主視窗關閉等於整個 App 結束，必須先同步關閉所有 Popout 並避免被其 close hook 擋住。
   - **VNC**：`SSHHost.Port` 為 VNC 埠（預設 `5901`），SSH 埠存於 `vnc_options.ssh_port`（預設 `22`，由 `EffectiveSSHPort()` 統一取得）；後端執行 RFB 驗證與 X509 TLS 升級後再對本機 noVNC 執行 `SecurityType=None` 橋接；前端 VNC 透過固定 `vnc` Wails GoStream 餵給 noVNC `_rawChannel`，連通後須與 `useSftpStore` 同步連動，且 `.vnc-canvas-root` 焦點時不應被全域 `Ctrl+K` 搶走。
   - **本機終端**：`internal/localterm` 以 ConPTY（Windows）或 pipe（非 Windows 測試）提供本地 shell，經 `SessionsService.CreateLocalSession` 與既有固定 `terminal` GoStream resolver 接入；前端以保留的 `HostID = "__local_terminal__"` 表示本機分頁，不得寫入主機清單或觸發 SFTP／廣播；關閉分頁、Popout（`dispose=true`）或 App 結束時須終止 shell 程序。Shell 依 `pwsh.exe` → `powershell.exe` → `%COMSPEC%` 自動偵測，不依賴 `sh`。開啟雙欄傳輸分頁不得自動建立 SFTP 連線，須待使用者於各側按「連線」。
   - **Updater**：使用 Wails v3 `app.Updater` 與 `github` provider；Release 資產必須符合預設 matcher 的平台／架構命名（目前為 `testbench-windows-amd64.exe`）並附 `SHA256SUMS.txt`。不得以自訂 `AssetMatcher` 遷就舊命名；不得另寫下載或自我替換流程。
   - **資源生命週期**：刪除主機、取代還原備份或關閉 `app.Core` 時，須同步釋放對應的 RDP、Popout、VNC、Edit、SFTP、Session 與 SSH 連線池資源，避免 goroutine 或 socket 洩漏；Wails `OnShutdown` 需停止事件 pump、關閉下載管理器與 Popout，再關閉 Core。
6. **前端 transport 與型別**
   - `frontend/src/api/client.ts` 為 Wails generated bindings 的 façade；UI/store 不直接 `fetch` 或開 WebSocket。
   - `frontend/src/api/eventHub.ts` 以 Wails `Events.On(topic)` + `EventService.Snapshot(topic)` 維持 `{topic,type,data}` envelope。
   - 終端使用固定 `terminal` GoStream、VNC 使用固定 `vnc` GoStream，連線後以 attach 控制框帶入 session ID；終端第一 byte 為 frame type（`0` = PTY bytes、`1` = JSON control）。
   - `frontend/bindings` 由 `make bindings` 產生，修改 service 簽章後必須重新產生；不要手改 generated 檔。

---

## 3. 驗證與建置指令

改動後請依變更範圍執行以下檢查（Linux 環境若 `go` 不在預設 `PATH`，Makefile 會自動回退 `/usr/local/go/bin/go`）：

```bash
# 後端測試（含競態偵測）與雙平台 vet
make test
make vet
make vet-windows

# 前端型別檢查、建置與工具測試
make build-web
make test-web

# 產生 Wails v3 bindings（service 簽章變更後）
make bindings

# 以 Wails v3 Taskfile 交叉編譯（產出 bin/testbench.exe；首次會安裝 pinned wails3）
make build-windows
```

- `scripts/wails3.sh` 固定 Wails CLI `v3.1.0` 並安裝到 `.tools/`；`build/Taskfile.yml` 的 bindings 產生任務必須維持 `GOOS=windows`（service 檔案在 Windows build tag 下）。
- Wails v3 Updater 的 helper mode 必須在 `application.New` 前呼叫 `updater.HandleHelperMode()`。

---

## 4. 開發與介面慣例

- **語言與文案**：使用者介面文案、提示訊息與設計文件一律使用 **繁體中文**；程式碼識別字與註解使用英文。
- **主題樣式**：沿用 `frontend/src/styles/tokens.css` 的硬體實驗室深色主題 CSS 變數（`--protocol-ssh` 藍、`--protocol-rdp` 青綠、`--protocol-vnc` 紫），避免硬編碼亮色或孤立色值。
- **前端狀態與組件**：全域狀態使用 Zustand（`frontend/src/stores/`）；所有 Dialog 須套用 `useDialogA11y` 以確保焦點管理與無障礙操作；拖曳更新主機順序（`inventoryStore.moveHost`）時須完整保留 `rdp_options` 與 `vnc_options`。
- **發版與 Git**：`.github/workflows/build.yml` 監聽 `v*` tag 自動建置並將 `testbench-windows-amd64.exe`、`SHA256SUMS.txt` 發布 GitHub Release；未經使用者明確要求請勿主動執行 `git push`。
- **Windows 實機驗證**：2026-12-22 已於 Windows Server 2022 以 v0.4.0 驗證啟動/UI、SSH 終端吞吐與 resize、SFTP 原生上傳/下載、內嵌 RDP 與 RDP native popout、xRDP Wails Web Popout 與 HWND 回收、SSH Popout/關閉確認、VNC noVNC 畫面更新、Updater 檢查、單一實例（同工作階段）與 Portable 模式；2026-12-23 另驗證本機終端（Windows PowerShell ConPTY、輸入輸出、`Ctrl+C`、resize、exit/reconnect、Popout、Snippet、關閉回收）、雙欄傳輸延遲連線與 Popout 本機 session 清理。結果與尚未涵蓋項目見 `docs/wails-v3-migration-plan.md` 5.4。Linux 交叉編譯通過不等於完成實機驗收，剩餘項目（Updater 真實 Release 替換、Linux xrdp 實機、DPI/多螢幕、TUI/SFTP/Backup/Edit 細項）於發布前仍須補驗。
