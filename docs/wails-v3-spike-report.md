# Wails v3 Phase 0 Spike 報告

- 對應計畫：`docs/wails-v3-migration-plan.md`（Clean Cut）
- 目標版本：`github.com/wailsapp/wails/v3 v3.1.0`
- 執行環境：Linux、Go `1.27.4`、Node `v24.24.0`、`CGO_ENABLED=0`
- Spike 原始碼：`spike/wails3/`（獨立 Go module，不屬於主程式；Phase 0 完成後已移除以維持 Clean Cut 工作樹，本報告保留驗證結論）

## 已驗證項目

| 項目 | 結果 | 驗證方式 |
| :--- | :--- | :--- |
| Wails v3 模組可取得與 pin | 通過 | `go mod download github.com/wailsapp/wails/v3@v3.1.0`；go.sum 記錄對應 checksum |
| Windows 交叉編譯 | 通過 | `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -tags production ./...` |
| Windows 靜態檢查 | 通過 | `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go vet -tags production ./...` |
| Services + generated bindings | 通過 | 使用 Linux 建置的 wails3 CLI，以 `GOOS=windows` 掃描 Windows-only Service；產生 1 個 Service、6 個方法、1 個 Event、1 個 Model |
| application.Options | 通過 | Spike 使用 `Name`、`Description`、`Assets`、`Logger`、`Windows`、`SingleInstance`、`Services`、`OnShutdown`、`ShouldQuit` |
| Wails v3 window options | 通過（編譯層） | 主視窗與 Popout 皆使用 `application.WebviewWindowOptions`，包含 `Frameless`、`MinWidth`、`MinHeight`、`EnableFileDrop`、`DefaultContextMenuDisabled`、`Permissions`、`InitialPosition`、`WindowsWindow`；主視窗已註冊 `WindowFilesDropped` |
| 多視窗與 window lifecycle | 通過（編譯層） | `app.Window.NewWithOptions`、`GetByName`、`RegisterHook(events.Common.WindowClosing)`、`OnWindowEvent(...)`、`Show`、`Close` |
| `NativeWindow()` | 通過（編譯層） | 在 `WindowRuntimeReady` 事件後取得 HWND；型別為 `unsafe.Pointer` |
| Wails Events | 通過（編譯層） | `application.RegisterEvent[T]`、`app.Event.On`、`app.Event.Emit`（typed `spikePing`）編譯通過；bindings generator 產生 event 型別檔 |
| GoStream | 通過（編譯層） | `app.HandleStream`、`StreamConn.Receive`、`StreamConn.Send`、`StreamConn.Context`；固定 stream name 與首 frame 握手設計可編譯 |
| Updater | 通過（編譯層） | `updater.HandleHelperMode()`、`app.Updater.Init`、GitHub provider、`ChecksumAsset: "SHA256SUMS.txt"`；`Check`/`DownloadAndInstall`/`CheckAndInstall`/`Restart` 以 compile-checked 函式引用 |
| 文件對話框 / 剪貼簿 / 瀏覽器 | 通過（編譯層） | `app.Dialog.OpenFileWithOptions(...).PromptForSingleSelection()`、`app.Clipboard.Text()`、`app.Browser.OpenURL()` |
| Windows 原生行為 | **待實機驗證** | 目前環境為 Linux，無法啟動 Windows WebView2/GTK GUI；需在 Windows 實機或 CI runner 上驗證 |

## 重要發現

1. **Wails v3 可在 Linux 交叉編譯 Windows 目標**
   - `CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -tags production ./...` 成功。
   - 主程式的 Linux `go test` 仍然可以只編譯純 Go 核心套件；Wails import 留在 Windows-only 邊界。

2. **Linux 上的 wails3 CLI 需要特殊建置方式**
   - 直接 `go run github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0` 會因缺少 GTK4 / WebKitGTK 的 pkg-config 套件而失敗。
   - 使用 `CGO_ENABLED=0 go install -tags server github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0` 可以成功建置 CLI；執行時以 `GOOS=windows GOARCH=amd64 ./wails3 generate bindings ...` 即可掃描 Windows build tag 下的 Service。
   - 這提供了 CI 在 Linux runner 上檢查 bindings drift 的可重現做法；若未來環境有 GTK 開發套件，也可使用原生 CLI。

3. **bindings 產生器可正確處理 Windows-only Service**
   - 以 `GOOS=windows` 執行 generator 後，成功掃到 `spikeService` 與 6 個方法；`application.RegisterEvent[T]` 也成功產生 event 型別。
   - 正式專案可將 bindings 輸出至前端目錄並由 Vite/TypeScript 使用；需將 Wails CLI 固定在 v3.1.0。

4. **Updater 應改用標準 Release 資產命名**
   - Wails v3 的 GitHub provider 預設 `AssetMatcher` 會依檔名是否包含 platform/arch 挑選資產；目前 Testbench Release 資產名是 `testbench.exe`（沒有 windows/amd64 識別），預設 matcher 不會選到。
   - 不採用自訂 `AssetMatcher` 去遷就舊檔名；Release 流程改輸出標準命名（例如 `testbench-windows-amd64.exe`）並使用預設 matcher。`ChecksumAsset: "SHA256SUMS.txt"` 對應現有 checksum 檔名。
   - 舊版 `v0.3.x` 自訂 updater 只找 `testbench.exe`；`v0.4.0` 的升級路徑（是否在 Release 暫時同時提供舊檔名、或要求使用者手動下載）列為發版策略決策，不在程式碼保留舊式 matcher。
   - 後續 Phase 需在 Windows 上驗證 updater 的檢查／下載／套用／重啟與 `SHA256SUMS.txt` 驗證；v3.1.0 沒有 `CanSelfUpdate` API，唯讀目錄/失敗處理需以實際安裝錯誤與重啟流程驗證。

5. **API 形狀與先前計畫一致**
   - `SingleInstanceOptions.UniqueID` 使用大寫 `ID`。
   - `Clipboard.Text()` 回傳 `(string, bool)`。
   - `NativeWindow()` 在原生視窗建立前不可用；需在 `WindowRuntimeReady` 或等價時機後取得。
   - `WindowClosing` hook 可用 `event.Cancel()` 取消關閉；主視窗關閉與 Popout 關閉狀態機仍需依計畫實作。
   - `UseVisualHosting`、`WindowsOptions.DisabledFeatures`、`DefaultContextMenuDisabled`、`Permissions` 等選項存在，但 Windows 行為需實機驗證。

6. **GoStream 的動態路由限制已確認**
   - `HandleStream(name, handler)` 以固定名稱註冊；不能在 URL 直接帶動態 session id。
   - 正式方案需以固定 stream name（例如 `terminal`、`vnc`）搭配第一個控制 frame 或 service 方法攜帶 `session_id` 完成握手。
   - 終端吞吐、backpressure 與 noVNC adapter 的實際延遲需在 Windows 實機驗證。

## 待 Windows 實機驗證清單（Phase 0 未完成部分）

以下項目無法在目前 Linux 環境以真實 GUI 執行，已列為 Phase 1 之前的 Windows 驗證門檻：

- [ ] Wails v3 主視窗 + Popout 視窗實際開啟、關閉、focus、drag region、Frameless 行為
- [ ] `SingleInstance`：第二實例行為、Portable 多資料目錄並存、`UniqueID` 使用 DataDir 雜湊
- [ ] 主視窗關閉 = 退出整個 App；Updater 重啟時不卡在關閉確認
- [ ] `NativeWindow()` 主視窗/Popout HWND 注入 `mstscax` RDP 與 xRDP overlay
- [ ] xRDP Popout 的移動/縮放/最小化/還原/DPI 同步與關閉回收
- [ ] GoStream 終端吞吐、重連、backpressure
- [ ] noVNC 透過 GoStream adapter 的相容性與延遲
- [ ] `app.Updater` GitHub Release 實際更新與 SHA256SUMS.txt 驗證
- [ ] `EnableFileDrop` / `WindowFilesDropped` 與 SFTP 上傳流程
- [ ] minimize/restore、DPI 125%/150%、`UseVisualHosting` 與 RDP 子視窗相容性

## Phase 0 決策

1. 固定使用 Wails `v3.1.0`，不使用 nightly。
2. 不保留 Wails v2 或 loopback API fallback；Clean Cut 方向不變。
3. CI bindings 檢查使用 `CGO_ENABLED=0 go install -tags server github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0` 建置的 CLI，並以 `GOOS=windows` 執行 generator。
4. Updater 改用 platform/arch 標準 Release 資產命名與預設 `AssetMatcher`；`SHA256SUMS.txt` 保留。舊版升級路徑列為發版決策，不保留自訂 matcher。
5. GoStream 採固定 stream name + 首 frame/service 方法握手；若 Phase 0 Windows 驗證發現 GoStream 不適合 VNC/終端，依計畫要求設計另一個不暴露 loopback port 的 Wails-native transport，不退回舊 loopback WebSocket。
