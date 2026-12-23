# Testbench

**Testbench** 是一款針對工程與實驗室環境打造的 **Windows 單一可執行檔桌面連線工作台（`testbench.exe`）**，以 Go（Wails v3 + SQLite）與 React 19（Dockview + xterm.js + noVNC）建構，所有桌面 API、事件與串流均走 Wails v3 Services / Events / GoStreams，不再啟動 loopback HTTP/WS 伺服器；全程維持純 Go `CGO_ENABLED=0`，可於 Linux 端直接交叉編譯產出免安裝執行檔。

---

## 核心功能

- **統一主機清單與分層跳板（SSH / RDP / Linux VNC）**
  - 三種協議並存於同一棵可拖曳排序的資料夾樹，支援標籤、關鍵字搜尋與 `Ctrl+K` 全域快速切換。
  - 支援 **資料夾層級 Jump Host 繼承**（最多 5 層跳板），SSH 終端、SFTP、RDP 與 VNC 全數共用統一的 SSH 跳板連線池與 **2FA/TOTP 防重放機制**（開過跳板後免重複輸入驗證碼；追蹤範圍以跳板主機／帳號區分，不同跳板共用同一張 TOTP 憑證時可共用同一 30 秒窗口）。
- **SSH 終端與分屏工作區**
  - 基於 `xterm.js`（終端搜尋、字體縮放、等比縮放與功能鍵選單）與 `Dockview` 多分頁與 3×3 格狀分屏佈局，支援多分頁原生獨立視窗（`PopoutApp`，可綁定獨立 SFTP 側邊欄）與主視窗／獨立視窗間雙向拖曳分頁。
  - 支援 **同步輸入（Broadcast Input）**：提供 A–D 群組與全視窗廣播、僅同步可見分頁篩選與快速切換。
  - 支援 **常用指令快選（Command Snippets）**：可分類／標籤管理常用 SSH 指令與範本，於終端分頁選單或 `Ctrl+K` 快速搜尋、直接執行或僅填入終端。
  - 支援自動適應視窗（保底 `80×24`）與固定欄列模式（SOL `80×24` / `80×25` / `100×31`、`132×43`，依主機記住設定）、終端功能鍵（`F1`–`F12`、特殊控制鍵）與鍵盤穿透模式（`Ctrl+Alt+Home` 退出），及一鍵重新同步遠端 PTY 畫面尺寸。
  - 支援斷線 60 秒內 RingBuffer 自動接回，並預設啟用 SSH 與 Linux VNC 斷線自動重連（指數退避直到手動停止）。
- **本機終端（In-app Local Terminal）**
  - 工具列「本機終端」按鈕（位於「雙欄傳輸」旁）可在 App 內開啟 PowerShell 7 / Windows PowerShell / cmd 分頁；Windows 以 ConPTY 提供真正 PTY（支援 resize、`Ctrl+C`、ANSI/TUI），不需設定 shell 或依賴 `sh`／WSL／Git Bash。
  - 自動依序嘗試 `pwsh.exe` → `powershell.exe` → `%COMSPEC%`（cmd.exe），任一無法啟動時自動退回下一順位。
  - 支援多分頁、Popout 獨立視窗、重新連線與常用指令快選（Snippet）；不觸發 SFTP 自動連線，也不納入同步輸入（廣播）群組。
- **側邊欄 SFTP 檔案管理與外部編輯同步**
  - 連上 SSH、Linux VNC 或已設定獨立 SSH／SFTP 後端的 RDP（xRDP）分頁後自動同步開啟並跟隨目前作用中主機（支援釘選切換）。
  - 支援檔案／資料夾拖曳上傳（衝突處理與進度佇列）、桌面原生另存背景下載（單檔與目錄串流 ZIP，支援即時進度／取消／重試）、新建資料夾／空檔、重命名、`chmod` 權限修改、目錄搜尋篩選。
  - 支援 **Windows 外部編輯器安全同步**（預設 Confirm 確認上傳，含遠端雜湊衝突偵測、編輯器關閉／檔案鎖追蹤自動清理與選用自動同步）。
  - 支援 **雙欄 SFTP 與主機間遠端傳輸**：可於雙欄窗格瀏覽兩台主機並發起遠端傳輸，自動規劃直連／跳板中繼／串流路由與 `rsync`／`tar` 引擎，提供傳輸計畫預估、佇列進度與衝突策略。開啟雙欄傳輸分頁不會自動建立 SFTP 連線：主機可先預選，需於各側按「連線」後才載入目錄。
- **純內嵌 Windows RDP（`mstscax.dll`）**
  - 以 Windows 原生 ActiveX 內嵌於 Dockview 分頁，或彈出為原生獨立視窗（xRDP 模式的 Popout 使用 Wails v3 視窗），支援動態解析度調整（Dynamic Resize）、鍵盤攔截模式設定（`remote` / `local` / `fullscreen`）與 `Ctrl+Alt+Home` 焦點釋放，純記憶體 `IMsTscNonScriptable` 傳遞密碼（不寫入 `.rdp` 暫存檔、不碰觸 Credential Manager）。
  - 支援為 xRDP 等目標設定獨立 SSH／SFTP 後端（`SupportsSFTP`）以連動側邊欄與 Popout 視窗的 SFTP 檔案管理；經跳板機連線時嚴格綁定 `127.0.0.1` 隨機埠轉發，相容企業防火牆環境。
- **純內嵌 Linux VNC（`@novnc/novnc` + 純 Go RFB 代理）**
  - 預設透過目標 Linux 主機的 SSH 隧道加密連至遠端 `127.0.0.1:<vnc_port>`，同時自動帶起側邊欄 SFTP 窗格並可一鍵另開 SSH 終端。
  - 後端純 Go 完成 RFB 3.x 驗證（支援 `None`、`VncAuth` 與 `VeNCrypt` `Plain` / `X509None` / `X509Vnc` / `X509Plain` 自簽 TLS），已存 VNC 密碼不外洩至前端。
  - 內建縮放切換（適應視窗／1:1／自動解析度）、唯讀模式、`Ctrl+Alt+Del` / `Super` / `Ctrl+Alt+F1~F7` 特殊按鍵與雙向文字剪貼簿面板。
- **憑證安全與加密備份**
  - 憑證（密碼、私鑰、金鑰檔路徑、Passphrase、TOTP Secret）皆以本機 `master.key` 經 AES-256-GCM 加密儲存於 SQLite。
  - 支援 **純結構備份** 與 **Argon2id + AES-GCM 含機密加密備份** 的匯出與合併／覆蓋還原。
- **無邊框工作列、自訂快捷鍵與自動更新**
  - 頂部整合 `[Logo ▾]` 系統選單、置中快速切換搜尋列與視窗控制按鈕；偏好設定（外部編輯器、斷線自動重連、自訂快捷鍵、自動更新開關）存於 SQLite 並跨主視窗與 Popout 視窗同步。
  - 支援對接 GitHub Releases 的版本檢查、`SHA256SUMS.txt` 驗證下載與 Windows 自我替換重啟更新（Wails v3 Updater）。

---

## 安全邊界與適用環境

> [!WARNING]
> 本工具專為 **受信任的內網／實驗室（Lab / LAN）** 與透過受控跳板機存取的測試設備設計。

- **未驗證 SSH Host Key**：為配合實驗室設備（DUT）頻繁重刷系統導致主機金鑰變動，目前 SSH 連線未檢查 `known_hosts`（採 `InsecureIgnoreHostKey`）。
- **RDP / VNC 預設忽略自簽憑證**：內嵌 RDP 與 VNC（VeNCrypt X.509）預設略過伺服器憑證驗證以相容內網自簽環境。
- **使用建議**：**請勿直接經由不信任的公網連線至外部伺服器或高敏感正式環境（Production）**，以避免中間人攻擊（MITM）風險。

---

## 常用快捷鍵

| 快捷鍵（預設，可於設定自訂） | 功能 |
| :--- | :--- |
| `Ctrl+K` / `Ctrl+Shift+K` | 開啟全域快速切換與指令面板（`Shift+Enter` 直接開 SFTP） |
| `Ctrl+Shift+E` | 切換側邊欄「主機清單 / SFTP」 |
| `Ctrl+Shift+B` | 收合／展開左側側邊欄 |
| `Ctrl+Shift+F` | 終端機內文字搜尋 |
| `Ctrl+Shift+C` / `Ctrl+Shift+V` | 複製終端機選取文字／貼上剪貼簿 |
| `Ctrl+Shift+W` | 關閉目前作用中分頁（於 Popout 視窗為收回主視窗） |
| `Ctrl+Tab` / `Ctrl+Shift+Tab` | 循環切換已開啟分頁 |
| `Alt+Shift+B` | 切換終端機同步輸入模式（廣播 / 分組） |
| `Ctrl +` / `Ctrl -` / `Ctrl 0` | 調整終端字體大小／重設 |
| `R` | 於斷線的 SSH / RDP / VNC 分頁（含獨立視窗）內一鍵重新連線 |

> **TUI 程式的文字選取**：若終端內的程式（例如 vim、tmux、htop 或全螢幕 CLI）啟用滑鼠回報，一般拖曳會被送往該程式而無法選取文字。此時可 **按住 `Shift` 再拖曳**，或點擊工具列的「選取文字」暫時停用程式的滑鼠回報後再拖曳選取，接著以 `Ctrl+Shift+C` 或右鍵複製。
>
> 終端內的連結一律以 Windows 預設瀏覽器開啟，不會在應用程式內嵌的 WebView 開啟。

---

## 資料目錄與 Portable 模式

`testbench.exe` 啟動時會依序決定資料目錄（存放 `testbench.db`、`master.key` 與外部編輯暫存 `tmp/`）：
1. 若可執行檔同層存在 `data/` 資料夾（或可攜標記），自動啟用 **Portable 模式**，直接讀寫 `./data`。
2. 否則使用系統使用者資料目錄（`%APPDATA%\Testbench`）。
3. 可透過左上角 `[Logo ▾]` 選單中的「開啟資料目錄」或「關於 Testbench」快速開啟實際存放路徑。

---

## 開發、測試與建置

### 環境需求
- **Go**：依 `go.mod` 版本（無須 CGO）
- **Node.js**：22+（用於建置 `frontend/` 前端靜態資源，產物將內嵌進 Go binary）

### 常用指令（Makefile）

```bash
# 執行全部 Go 單元測試（含 Race Detector）
make test

# 執行 Linux 與 Windows 雙目標靜態檢查
make vet
make vet-windows

# 建置前端（tsc -b + vite build）
make build-web

# 執行前端工具單元測試（Node 需啟用 TS transform 以載入 generated enums）
cd frontend && npm test

# 重新產生 Wails v3 TypeScript bindings
make bindings

# 以 Wails v3 Taskfile 交叉編譯 Windows 桌面執行檔（bin/testbench.exe；首次會下載 Wails CLI）
make build-windows

# 前端獨立開發預覽伺服器
make dev-web
```

### CI / Release
推送符合 `v*` 規則的 Git Tag（例如 `v0.4.1`）將觸發 `.github/workflows/build.yml` 自動執行測試、靜態檢查，透過 Wails v3 Taskfile 建置 `bin/testbench.exe`，再以標準資產名稱 `testbench-windows-amd64.exe` 與 `SHA256SUMS.txt` 發布 GitHub Release；版本異動記錄請見 [CHANGELOG.md](CHANGELOG.md)。

> Wails v3 Updater 依平台與架構比對資產，因此 `v0.3.x` 以 `testbench.exe` 命名的舊 Release 不會被新版自動更新流程選取；請手動下載一次 `v0.4.0` 起的 `testbench-windows-amd64.exe`。

---

## License

本專案採用 [MIT License](LICENSE) 授權。
