# 方案 C：移除 `@xterm/addon-webgl` 改用內建 `DomRenderer` 與 SOL 防截斷實作計畫

## 目標與根因摘要

解決 Testbench（Windows 10/11 Wails v2 + Edge WebView2，Chromium + ANGLE D3D11）中 `@xterm/xterm@5.5.0`、`@xterm/addon-webgl@0.18.0`、`@xterm/addon-fit@0.10.0` 與 `dockview-react@4.4.0` 在多分頁、分屏、獨立彈出視窗（`PopoutApp`）及固定欄列模式（`SOL 80×24` 等）下出現的兩大顯示異常：

### 1. WebGL 字形殘缺、切半與紋理座標錯位三大咬合根因

1. **離屏 `AtlasPage.canvas` 的 GPU 2D `SharedImage` 揮發與 `GLTexture.version` 鎖死**
   - [TextureAtlas.ts](file:///root/testbench/web/node_modules/@xterm/xterm/src/browser/renderer/shared/TextureAtlas.ts#L93-L102) 中的暫存畫布 `_tmpCanvas` 設有 `{ willReadFrequently: true }`（留於 CPU 記憶體），但存放字形圖集的 `AtlasPage.canvas`（[TextureAtlas.ts](file:///root/testbench/web/node_modules/@xterm/xterm/src/browser/renderer/shared/TextureAtlas.ts#L1023-L1028)，`512×512` 起且不掛載至 DOM）僅呼叫 `getContext('2d', { alpha: true })`，於 Chromium / ANGLE D3D11 下會升級為 GPU 2D `SharedImage`。
   - 新分頁在 `createInstance`（[terminalRegistry.ts](file:///root/testbench/web/src/terminal/terminalRegistry.ts#L252)）先以全域 `this.fontSize`（預設 `14`）初始化，且 `SOL 80×24` 在窗格大於約 `678×408` CSS px 時算出的字級同樣為 `14`，因此會透過 [CharAtlasCache.ts](file:///root/testbench/web/node_modules/@xterm/xterm/src/browser/renderer/shared/CharAtlasCache.ts#L26-L75) 與一般分頁共用同一張 `TextureAtlas`。
   - 視窗縮放重建 D3D11 Swapchain、背景分頁脫離 DOM 或高頻切換字級時，若 `AtlasPage.canvas` 的 GPU backing store 發生髒損／部分揮發（不觸發 WebGL `webglcontextlost`），JS 端 `_cacheMap` 仍保有舊 UV 且 `page.version` 不會失效；單純執行 `_renderService.handleResize`（[GlyphRenderer.ts](file:///root/testbench/web/node_modules/@xterm/addon-webgl/src/GlyphRenderer.ts#L371-L376)）只會將已殘缺的 `AtlasPage.canvas` 再次 `texImage2D` 上傳並鎖死 `glTexture.version`。此外，`0.18.0` 的 `AtlasPage.clear()`（[TextureAtlas.ts](file:///root/testbench/web/node_modules/@xterm/xterm/src/browser/renderer/shared/TextureAtlas.ts#L1030-L1037)）未清空 `_glyphs` 與 `_usedPixels`。
2. **Dockview `onlyWhenVisible` 觸發 `RenderService._isPaused = true` 吞掉單次 `rAF` 重繪**
   - Dockview 預設 `renderer` 為 `'onlyWhenVisible'`（[content.js](file:///root/testbench/web/node_modules/dockview-core/dist/esm/dockview/components/panel/content.js#L59-L80)），切換分頁時以 `removeChild` 卸載非作用中分頁 DOM。
   - `RenderService` 的 `IntersectionObserver`（[RenderService.ts](file:///root/testbench/web/node_modules/@xterm/xterm/src/browser/services/RenderService.ts#L110-L133)）隨即把 `_isPaused` 設為 `true`。切回分頁時，[TerminalPanel.tsx](file:///root/testbench/web/src/components/Workspace/TerminalPanel.tsx#L70-L84) 在單次 `requestAnimationFrame` 內呼叫 `refreshVisible` / `fitAndSync`；因 `rAF` 早於 Layout 與 `IntersectionObserver` 執行，此時 `_isPaused` 仍為 `true`，`handleResize` 被延後至 `_pausedResizeTask`（`requestIdleCallback`），`term.refresh` 直接被略過。
3. **`_setCanvasDevicePixelDimensions` 與 `_handleOptionsChanged` 狀態撕裂**
   - `DevicePixelObserver`（[DevicePixelObserver.ts](file:///root/testbench/web/node_modules/@xterm/xterm/src/browser/renderer/shared/DevicePixelObserver.ts#L9-L40)）觸發 `WebglRenderer._setCanvasDevicePixelDimensions`（[WebglRenderer.ts](file:///root/testbench/web/node_modules/@xterm/addon-webgl/src/WebglRenderer.ts#L585-L594)）直接改寫 `_canvas.width / height` 清空緩衝區，卻未更新 `gl.viewport` 與 shader uniform `u_resolution`（僅 `GlyphRenderer.handleResize` 會更新），同時也未清理 `_model` 快取。
   - `WebglRenderer._handleOptionsChanged`（[WebglRenderer.ts](file:///root/testbench/web/node_modules/@xterm/addon-webgl/src/WebglRenderer.ts#L238-L242)）繞過 `_isPaused` 同步改動 `dimensions` 與 `_charAtlas`，但未同步更新畫布像素尺寸與 `_model`。此外 Chromium 單一渲染行程限制最多 **16 個作用中 WebGL Context**，超過即會觸發強制回收凍結 3 秒。

### 2. SOL 固定欄列輸出截斷與 `DomRenderer` 防護重點

1. **字級線性推算誤差缺少實測回退**
   - [terminalRegistry.ts](file:///root/testbench/web/src/terminal/terminalRegistry.ts#L1296-L1327) 以當前字級的 `cellCss / currentFs` 線性推算目標字級，未在套用 `fontSize` 後核對 `dimensions.css.canvas` 真實像素寬高；而 `DomRenderer`（[DomRenderer.ts](file:///root/testbench/web/node_modules/@xterm/xterm/src/browser/renderer/dom/DomRenderer.ts#L113-L127)）保留浮點字寬不做 `Math.floor`，若不補上實測 Step-Down 回退檢查，選出的字級可能超出窗格 10～40px，截斷第 24 列或第 78～80 欄。
2. **`.xterm-viewport` 絕對定位捲軸覆蓋第 80 欄**
   - [tokens.css](file:///root/testbench/web/src/styles/tokens.css#L189-L207) 中 `.xterm-mount-root--fixed .xterm` 為 `width: max-content`（僅等於 `.xterm-screen` 寬度），導致 `position: absolute; left: 0; right: 0` 的 `.xterm-viewport` 將 `6px` 垂直捲軸直接壓在第 80 欄字元上方。
3. **`DomRenderer` `WidthCache` 隱藏分頁量測地雷**
   - `DomRenderer` 透過 DOM 內隱藏 `<span>` 的 `offsetWidth` 量測字寬以計算整列 `letter-spacing`（[WidthCache.ts](file:///root/testbench/web/node_modules/@xterm/xterm/src/browser/renderer/dom/WidthCache.ts#L162-L166)、[DomRenderer.ts](file:///root/testbench/web/node_modules/@xterm/xterm/src/browser/renderer/dom/DomRenderer.ts#L286-L297)）。若在分頁隱藏離屏（`offsetWidth === 0`）時寫入 `term.options.fontSize`（例如 `setFontSize` 廣播縮放），`_setDefaultSpacing()` 會算出 `letter-spacing = cellWidth`（2 倍寬），切回分頁時右半邊 40 欄會被 `.xterm-rows > div` 的 `overflow: hidden` 截斷。

---

## User Review Required

> [!IMPORTANT]
> 本次方案 C 的完整設計與實作計畫已同步存為專案本地文件：[plan-xterm-dom-renderer.md](file:///root/testbench/docs/plan-xterm-dom-renderer.md)。請檢視內容後決定是否核准執行；在獲得明確核准前，所有應用程式碼均尚未更動。

> [!NOTE]
> **視覺與效能行為說明**：移除 `@xterm/addon-webgl` 後，內建 `DomRenderer` 會忽略 `customGlyphs` 與 `rescaleOverlappingGlyphs`，改由 Windows DirectWrite 直接使用 `'JetBrains Mono', 'Cascadia Mono', 'Fira Code', 'Consolas'` 字型繪製文字與 Box-Drawing 框線（維持 `lineHeight: 1.0`）。`DomRenderer` 採嚴格視口虛擬化（僅渲染可見的 `term.rows` 列，且同行同屬性字元合併為單一 `<span>`），`scrollback: 10000` 對 DOM 節點數為零額外負擔，並徹底免疫 WebGL Context 數量上限、D3D11 Atlas 揮發破圖及 Windows RDP / VM 軟體模擬異常。

---

## 渲染與尺寸同步流程圖

```mermaid
flowchart TD
    A["Dockview 分頁掛載 / 恢復可見 / 視窗縮放"] --> B["雙重 rAF 等待 Layout 與 IntersectionObserver 解開 _isPaused"]
    B --> C{"分頁是否實際可見？ (isConnected && width>0 && height>0)"}
    C -- "否（隱藏分頁）" --> D["禁止寫入 term.options.fontSize 以保護 WidthCache"]
    C -- "是（可見分頁）" --> E{"sizeMode 模式？"}
    E -- "自動 (auto)" --> F["同步全域 fontSize 並執行 FitAddon.fit()"]
    E -- "固定欄列 (SOL 80x24 等)" --> G["resize 至 fixed.cols x fixed.rows 並以 computeFixedFontSize 初估字級"]
    G --> H["呼叫 syncDomRendererMetrics 同步量測字寬與畫布尺寸"]
    H --> I{"shouldStepDownFixedFontSize 判定實測畫布超出窗格且 fontSize > 6？"}
    I -- "是" --> J["fontSize 遞減 1px 並重新執行 syncDomRendererMetrics"]
    J --> I
    I -- "否（完整塞入窗格）" --> K["更新 DomRenderer handleResize 與 term.refresh"]
    F --> K
    K --> L["按需透過 WebSocket 送出 PTY resize"]
```

---

## Proposed Changes

### 前端套件依賴清理

#### [MODIFY] [package.json](file:///root/testbench/web/package.json)
#### [MODIFY] [package-lock.json](file:///root/testbench/web/package-lock.json)
- 從 [package.json](file:///root/testbench/web/package.json) 的 `dependencies` 移除 `"@xterm/addon-webgl": "^0.18.0"`。
- 同步從 [package-lock.json](file:///root/testbench/web/package-lock.json) 移除 `packages[""].dependencies["@xterm/addon-webgl"]` 與 `packages["node_modules/@xterm/addon-webgl"]` 條目（離線精確編輯，確保無殘留依賴）。

---

### SOL 固定欄列實測回退純函式與單元測試

#### [MODIFY] [terminalSizing.ts](file:///root/testbench/web/src/utils/terminalSizing.ts)
- 匯出常數 `MIN_FIXED_TERM_FONT_SIZE = 6`（保留 `computeFixedFontSize` 預設 `minFontSize = 8` 以維持既有測試與呼叫端向下相容）。
- 新增並匯出 `ShouldStepDownFixedFontSizeParams` 與 `shouldStepDownFixedFontSize`：

```ts
export const MIN_FIXED_TERM_FONT_SIZE = 6;

export interface ShouldStepDownFixedFontSizeParams {
  currentFontSize: number;
  minFontSize?: number;
  canvasCssWidth: number;
  canvasCssHeight: number;
  scrollbarWidth?: number;
  availableWidth: number;
  availableHeight: number;
}

export function shouldStepDownFixedFontSize({
  currentFontSize,
  minFontSize = MIN_FIXED_TERM_FONT_SIZE,
  canvasCssWidth,
  canvasCssHeight,
  scrollbarWidth = 0,
  availableWidth,
  availableHeight,
}: ShouldStepDownFixedFontSizeParams): boolean {
  if (
    currentFontSize <= minFontSize ||
    availableWidth <= 0 ||
    availableHeight <= 0 ||
    canvasCssWidth <= 0 ||
    canvasCssHeight <= 0
  ) {
    return false;
  }
  const totalWidth = canvasCssWidth + Math.max(0, scrollbarWidth);
  return totalWidth > availableWidth + 0.5 || canvasCssHeight > availableHeight + 0.5;
}
```

#### [MODIFY] [terminalSizing.test.ts](file:///root/testbench/web/src/utils/terminalSizing.test.ts)
- 新增 `shouldStepDownFixedFontSize` 單元測試案例，涵蓋：
  - 實測 `canvasCssWidth + scrollbarWidth` 超出 `availableWidth + 0.5` 時回傳 `true`；
  - 實測 `canvasCssHeight` 超出 `availableHeight + 0.5` 時回傳 `true`；
  - 處於 `<= 0.5px` 浮點誤差範圍內時回傳 `false`（不誤降級）；
  - 已達 `minFontSize` 或無效數值時回傳 `false`。

---

### `TerminalRegistry` 移除 WebGL 與 `DomRenderer` 同步／SOL 防截斷實作

#### [MODIFY] [terminalRegistry.ts](file:///root/testbench/web/src/terminal/terminalRegistry.ts)
1. **移除 `WebglAddon` 生命週期與私有屬性**：
   - 移除 `import { WebglAddon } from "@xterm/addon-webgl"`。
   - 自 `TerminalInstance` 移除 `webglAddon`、`webglInitialized`；自 `createInstance` 移除 `customGlyphs` 與 `rescaleOverlappingGlyphs`。
   - 簡化 `ensureOpened(inst)` 為僅執行 `inst.term.open(inst.stage); inst.opened = true;`；移除 `teardownLocalPanel` 中的 `inst.webglAddon?.dispose()`。
   - 移除 `clearAllTextureAtlasesSafely` 內的 `clearTextureAtlas()` 呼叫。
2. **新增 `visibilityRaf` 生命週期管理**：
   - 在 `TerminalInstance` 新增 `visibilityRaf: number | null`（初始值 `null`），並建立 `cancelVisibilityRaf(inst)` 輔助函式，於 `detachDom` 與 `teardownLocalPanel` 中清理未執行的排程。
3. **新增私有輔助方法 `syncDomRendererMetrics(inst, refreshSpacing)`**：
   - 確保僅在 `inst.opened && this.isInstanceVisible(inst)` 時執行，同步更新 `_charSizeService.measure()`、按需重整 `DomRenderer` 的 `WidthCache` 與 `letter-spacing`（`handleDevicePixelRatioChange()`），並直呼 `renderer.handleResize` 與 `renderService.handleResize` 繞過 `IntersectionObserver` `_isPaused` 延遲：

```ts
private syncDomRendererMetrics(inst: TerminalInstance, refreshSpacing = false) {
  if (!inst.opened || !this.isInstanceVisible(inst)) return;
  const core = (inst.term as unknown as {
    _core?: {
      _charSizeService?: { measure?: () => void };
      _renderService?: {
        _renderer?: {
          value?: {
            handleDevicePixelRatioChange?: () => void;
            handleResize?: (cols: number, rows: number) => void;
          };
        };
        handleResize?: (cols: number, rows: number) => void;
      };
    };
  })._core;
  core?._charSizeService?.measure?.();
  const renderer = core?._renderService?._renderer?.value;
  if (refreshSpacing) {
    renderer?.handleDevicePixelRatioChange?.();
  }
  if (inst.term.cols > 0 && inst.term.rows > 0) {
    renderer?.handleResize?.(inst.term.cols, inst.term.rows);
    core?._renderService?.handleResize?.(inst.term.cols, inst.term.rows);
  }
}
```

4. **保護隱藏分頁的 `WidthCache` 與 `refreshAllOpenedMetrics`**：
   - 修改 `refreshAllOpenedMetrics()`：僅針對 `inst.opened && this.isInstanceVisible(inst)` 的分頁依序執行 `syncDomRendererMetrics(inst, true)`、`fitAndSync(id)` 與 `inst.term.refresh(0, Math.max(0, inst.term.rows - 1))`。
   - 修改 `setFontSize(nextSize)`：更新 `this.fontSize` 與 `localStorage` 後，**僅對 `this.isInstanceVisible(inst)` 為 `true` 的分頁**更新 `inst.term.options.fontSize`（僅 `auto` 模式）並執行 `fitAndSync(id)`、`syncDomRendererMetrics(inst, true)` 與 `inst.term.refresh(...)`；隱藏分頁不於離屏寫入 `fontSize`，留待切回可見時由 `fitAndSync` 套用，杜絕 `offsetWidth === 0` 污染 `letter-spacing`。
5. **強化 `fitAndSync(panelId, force)` 固定欄列實測 Step-Down 校正**：
   - 在 `if (fixed)` 分支：
     1. 先對齊 `if (inst.term.cols !== fixed.cols || inst.term.rows !== fixed.rows) { inst.term.resize(fixed.cols, fixed.rows); }`。
     2. 呼叫 `computeFixedFontSize({ ..., maxFontSize: this.fontSize, minFontSize: MIN_FIXED_TERM_FONT_SIZE })` 取得初估 `nextFontSize`。
     3. 若 `inst.term.options.fontSize !== nextFontSize`，寫入並執行 `this.syncDomRendererMetrics(inst, true)`。
     4. 讀取 `core?._renderService?.dimensions?.css?.canvas`，當 `shouldStepDownFixedFontSize` 回傳 `true` 時，迴圈執行 `appliedFs -= 1`、更新 `inst.term.options.fontSize = appliedFs` 並再次 `this.syncDomRendererMetrics(inst, true)`，直到實測寬高落入可用範圍或抵達 `MIN_FIXED_TERM_FONT_SIZE`（`6px`）。
   - 在 `else`（`auto`）分支：若 `inst.term.options.fontSize !== this.fontSize`，更新字級並先執行 `this.syncDomRendererMetrics(inst, true)` 後再呼叫 `inst.fitAddon.fit()`。
6. **統一 `attachDom`、`refreshVisible` 與 `forceResyncAndRedraw` 雙重 `rAF` 同步**：
   - `attachDom` 與 `refreshVisible` 透過雙重 `requestAnimationFrame`（記錄於 `inst.visibilityRaf`，先呼叫 `cancelVisibilityRaf(inst)`）確保於 `IntersectionObserver` 將 `_isPaused` 設為 `false` 後再執行 `fitAndSync(panelId)`、`syncDomRendererMetrics(inst, true)` 與 `inst.term.refresh(...)`。
   - `forceResyncAndRedraw(panelId)` 改呼叫 `syncDomRendererMetrics(inst, true)`、`fitAndSync(panelId, true)`、`inst.term.refresh(...)` 與既有 WebSocket `cols - 1` → `cols` PTY nudge 流程。

---

### CSS 固定欄列捲軸退讓、分頁組件與文件同步

#### [MODIFY] [tokens.css](file:///root/testbench/web/src/styles/tokens.css)
- 在 `.xterm-mount-root--fixed .xterm-mount-stage .xterm` 加入 `padding-right: 6px; box-sizing: content-box;`，將絕對定位 `.xterm-viewport` 的 `6px` 垂直捲軸推至 `.xterm-screen` 右側外部，避免覆蓋第 80 欄字元或框線。

#### [MODIFY] [TerminalPanel.tsx](file:///root/testbench/web/src/components/Workspace/TerminalPanel.tsx)
#### [MODIFY] [PopoutTerminalPanel.tsx](file:///root/testbench/web/src/components/Popout/PopoutTerminalPanel.tsx)
- `onDidVisibilityChange`（當 `ev.isVisible`）直接呼叫 `terminalRegistry.refreshVisible(params.panelId)`；`onDidActiveChange`（當 `ev.isActive`）呼叫 `terminalRegistry.refreshVisible(params.panelId)` 與 `requestAnimationFrame(() => terminalRegistry.focus(params.panelId))`，消除重複 `rAF` 排程與聚焦競態。

#### [MODIFY] [README.md](file:///root/testbench/README.md)
- 更新第 13 行功能敘述，將「WebGL 加速」移除以與實作保持一致。

---

## Verification Plan

### Automated Tests
於專案根目錄或 `web/` 依序執行以下檢查：

```bash
# 1. 前端工具單元測試（含新增的 shouldStepDownFixedFontSize 測試）
node --test web/src/utils/*.test.ts

# 2. 前端 TypeScript 型別檢查與 Vite 打包（確認無 @xterm/addon-webgl 殘留引用）
cd web && npm run build

# 3. 後端測試與 Linux / Windows 雙平台靜態檢查
make test
make vet
make vet-windows

# 4. 完整 Windows 桌面端交叉編譯（產出 bin/testbench.exe）
make build-windows
```

### Manual Verification
1. **多分頁切換與分屏壓測**：在 Windows 桌面端主視窗與獨立彈出視窗（`PopoutApp`）同時開啟 A（`自動`）、B（`SOL 80×24`）等多個分頁，反覆切換分頁、拖曳分割線與縮放視窗，確認字形清晰完整、無任何切半或破圖。
2. **隱藏分頁全域字級縮放測試**：在分頁 B 按 `Ctrl +` / `Ctrl -` / `Ctrl 0` 調整字級後切回分頁 A，確認分頁 A 的 `letter-spacing` 與字寬正常，右側欄位無被裁切。
3. **SOL 80×24 完整邊界驗證**：連線至 BMC SOL / BIOS / UEFI 或輸出 `80×24` 滿版框線（第 1～24 列、第 1～80 欄），逐步縮小視窗與分割窗格，確認第 24 列底部列與第 80 欄右框線完整可見、不被捲軸遮擋或截斷。
