# Testbench

**Testbench** 是一款針對工程與實驗室環境打造的 **Windows 單一可執行檔桌面連線工作台（`testbench.exe`）**，以 Go（Wails v2 + 內嵌 Loopback HTTP/WS 伺服器 + SQLite）與 React 19（Dockview + xterm.js + noVNC）建構，全程維持純 Go `CGO_ENABLED=0`，可於 Linux 端直接交叉編譯產出免安裝執行檔。

---

## 核心功能

- **統一主機清單與分層跳板（SSH / RDP / Linux VNC）**
  - 三種協議並存於同一棵可拖曳排序的資料夾樹，支援標籤、關鍵字搜尋與 `Ctrl+K` 全域快速切換。
  - 支援 **資料夾層級 Jump Host 繼承**（最多 5 層跳板），SSH 終端、SFTP、RDP 與 VNC 全數共用統一的 SSH 跳板連線池與 **2FA/TOTP 防重放機制**（開過跳板後免重複輸入驗證碼）。
- **SSH 終端與分屏工作區**
  - 基於 `xterm.js`（終端搜尋、字體縮放、等比縮放與功能鍵選單）與 `Dockview` 多分頁與 3×3 格狀分屏佈局，支援多分頁原生獨立視窗（`PopoutApp`，可綁定獨立 SFTP 側邊欄）與主視窗／獨立視窗間雙向拖曳分頁。
  - 支援 **同步輸入（Broadcast Input）**：提供 A–D 群組與全視窗廣播、僅同步可見分頁篩選與快速切換。
  - 支援 **常用指令快選（Command Snippets）**：可分類／標籤管理常用 SSH 指令與範本，於終端分頁選單或 `Ctrl+K` 快速搜尋、直接執行或僅填入終端。
  - 支援自動適應視窗（保底 `80×24`）與固定欄列模式（SOL `80×24` / `80×25` / `100×31`、`132×43`，依主機記住設定）、終端功能鍵（`F1`–`F12`、特殊控制鍵）與鍵盤穿透模式（`Ctrl+Alt+Home` 退出），及一鍵重新同步遠端 PTY 畫面尺寸。
  - 支援斷線 60 秒內 RingBuffer 自動接回，並預設啟用 SSH 與 Linux VNC 斷線自動重連（指數退避直到手動停止）。
- **側邊欄 SFTP 檔案管理與外部編輯同步**
  - 連上 SSH、Linux VNC 或已設定獨立 SSH／SFTP 後端的 RDP（xRDP）分頁後自動同步開啟並跟隨目前作用中主機（支援釘選切換）。
  - 支援檔案／資料夾拖曳上傳（衝突處理與進度佇列）、桌面原生另存背景下載（單檔與目錄串流 ZIP，支援即時進度／取消／重試）、新建資料夾／空檔、重命名、`chmod` 權限修改、目錄搜尋篩選。
  - 支援 **Windows 外部編輯器安全同步**（預設 Confirm 確認上傳，含遠端雜湊衝突偵測、編輯器關閉／檔案鎖追蹤自動清理與選用自動同步）。
  - 支援 **雙欄 SFTP 與主機間遠端傳輸**：可於雙欄窗格瀏覽兩台主機並發起遠端傳輸，自動規劃直連／跳板中繼／串流路由與 `rsync`／`tar` 引擎，提供傳輸計畫預估、佇列進度與衝突策略。
- **純內嵌 Windows RDP（`mstscax.dll`）**
  - 以 Windows 原生 ActiveX 內嵌於 Dockview 分頁或彈出為 Win32 + `go-webview2` 原生獨立視窗，支援動態解析度調整（Dynamic Resize）、鍵盤攔截模式設定（`remote` / `local` / `fullscreen`）與 `Ctrl+Alt+Home` 焦點釋放，純記憶體 `IMsTscNonScriptable` 傳遞密碼（不寫入 `.rdp` 暫存檔、不碰觸 Credential Manager）。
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
  - 支援對接 GitHub Releases 的版本檢查、`SHA256SUMS.txt` 驗證下載與 Windows 自我替換重啟更新。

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
- **Node.js**：22+（用於建置 `web/` 前端靜態資源，產物將內嵌進 Go binary）

### 常用指令（Makefile）

```bash
# 執行全部 Go 單元測試（含 Race Detector）
make test

# 執行 Linux 與 Windows 雙目標靜態檢查
make vet
make vet-windows

# 建置前端（tsc -b + vite build）
make build-web

# 執行前端工具單元測試
node --test web/src/utils/*.test.ts

# 交叉編譯產出 Windows 單一桌面可執行檔（bin/testbench.exe）
make build-windows

# 前端獨立開發預覽伺服器
make dev-web
```

### CI / Release
推送符合 `v*` 規則的 Git Tag（例如 `v0.3.6`）將觸發 `.github/workflows/build.yml` 自動執行測試、靜態檢查、交叉編譯 `bin/testbench.exe` 與 `SHA256SUMS.txt` 並發布 GitHub Release；版本異動記錄請見 [CHANGELOG.md](CHANGELOG.md)。

---

## License

本專案採用 [MIT License](LICENSE) 授權。
