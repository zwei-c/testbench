# AGENTS.md — Testbench Repository Guide

本文件提供給 AI Coding Agents 與協作開發者快速掌握 Testbench 的架構邊界、必須維護的不變量與驗證流程。

---

## 1. 專案定位與目錄地圖

Testbench 是一個 **純 Windows 桌面端（Wails v2 + WebView2）** 的工程連線工作台，由 Go 啟動本機 Loopback HTTP/WS 伺服器並透過 Wails `AssetServer` 載入 `web/dist` React SPA。

```text
cmd/desktop/          Wails v2 Windows 桌面入口（main_windows.go / main_other.go stub / winres）
internal/app/         Backend Core 組合與嚴格逆序優雅關閉（Close）
internal/config/      DesktopConfig 與 Portable / %APPDATA% 資料目錄解析
internal/crypto/      AES-256-GCM 憑證加解密、master.key 載入、RFC 6238 TOTP
internal/store/       SQLite (modernc.org/sqlite) 持久化、冪等遷移、加密備份快照進出
internal/ssh/         統一跳板連線池、2FA/TOTP 防重放、PTY Session（RingBuffer）、SFTPManager
internal/rdp/         SSH LocalForwarder（127.0.0.1）與 Windows 內嵌 mstscax.dll ActiveX STA 管理
internal/popout/      Win32 + go-webview2 原生獨立彈出視窗管理（SSH / RDP Popout 與雙平台 stub）
internal/vnc/         純 Go RFB 3.x 握手驗證（含 VeNCrypt X509 TLS）與 WebSocket-RFB 橋接
internal/edit/        Windows 外部編輯器下載、檔案監控、雜湊衝突偵測與安全同步
internal/updater/     GitHub Releases 版本檢查、SHA-256 校驗下載與 Windows 自我替換啟動
internal/version/     編譯期注入的語意化版本常數
internal/server/      Loopback HTTP REST / SSE / WebSocket 端點與認證中介層
web/                  React 19 + TypeScript + Tailwind CSS v4 + Dockview + xterm.js + @novnc/novnc
```

> **純 Go 核心可複用邊界**：`internal/ssh`、`internal/vnc`、`internal/crypto`、`internal/store` 不依賴任何 Wails 或 Windows API，維持完全跨平台可測試與可複用。

---

## 2. 關鍵架構不變量（變更時不可破壞）

1. **零 CGO 與雙目標建置**
   - 嚴格維持 `CGO_ENABLED=0`（SQLite 使用純 Go `modernc.org/sqlite`）。
   - Windows 限定程式碼必須置於 `*_windows.go`（`//go:build windows`）並提供對應 `*_other.go` stub，確保在 Linux 環境下 `make test`、`make vet`、`make vet-windows` 與 `GOOS=windows GOARCH=amd64` 交叉編譯皆通過。
2. **Loopback 安全模型與機密隔離**
   - `/api/*` 與 `/ws/*` 受 `loopbackAuthMiddleware` 保護（`X-Testbench-Token` Header + `Origin` 白名單）。
   - Query String `?token=` 僅允許在 `allowsQueryToken` 明確列出的 `GET` 串流／下載端點（SSE、WebSocket、SFTP 下載），切勿放寬至一般 REST API。
   - 所有密碼、私鑰、Passphrase、TOTP Secret 一律以 AES-256-GCM 加密存於 SQLite，僅於 Go 行程記憶體內解密使用，**禁止透過 API 回傳明文機密給前端，禁止寫入磁碟暫存檔或 `localStorage`**。
3. **SQLite 遷移與備份向下相容**
   - 修改 `ssh_hosts` / `credentials` / `folders` 表結構時，必須在 `internal/store/sqlite.go` 實作冪等遷移（表重建時須於交易內執行 `PRAGMA foreign_key_check`）。
   - 不可在 `schemaDDL` 中對尚未遷移的舊欄位建立索引（應放於對應 migration 之後）。
   - 所有主機／憑證欄位變更必須同步更新 `internal/store/backup.go` 並確保能無痛匯入舊版備份 JSON；`app_settings` 僅用於非機密跨視窗偏好設定（如快捷鍵、外部編輯器與自動更新開關）。
4. **協議與跳板約束**
   - 僅 `protocol == "ssh"` 的主機可作為 Jump Host；禁止把已被跳板鏈引用的 SSH 主機改成 `rdp` 或 `vnc`（回傳 `ErrConflict`）。
   - **RDP**：僅維持純內嵌 `mstscax.dll`（嚴格 `127.0.0.1` loopback 轉發、純記憶體傳遞密碼）；支援原生獨立彈出視窗、動態解析度調整與獨立 SSH／SFTP 後端設定（`SupportsSFTP` 連動 `EmbedSessionInfo.sftp_available`）。前端新增任何蓋過工作區的 Modal／選單時須呼叫 `useRdpStore.getState().setOcclusionReason(...)` 避讓原生視窗。
   - **Popout**：`internal/popout` 須維持 `popout_windows.go` / `popout_other.go` 雙平台 stub 邊界，並於刪除主機、關閉連線或結束程式時同步關閉對應獨立視窗。
   - **VNC**：`SSHHost.Port` 為 VNC 埠（預設 `5901`），SSH 埠存於 `vnc_options.ssh_port`（預設 `22`，由 `EffectiveSSHPort()` 統一取得）；後端執行 RFB 驗證與 X509 TLS 升級後再對本機 noVNC 執行 `SecurityType=None` 橋接；前端 VNC 連通後須與 `useSftpStore` 同步連動，且 `.vnc-canvas-root` 焦點時不應被全域 `Ctrl+K` 搶走。
   - **Updater**：`internal/updater` 須維持 `apply_windows.go` / `apply_other.go` 雙平台 stub 邊界，僅允許從受信任 HTTPS GitHub 網域下載且強制驗證 `SHA256SUMS.txt`；`cmd/desktop/updater_windows.go` 負責 `--apply-update` 行程等候與覆寫。
   - **資源生命週期**：刪除主機、取代還原備份或關閉 `app.Core` 時，須同步釋放對應的 Updater、RDP、Popout、VNC、Edit、SFTP、Session 與 SSH 連線池資源，避免 goroutine 或 socket 洩漏。

---

## 3. 驗證與建置指令

改動後請依變更範圍執行以下檢查（Linux 環境若 `go` 不在預設 `PATH`，`Makefile` 會自動回退 `/usr/local/go/bin/go`）：

```bash
# 後端測試（含競態偵測）與雙平台 vet
make test
make vet
make vet-windows

# 前端型別檢查、建置與工具測試
cd web && npm run build
node --test web/src/utils/*.test.ts

# 完整 Windows 桌面端交叉編譯（產出 bin/testbench.exe）
make build-windows
```

---

## 4. 開發與介面慣例

- **語言與文案**：使用者介面文案、提示訊息與設計文件一律使用 **繁體中文**；程式碼識別字與註解使用英文。
- **主題樣式**：沿用 `web/src/styles/tokens.css` 的硬體實驗室深色主題 CSS 變數（`--protocol-ssh` 藍、`--protocol-rdp` 青綠、`--protocol-vnc` 紫），避免硬編碼亮色或孤立色值。
- **前端狀態與組件**：全域狀態使用 Zustand（`web/src/stores/`）；所有 Dialog 須套用 `useDialogA11y` 以確保焦點管理與無障礙操作；拖曳更新主機順序（`inventoryStore.moveHost`）時須完整保留 `rdp_options` 與 `vnc_options`。
- **發版與 Git**：`.github/workflows/build.yml` 監聽 `v*` tag 自動建置並發布 GitHub Release（例如 `v0.1.0`）；未經使用者明確要求請勿主動執行 `git push`。
