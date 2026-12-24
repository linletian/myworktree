# PR #181 第3轮修复证据（issue #178，feature/issue178，HEAD 790834a）

> 仲裁裁定：第三轮评审意见 VALID——`svgSmilAttributeNames()` 按属性名全局剥离
> `type`/`values`，误删了 `feColorMatrix` 等合法静态元素的属性。选定方案：删除
> 全局 SMIL 属性名剥离分支，动画元素继续由元素 allowlist 删除，不依赖属性分支；
> 不只给 `feColorMatrix` 特判豁免。

## 修复内容

- `internal/ui/static/preview.html`（仅此文件 + 测试文件改动）
  - 删除 `sanitizeSvgElement` 中 `svgSmilAttributeNames()[local]` 的全局属性剥离
    分支（原约 589–592 行），`type`/`values` 等属性不再按属性名一刀切。
  - 删除因此不再使用的辅助函数 `svgSmilAttributeNames()`，并以注释说明取舍：
    `type`/`values` 等也是允许保留的滤镜元素（`feColorMatrix`、`feFunc*`、
    `feTurbulence` 等）的合法静态属性；SMIL 动画元素本身由元素 allowlist
    删除，其时序属性不会随动画元素残留。
  - 未改（安全规则一律保留）：`on*` 删除；`href`/`xlink:href` 危险值与 CSS
    `url()` 处理；元素 allowlist 与 `script`/`foreignObject`/SMIL 元素删除；
    序列化后的可执行元素兜底检查（`sanitizeSvgText` 尾部正则）；上一轮的
    load/error 状态机、URL 回收、raw endpoint 的 `Content-Disposition: attachment`、
    栅格/文本路径。
- `internal/ui/testdata/preview_image.test.mjs`
  - 删除 `makeImageUnits` 中对已删辅助函数的 `sliceBlock` 切片引用（否则测试
    工厂会因找不到 `function svgSmilAttributeNames(` 而失败）。
  - 新增静态属性保留测试（均执行从真实 `preview.html` 切片的净化函数）：
    - `feColorMatrix` 灰度样本 `<feColorMatrix type="saturate" values="0"/>`：
      `sanitizeSvgText` 后仍含 `type="saturate"` 与 `values="0"`、`<filter>`
      结构与 `filter="url(#gray)"` 引用保留，且净化幂等；
    - 表驱动 6 例：`feFuncR/G/B/A` 的 `type`（`gamma`/`discrete`/`linear`/
      `table` 及 `gamma`/`tableValues`/`slope` 等参数）与 `feTurbulence` 的
      `type`（`fractalNoise`/`turbulence`）在净化后保留，防止退化为单元素特判；
    - `sanitizeSvgBlob` 用例：净化后新 Blob 的文本同样保留
      `<feColorMatrix type="saturate" values="0"/>` 与 `<filter>` 结构。
  - 安全向量回归测试继续通过：`script`、`on*`、`foreignObject`、SMIL 元素、
    危险 `href`、CSS `url()`。

## 自测（仓库根，全部退出码 0）

| 命令 | 退出码 | 关键计数 |
|---|---|---|
| `node --test internal/ui/testdata/preview_image.test.mjs` | 0 | tests 28, pass 28, fail 0（第2轮 25 + 新增 3） |
| `go test ./internal/ui -run '^TestPreviewImageHandling$' -count=1` | 0 | ok myworktree/internal/ui 0.609s |
| `go test ./internal/app -run '^TestHandleWorktreeFileContentSVGStillValidatesText$' -count=1` | 0 | ok myworktree/internal/app 0.011s |
| `go test ./internal/app ./internal/ui -count=1` | 0 | ok myworktree/internal/app 133.213s；ok myworktree/internal/ui 21.771s |

（未做 `git add/commit/push`，未启动浏览器/沙盒/真机，未新增依赖，未改用
iframe/srcdoc 方案；`git diff` 仅涉及上述两个文件。）

## 证据边界（诚实标注）

Node stub 的 `DOMParser`/`XMLSerializer` 只证明净化结果的属性保留与安全
向量清除（序列化文本断言）；**不证明真实浏览器像素对比**——净化后
`feColorMatrix` 灰度滤镜在真实浏览器的实际渲染效果由 tester 沙盒差量复验
负责。同样，删除属性分支后仅靠元素 allowlist 兜底动画元素的论断，真实
浏览器下的脚本不执行行为仍以沙盒复验为准。

## 未修复 / 已发现问题

- 无已知未修复问题。删除全局 SMIL 属性分支的已知代价（记录备查，非阻塞）：
  允许元素上若出现 `begin`/`dur`/`values` 等 SMIL 语义属性，现会保留，但这些
  属性在非动画元素上无渲染/执行效果；动画元素本身仍由 allowlist 删除，
  且 `onbegin` 等事件属性仍由 `on*` 分支删除。
