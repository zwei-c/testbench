# 更新日誌（Changelog）

本文件記錄 Testbench 各版本的重大功能新增、行為調整與問題修正。

---

## [Unreleased]

---

## [0.3.1] - 2026-12-07

### 新增
- **終端機固定欄列模式（SOL 支援）**：於 SSH 終端分頁右上角與 Popout 獨立視窗頂部列新增尺寸切換選單（`TerminalSizeMenu`），支援「自動適應視窗」與固定欄列預設（`SOL 80×24`、`SOL 80×25`、`SOL 100×31`、`132×43`），依可用空間自動計算最佳字體大小並同步遠端 PTY 尺寸，且選單展開時自動避讓內嵌原生 RDP 視窗；另提供「重新同步畫面尺寸」按鈕以強制觸發重繪。

### 改善與修正
- **終端機掛載與縮放同步**：延遲至 DOM 具備實際尺寸後再初始化 `xterm.js`（`ensureOpened`），並改採零內距 `.xterm-mount-stage` 容器，避免 `FitAddon` 計算受容器 padding 干擾；同步監聽 Dockview 版面／分頁可見性變化、螢幕縮放倍率（`devicePixelRatio`）切換與字型載入完成事件，自動清理 WebGL 紋理圖集並重新同步尺寸。
- **字形繪製與輸出緩衝**：調整終端字型備援鏈（納入 `Cascadia Mono`、`Consolas`）並啟用 `lineHeight: 1.0`、`customGlyphs` 與 `rescaleOverlappingGlyphs`，改善 Windows 繪線與重疊字元顯示；將後端 SSH WebSocket 訂閱者輸出佇列由 `512` 提升至 `1024`。

### 文件
- 新增 `CHANGELOG.md`，並同步更新 `README.md` 與 `AGENTS.md` 以反映 `v0.3.0` 與 `v0.3.1` 之介面與架構。

---

## [0.3.0] - 2026-12-04

### 新增
- **無邊框標題列與 `[Logo ▾]` 主選單**：切換桌面視窗為 `Frameless` 模式，於頂部整合 `[Logo ▾]` 系統下拉選單（設定、快捷鍵設定、開啟資料目錄、檢查更新、關於、結束）、置中 `Ctrl+K` 快速搜尋列與原生風格視窗控制按鈕；選單展開時自動避讓內嵌原生 RDP 視窗。
- **統一偏好設定與關於視窗**：新增 `SettingsModal`（一般設定／快捷鍵／軟體更新三分頁）與 `AboutModal`；設定透過 SQLite `app_settings` 資料表與 `/api/settings` 持久化，並於主視窗與 Popout 獨立視窗之間自動同步（含一次性遷移舊版外部編輯器設定）。
- **自訂快捷鍵與斷線一鍵重連**：支援於設定頁面點擊錄製組合鍵、進行衝突檢查與重設預設值，並與終端機 `attachCustomKeyEventHandler` 動態連動放行；新增斷線畫面重連快捷鍵（預設 `R`），支援 SSH / RDP / VNC 分頁與 Popout 視窗。
- **GitHub Releases 自動更新**：新增 `internal/updater`、`cmd/desktop/updater_windows.go` 與 `/api/updater/*` 端點，支援啟動時靜默檢查（可關閉）、手動檢查、`SHA256SUMS.txt` 與 PE `MZ` 標頭校驗、SSE 即時下載進度，以及透過 `--apply-update` 自我替換並優雅重啟。

### 調整
- 精簡側邊欄左下角狀態列，將原本的外部編輯器設定彈窗與開啟資料目錄按鈕收整至頂部 `[Logo ▾]` 選單與設定視窗，當發現新版本時亦於側邊欄底部顯示精簡更新提示。

---

## [0.2.1] - 2026-12-04

### 改善與修正
- **穩定性與錯誤防護**：加入前端 `ErrorBoundary`、強化桌面端啟動日誌輪替與 crash log 記錄、補齊 `internal/version` 語意版本注入與 `winres` 檔案版本資訊。
- **Popout 與編輯體驗**：優化獨立視窗焦點回復、xRDP／SSH 彈出狀態同步、搜尋列與終端機尺寸同步，並導入 Vite bundle splitting 縮減初始載入體積。
- **CI／建置流程**：完善 `.github/workflows/build.yml`，支援 `v*` tag 自動交叉編譯 `testbench.exe`、產生 `SHA256SUMS.txt` 並發布 GitHub Release。

---

## [0.2.0] - 2026-12-04

### 新增
- **原生獨立彈出視窗（Popout）**：新增 `internal/popout`（Win32 + `go-webview2` 與雙平台 stub）與 `PopoutApp`，支援將 SSH 終端與 xRDP 分頁彈出為獨立視窗並綁定獨立 SFTP 側邊欄，支援快捷鍵與按鈕一鍵收回主視窗。
- **Windows RDP 原生彈出與動態解析度**：支援內嵌與原生獨立 RDP 視窗模式切換與動態調整遠端解析度。
- **xRDP 獨立 SSH / SFTP 後端**：支援為 xRDP 主機指定獨立 SSH 連線設定與憑證，連通後自動連動側邊欄與 Popout 視窗 SFTP 檔案管理，並將 SFTP 檢視狀態改為依主機隔離（`viewsByHost`）。

---

## [0.1.1] - 2026-12-03

### 修正
- 修正 xRDP 連線相容性問題，於主機設定加入 RDP 伺服器類型（Windows / xRDP）選項與連線流程調整。

---

## [0.1.0] - 2026-12-03

### 初版發布
- 統一主機清單與多層 SSH 跳板連線池（資料夾繼承、最多 5 層跳板、2FA/TOTP 防重放）。
- `xterm.js` SSH 終端機與 `Dockview` 多分頁自由分屏，支援 60 秒內 RingBuffer 斷線接回與全域快速切換（`Ctrl+K`）。
- 側邊欄 SFTP 檔案管理（拖曳上傳、單檔／目錄 ZIP 下載、`chmod` 權限修改）與 Windows 外部編輯器安全同步（雜湊衝突偵測）。
- 純內嵌 Windows RDP（`mstscax.dll`，嚴格 `127.0.0.1` 跳板轉發與純記憶體傳遞密碼）。
- 純內嵌 Linux VNC（純 Go RFB 3.x + VeNCrypt X.509 TLS 握手驗證與 `@novnc/novnc` 橋接）。
- 本機 `master.key` AES-256-GCM 憑證加密與加密備份匯出／還原（Argon2id + AES-GCM）。
