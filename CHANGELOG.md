# 更新日誌（Changelog）

本文件記錄 Testbench 各版本的重大功能新增、行為調整與問題修正。

---

## [0.4.1] - 2026-12-23

### 新增
- **本機終端（In-app Local Terminal）**：工具列「本機終端」按鈕（位於「雙欄傳輸」旁）可在 App 內開啟本地 shell 分頁。Windows 以 ConPTY 提供真正 PTY（支援 resize、`Ctrl+C`、ANSI/TUI），自動依序嘗試 `pwsh.exe` → `powershell.exe` → `%COMSPEC%`（cmd.exe），不依賴 `sh`；非 Windows 建置以 pipe fallback 供測試。
- **本機終端整合**：支援多分頁、Popout 獨立視窗（不顯示 SFTP 側欄、不顯示廣播控制）、重新連線、常用指令快選（Snippet）；不觸發 SFTP 自動連線，也不納入同步輸入（廣播）群組。
- **RDP 連線階段 timing log**：記錄跳板鏈取得、forwarder 建立、ActiveX 建立／DoVerb／`Connect()` 前後、`OnConnecting`/`OnConnected`/`OnLoginComplete` 等時間戳，便於診斷慢速連線。

### 改善與修正
- **雙欄傳輸不再自動建立 SFTP 連線**：開啟分頁時只預選主機（A/B 側），各側顯示「尚未連線」與「連線」按鈕，使用者明確按下後才建立 SFTP 並載入目錄；變更主機選擇亦不會自動連線。
- **跳板 TOTP 防重放追蹤範圍修正**：`lastTOTPStep` 由僅以 `CredentialID` 為 key 改為依「跳板主機位址＋port＋帳號」區分；不同跳板主機共用同一張 TOTP 憑證時可共用同一 30 秒窗口，同一台跳板／帳號仍保留防重放等待。
- **Popout 關閉時回收本機終端**：`PopoutService` 丟棄本機終端分頁時會終止 `internal/localterm` session，修正關閉本機終端 Popout 後 shell 程序殘留的問題。
- **本機終端文案與隔離**：斷線顯示「本機終端已結束」；Popout 標題與標記顯示「本機」；分頁右鍵選單對本機終端隱藏廣播群組選項；SFTP 與廣播目標皆排除保留的 `__local_terminal__` host ID。
- **RDP 端點／跳板 timeout 診斷**：本機診斷版已用於確認 1 分鐘慢連線事件中 TOTP 未等待、`Connect()` 阻塞為主要時間來源；相關階段 log 保留供後續排查。
- **本機終端廣播隔離**：廣播派發核心（含鍵盤輸入、貼上、Snippet）與 UI 群組入口全面排除 `__local_terminal__`；在本機終端輸入只會送到該分頁，不會送到 SSH，反之亦然；分頁群組標題與廣播橫幅也不再將本機終端計入。
- **xRDP Popout SFTP 回歸修正**：修正本機終端 Popout 的 SFTP 隱藏條件誤傷 `kind === "xrdp"` 的問題，xRDP Popout 恢復顯示 SFTP 側欄與按鈕。
- **ConPTY 關閉與並發安全**：為 `HPCON`、輸入／輸出與程序 handle 加入互斥保護與關閉順序調整，避免 resize／write／terminate 與 close 併發造成 use-after-close；本機終端未附加時加入 10 分鐘 detach TTL，降低 Popout 交接失敗時殘留 shell 的風險。
- **雙欄傳輸切換競態**：切換主機或交換左右時遞增請求序號，避免慢速 `sftp.list` 回傳覆寫新主機；未連線時不可編輯路徑。

### Windows 實機驗證（2026-12-23）
- 以 Windows Server 2022 實測本機終端：Windows PowerShell ConPTY 開啟與輸入輸出、`Ctrl+C` 中斷長指令、視窗最大化／還原 resize（88×41 → 86×40）、`exit` 後斷線提示與重新連線、Popout（標題／標記／無 SFTP、輸入續用、收回主視窗、關閉並結束後 shell 程序已終止）、Snippet 對本機終端執行、關閉分頁與關閉 App 後 PowerShell 程序回收。
- 實測雙欄傳輸：開啟分頁不建立 SFTP 連線、主機預選顯示「尚未連線」、按「連線並載入目錄」後才載入；主機與憑證 CRUD 正常。

---

## [0.4.0] - 2026-12-23

### 重大變更（Wails v3 Clean Cut 遷移）
- **桌面框架由 Wails v2 升級至 Wails v3.1.0**：改用 `application.New`、Wails Services + generated TypeScript bindings、Wails Events、GoStreams、Wails Dialogs/Clipboard/Browser 與 Wails Updater；移除 `cmd/desktop` 舊入口與 `github.com/wailsapp/wails/v2`。
- **移除 loopback HTTP/SSE/WebSocket 伺服器**：刪除 `internal/server`、認證 token、CORS/Origin 白名單與所有 `/api/*`、`/ws/*` 路徑；前端不再使用 `fetch`、`EventSource` 或 `new WebSocket`，也不再有 `window.go`、Popout runtime injection 或瀏覽器 fallback。
- **SSH 與 xRDP Popout 改為 Wails v3 原生視窗**：刪除自訂 Win32 + `go-webview2` 的 WebView2 Popout backend、restore guard 與外部連結 bridge；改由 `PopoutService` 建立/焦點/關閉 `WebviewWindow`，以 Wails 視窗事件同步 xRDP 疊加視窗（RDP native popout 仍由 `mstscax` ActiveX host 提供原生獨立視窗）。
- **RDP 主視窗 HWND 明確注入**：移除以視窗標題/class 搜尋主視窗的 `findMainWindowHWND()`；主視窗 HWND 於 Wails runtime ready 後由 `NativeWindow()` 注入。
- **Updater 改為 Wails v3 `app.Updater`**：刪除自訂 `internal/updater`、`--apply-update` helper 與 updater SSE；Release 資產改為標準命名 `testbench-windows-amd64.exe` + `SHA256SUMS.txt`，使用 GitHub provider 預設 AssetMatcher。
- **建置與 CI 改為 Wails v3 Taskfile**：新增 `scripts/wails3.sh`（固定 v3.1.0）、`scripts/wails3-bindings.sh`、`build/` 設定與 Clean Cut grep gate；`make build-windows` 以 Wails v3 流程產出 `bin/testbench.exe`。
- **終端與 VNC 串流改接 GoStream**：終端使用固定 `terminal` binary stream（attach 控制框帶 session ID、frame type + payload）；noVNC 透過固定 `vnc` stream 的 WebSocket-like adapter 連線。
- **前端 transport 重寫**：`api/client.ts` 改為 generated bindings façade；`eventHub.ts` 改為 Wails Events + `EventService.Snapshot`；移除 `isDesktop()`/`hasDesktopBindings()` runtime 雙模式。

### 其他
- **SFTP 上傳改走原生路徑**：檔案／資料夾選擇與 OS 拖放改用 Wails native dialog / `WindowFilesDropped`；Go 端以 `UploadLocalFile` 串流讀取本機檔案並發送進度事件，移除瀏覽器 File/base64 上傳流程。
- **GoStream 固定 stream 握手**：terminal / VNC 各自使用固定 stream name，以 attach/ready 控制框帶入 session id；VNC RFB frame 傳送前複製緩衝區並在遠端斷線時主動關閉串流。
- **關閉與更新狀態機**：主視窗關閉、Popout 關閉、Updater 重啟共用 `shuttingDown` 狀態；Updater 重啟不跳關閉確認、SSH Popout 取消關閉可再次觸發、xRDP Popout 同步回收。
- **Windows 對話框取消與高 DPI**：取消檔案對話框不再顯示 500 錯誤；Popout 拖出位置由實體像素換算為 DIP。
- **CI 與工具鏈**：修正 Wails CLI 安裝受 `GOOS=windows` 污染、加入 bindings drift 檢查、以腳本戳記 Windows 資源版本並鎖定 `ARCH=amd64`。

### 修正
- **TUI 文字無法複製**：當終端程式啟用滑鼠回報（`1000`／`1002`／`1003`）時，xterm.js 會停用文字選取，導致拖曳、`Ctrl+Shift+C` 與右鍵複製都失效。新增工具列「選取文字」模式可暫時抑制程式的滑鼠回報（保留原本請求的協定，之後可還原），並在失敗的複製操作顯示 `Shift` 拖曳提示；關閉程式滑鼠回報時亦會自動退出此模式。
- **終端連結改由預設瀏覽器開啟**：終端機的一般 URL 與 OSC 8 超連結統一透過 Wails 服務交給 Windows 預設瀏覽器。
- **RDP 連線初期 bounds 更新**：`rdpStore.updateEmbeddedBounds` 僅在 `open()` 尚未完成（`embedLaunchingPanels`）時略過 `updateBounds`，並持續同步可見性狀態；`RdpPanel` 於 launching 結束及 session 進入 connected/active 時重新同步，避免 Wails binding 出現 `not found`，也避免連線期間切換分頁或縮放造成 stale bounds 與 occlusion 追蹤失效。

### Windows 實機驗證（2026-12-22）
- 於 Windows Server 2022 Datacenter（Build 20348，WebView2 159.0.4402.78）以 v0.4.0 實測：Wails v3 啟動與 UI、SSH 終端輸入/5000 行輸出/最大化還原 resize、SFTP 列表/搜尋/原生上傳對話框/原生儲存對話框下載、內嵌 RDP、RDP native popout、xRDP Wails Web Popout（HWND 疊加與關閉後回收）、SSH Popout（終端/SFTP/close_requested 取消後重試/收回）、VNC noVNC 畫面更新、Wails Updater GitHub 檢查、同工作階段單一實例、Portable 模式與主視窗關閉時同步關閉 Popout。
- 主要路徑通過；尚未涵蓋 Wails Updater 真實 Release 替換（本次未發布新 Release）、Linux xrdp 實機、DPI 125%/150% 與多螢幕、多 Popout 同時開啟、TUI 複製貼上、SFTP ZIP/OS 拖放/遠端互傳、Backup 匯入與外部編輯器完整流程，詳見 `docs/wails-v3-migration-plan.md` 5.4。

---

## [0.3.6] - 2026-12-18

### 改善與修正
- **修正 RDP 連線卡在「連線中…」**：`EmbedManager.Open` 不再於 `OpenView` 完成後廣播過期的 `connecting` 狀態或回傳舊狀態；當 `OnConnected`／`OnLoginComplete` 提早觸發時，HTTP 回應與事件匯流排皆會反映最新 session 狀態，並確保狀態事件依序送出。
- **RDP 狀態事件排序**：`Open`、`OnEvent`、視窗模式切換與關閉流程統一在狀態鎖內廣播事件，避免並發事件覆蓋最新狀態；新增對應回歸測試。
- **文件與維護**：更新 `Makefile`、`internal/version/version.go`、`cmd/desktop/winres/winres.json`、`.github/workflows/build.yml`、`web/package.json`、`web/package-lock.json`、`README.md` 與 `CHANGELOG.md` 至 `0.3.6`。

---

## [0.3.5] - 2026-12-15

### 新增
- **常用指令快選（Command Snippets）**：新增 `snippets` SQLite 資料表、`/api/snippets` CRUD API 與 WebSocket 即時同步（`snippetBroker`）；終端分頁工具列新增常用指令快選選單（分類／標籤、搜尋、釘選、直接執行或僅填入終端），全域快速切換（`Ctrl+K`）可直接搜尋並執行常用指令，側邊欄新增常用指令管理面板（`SnippetsPane`）與編輯／執行對話框，支援範本變數與 `send_enter` 控制。
- **雙欄 SFTP 與主機間遠端傳輸**：新增 `DualSftpPanel` 雙欄檔案工作區與 `RemoteTransferManager`（`/api/sftp/transfers` API），自動規劃同主機、直連、跳板拉取／中繼與串流路由，依用途選擇 `rsync`／`tar` 引擎，支援覆寫／略過／同步衝突策略、傳輸計畫預估與佇列進度／取消／重試（`RemoteTransferModal`、`TransferQueueBar`），並新增檔案選擇與拖放輔助（`sftpSelectionHelpers`、`sftpDropHelpers`）。
- **批次背景下載與資料夾選擇器**：新增原生資料夾選擇對話框（`DirectoryPicker`）、`/api/sftp/pick-save-dir` 與批次背景下載 API，避免批次內及與作用中下載的同名檔案互相覆寫。
- **備份支援常用指令**：含機密加密備份匯出／還原納入常用指令（結構備份不攜帶可執行內容）；覆蓋匯入、取代備份或刪除主機前會暫停並取消相關遠端傳輸，確保密碼清理完成。

### 改善與修正
- **SFTP 事件匯流排整合**：`/ws/events` 的 `sftp` 主題快照同時包含背景下載與遠端傳輸清單，新增 `snippets` 主題快照。
- **還原與刪除主機一致性**：未選含機密模式匯入時忽略 payload 中的憑證機密；等待傳輸清理逾時改回 503 並維持主機可用狀態。
- **文件與維護**：更新 `Makefile`、`internal/version/version.go`、`cmd/desktop/winres/winres.json`、`.github/workflows/build.yml`、`web/package.json`、`web/package-lock.json`、`README.md` 與 `CHANGELOG.md` 至 `0.3.5`。

---

## [0.3.4] - 2026-12-11

### 新增
- **統一 WebSocket 事件匯流排（`/ws/events`）**：將 `auth`、`rdp`、`edit`、`popout`、`updater` 與 `sftp` 即時事件整合至單一多工 WebSocket 連線（`eventHub`），支援主題快照、斷線重連 `resync` 與進度事件背壓保護，降低連線數與事件延遲。
- **背景 SFTP 下載佇列與原生另存對話框**：新增 `SFTPDownloadManager`、單次授權 `save_token` 機制與傳輸進度列，支援單檔與目錄 ZIP 串流背景下載、即時進度／速率顯示、取消清理暫存檔、失敗重試、並發與歷史上限控制，以及備份還原／刪除主機時自動清除。
- **工作區 3×3 格狀佈局與分頁操作**：新增 `WorkspaceLayoutMenu` 與 `dockLayout` 工具，支援最多 `3×3` 格狀分屏預設、平均分配窗格大小、一鍵合併與分頁右鍵「彈出獨立視窗」／「移至下一個窗格」（保留既有空窗格）及原生 RDP 分頁拖出彈出。
- **終端功能鍵選單、鍵盤穿透與等比縮放**：新增 `TerminalKeysMenu`（支援 `F1`–`F12` 與常用特殊控制鍵）、鍵盤穿透模式（`Ctrl+Alt+Home` 退出），並在狹窄窗格下導入 `0.5px` 細緻字級步進、自動模式保底 `80×24` 與 CSS `transform: scale()` 等比縮放搭配滑鼠座標補償。
- **RDP 鍵盤攔截設定與焦點釋放**：主機 RDP 選項新增 `keyboard_hook_mode`（`remote`／`local`／`fullscreen`），搭配低階鍵盤 Hook 與 `AllowAxToContainerEvents` 支援 `Ctrl+Alt+Home` 釋放遠端鍵盤焦點。
- **外部編輯器關閉偵測與階層式資料夾選擇器**：支援透過行程結束與 Windows Restart Manager 檔案鎖追蹤編輯器關閉狀態，無未同步變更時自動清理暫存工作階段；新增可搜尋的樹狀資料夾選擇器（`FolderTreeSelect`）。

### 改善與修正
- **修正 SSH 終端滾輪捲動異常跳回最上面**：新增 `syncViewportScroll`，解決 Dockview 分頁切換／彈出還原離屏後 `.xterm-viewport.scrollTop` 被瀏覽器歸零未同步，以及等比縮放前計算捲動區域高度短少導致滾輪跳頂的問題。
- **修正 Windows 視窗最小化還原 WebView2 空白／凍結**：為主視窗（`mainWindowRestoreGuard`）與 Popout 視窗加入兩階段還原重繪與 `WM_DPICHANGED`／`WM_SETFOCUS` 處理，並強化 RDP 視窗喚起與最小化同步。
- **終端機與介面邊界修復**：保護 Windows `AltGr` 與 IME 組字輸入不被攔截、修正空主工作區與彈出視窗內容區分頁拖放、修正 xRDP 彈出視窗下 `EditSyncToast` 原生視窗避讓、修復 SFTP／Edit 前端狀態與後端事件競態，以及 `ConnectionManager`／`SFTPManager` 優雅關閉並發競態。

### 文件與維護
- 更新 `Makefile`、`internal/version/version.go`、`cmd/desktop/winres/winres.json`、`.github/workflows/build.yml`、`web/package.json`、`web/package-lock.json`、`README.md` 與 `CHANGELOG.md` 至 `0.3.4`。

---

## [0.3.3] - 2026-12-08

### 改善與修正
- **移除 `@xterm/addon-webgl` 並改用內建 `DomRenderer`**：移除 WebGL 渲染附加元件與 `customGlyphs`／`rescaleOverlappingGlyphs` 選項，徹底解決 Windows Edge WebView2（Chromium / ANGLE D3D11）在多分頁、分屏、獨立彈出視窗與縮放時發生之字形紋理圖集（`TextureAtlas`）殘缺、切半、錯位及 WebGL Context 上限凍結問題。
- **強化分頁可見性同步與隱藏分頁字寬保護**：於 `TerminalRegistry` 導入雙重 `requestAnimationFrame`（`scheduleVisibilitySync`）與 `syncDomRendererMetrics`，待分頁恢復可見後同步重測字元與 `letter-spacing`；調整全域字體大小（`Ctrl +`／`Ctrl -`／`Ctrl 0`）時略過隱藏分頁，避免離屏 `offsetWidth === 0` 污染 `WidthCache` 造成右側欄位被截斷。
- **修正 SOL 固定欄列輸出截斷與捲軸覆蓋**：新增 `shouldStepDownFixedFontSize` 實測回退校正迴圈（最小支援至 `6px`），依實際畫布 CSS 寬高自動遞減字級以完整塞入窗格；為 `.xterm-mount-root--fixed .xterm-mount-stage .xterm` 加上右側 `6px` 退讓空間（`padding-right: 6px; box-sizing: content-box`），避免垂直捲軸遮擋第 80 欄字元或框線。

### 文件與維護
- 移除 `web/package.json` 與 `web/package-lock.json` 的 `@xterm/addon-webgl` 依賴，並同步更新 `README.md` 與版本資訊至 `0.3.3`。

---

## [0.3.2] - 2026-12-07

### 新增
- **多分頁原生彈出視窗與雙向拖曳互動**：支援於獨立視窗（`PopoutApp`）透過 `Dockview` 群組化管理多個 SSH 分頁與即時新增分頁；支援直接將主視窗分頁拖出建立獨立視窗、拖入既有獨立視窗，或由獨立視窗拖回主視窗，並在手動關閉尚有連線中分頁的獨立視窗時跳出確認對話框（`PopoutCloseConfirmModal`，可選擇收回主視窗或斷線關閉）。
- **同步輸入（Broadcast Input）**：新增 Terminator 風格終端機同步輸入控制，支援 A–D 分組廣播與全視窗廣播、「僅同步可見分頁」篩選及 `Alt+Shift+B` 快速切換，並自動過濾終端機裝置查詢回覆（CPR／DA／DSR／OSC）避免誤傳至其他分頁。
- **斷線自動重連（SSH / VNC）**：預設開啟 SSH（含主視窗與獨立彈出視窗）與 VNC 斷線自動重連（RDP 不啟用），採指數退避與抖動間隔並無限重試直到手動停止或關閉分頁；提供即時倒數橫幅、「立即重連」與「停止自動重連」操作，並於一般設定頁開放開關與退避參數調整；正常結束工作階段與認證／2FA 失敗不觸發重試。
- **依主機記住終端固定尺寸**：於尺寸選單選擇固定預設（如 `SOL 80×24`）後自動寫入 `app_settings` 並跨主視窗與獨立彈出視窗同步，下次開啟同一主機時直接以記憶尺寸啟動遠端 PTY。

### 改善與修正
- **修正 WebGL 共享字形紋理圖集亂碼**：修復多終端分頁共用 WebGL `TextureAtlas` 時，於分頁切換、視窗縮放或調整尺寸後切回造成字形錯亂的問題。
- **SSH 標題列與側邊欄操作細節**：將尺寸選單、彈出與搜尋動作按鈕移至 `Dockview` 分頁標頭右側避免遮擋終端內容，修正 Portal 下拉選單定位偏移，並停止 SSH 終端連線成功時自動將側邊欄切換為 SFTP。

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
