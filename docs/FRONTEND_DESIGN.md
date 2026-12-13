# KnoPilot 前端 Apple Design 视觉与交互规范

前端采用 React 19 + TypeScript + Vite 构建，遵循 Apple Human Interface Guidelines（macOS / iOS 响应式双模式）与 `apple-design` 技能规范。

## 1. 设计核心原则
- **双层视觉层次（`materials.md › Liquid Glass`）**：
  - **功能悬浮层（Functional Layer）**：左侧 Sidebar、顶部 Sticky Toolbar、窄屏底部浮动 Tab Bar、弹窗 Sheet 顶部栏使用 Liquid Glass 磨砂材质（`backdrop-filter: blur(24px) saturate(180%)` + 半透明描边）。
  - **内容层（Content Layer）**：所有知识库卡片、分片编辑器、对话消息、推理步骤折叠卡片、评测对比图表、Trace 时间线均使用实色语义背景（`--bg-cell`、`--bg-grouped`），绝不在内容卡片或正文后方使用毛玻璃模糊。
- **语义配色与自动深浅色（`color.md` / `dark-mode.md › Best practices`）**：
  - 完整复用 Apple 语义 CSS 变量（`--bg`、`--bg-2`、`--bg-grouped`、`--bg-cell`、`--label`、`--label-2`、`--placeholder`、`--separator`、`--fill-2`、`--accent`、`--accent-fill`、`--accent-text`、`--red`、`--green`、`--orange`）。
  - 通过 `@media (prefers-color-scheme: dark)` 自动跟随系统深浅色，不向最终用户暴露手动深浅色切换按钮。
  - 所有文本与背景组合对比度达到 `>= 4.5:1`（交付前运行 `apple-design/scripts/contrast.mjs` 验证）。
- **排版与系统字体（`typography.md › Using system fonts`）**：
  - 使用系统字体回退列表 `-apple-system, BlinkMacSystemFont, "SF Pro Text", "PingFang SC", "Hiragino Sans GB", "Microsoft YaHei", sans-serif`，不加载外部字体文件。
  - 严格使用 `rem` 字号阶梯，避免小字号使用 Thin/Light 字重。
- **响应式布局与无障碍（`layout.md` / `accessibility.md`）**：
  - 宽屏（`>= 900px`）：采用 macOS 风格双栏分屏（260px 左侧导航 Sidebar + 右侧主工作区 + 可滑动右侧引用原文抽屉）。
  - 窄屏（`< 900px`）：Sidebar 自动隐藏，底部展示浮动玻璃态 Tab Bar，全部交互按钮触控热区 `>= 44×44px`。
  - 完整支持 `:focus-visible` 键盘焦点环、`prefers-reduced-motion: reduce`、`prefers-reduced-transparency: reduce`、`prefers-contrast: more`。
  - 状态展示绝不单靠颜色区分，同步搭配文字标签与清晰图标（使用 `lucide-react` 统一描边风格图标）。

## 2. 页面与导航结构（五项一级导航）
1. **对话与推理（Chat）**：
   - 左侧会话列表（新建、切换、删除）与知识库范围多选器。
   - 中央对话流：实时渲染 SSE 流式回答、可展开/折叠的 Agent ReAct 步骤卡片（展示 `thinking`、并发/串行 `tool_call` 入参、`tool_result` 耗时与摘要、`compaction` 压缩提示）。
   - 回答正文中的 `[1]`、`[2]` 引用角标可点击，平滑滑出右侧 **引用原文高亮抽屉**（显示知识库名、文档名、章节路径、页码、相似度得分与原文高亮片段）。
   - 收到 `hitl_request` 事件时弹出 **人工确认 Sheet**（展示风险说明、工具名、参数 JSON，提供“批准执行”与“拒绝”操作）。
2. **知识库（Knowledge）**：
   - 知识库列表与配置弹窗（父/子分块大小、重叠长度、Embedding 模型、向量/关键词权重、Rerank 阈值、可见范围）。
   - 文件拖拽上传区（支持 Markdown、HTML、TXT、CSV、Excel、DOCX、PDF），展示实时异步解析状态胶囊（`pending → parsing → chunking → embedding → ready / failed`）与自动轮询，支持失败重试与覆盖重传。
   - 点击文档进入 **分片预览与在线编辑视图**：可切换查看父分片与子分片、章节路径与页码，直接修改分片文本并保存触发增量向量重算。
3. **长期记忆（Memory）**：
   - 分组列表展示当前用户的跨会话长期记忆条目（按分类 `preference` / `fact` / `profile` / `habit` 筛选）。
   - 支持手动新增、内联编辑、删除，以及按会话一键触发记忆提炼。
4. **评测与追踪（Eval & Trace）**：
   - 顶部 Segmented Control 切换“离线评测”与“Trace 回放”。
   - **离线评测**：导入/新建测试集、一键执行评测、以清晰可视化柱状对比图与指标卡展示“纯向量检索”与“混合检索 + Rerank”的 `Recall@K`、`MRR`、`NDCG` 与平均耗时（ms）变化，并支持展开单条用例命中对比。
   - **Trace 回放**：按 `session_id` 搜索追踪记录，点击查看每轮耗时、Token 消耗、多路召回原始分数、Rerank 重排前后名次变化卡片以及工具调用入参/出参详情。
5. **集成与设置（Settings）**：
   - 内置 **MCP Server 端点管理**：创建端点（展示一次性 API Key 与复制按钮）、配置授权知识库与限流次数、查看 Claude/Cursor Streamable HTTP 接入 JSON 示例。
   - **模型与搜索服务配置**：配置外部 OpenAI 兼容 LLM、Embedding、Rerank、VLM、Web Search 地址与密钥（留空自动使用内置确定性引擎）。
