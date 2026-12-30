# 平台与研学项目设计基线（平台层对齐 noel-psc.cn）

本文件记录 `camp-gallery` 的当前设计分工：

- **与研学项目无关的平台层**（首页 `/`、错误页、教师登录 `/admin/login`、教师后台全部工作台）统一使用 `noel-psc.cn` 默认暖纸墨色板与**裸纸面 + 1px 横线**骨架，顶栏、侧栏与正文共画布 `#ECEBE6`，去掉多余的白底圆角外框。
- **项目列表与详情页**为每个研学项目展示专属徽标（《一纸千年》用 `paper-lesson.svg`、《追寻长征烽火迹，AI激扬少年志》用 `march-hills.svg`、其他新建项目用首字印章）。
- **研学项目前台与学生端**保留各自风格：《一纸千年》学生空间保持松烟宣纸绿（`pine`），《追寻长征烽火迹》路线、展馆、投屏与纪念册保持纸墨砖橙山河风。全站默认白昼模式，不引入访客配色器。

## 1. 平台层 Token（`web/static/style.css` / `web/static/teacher.css`）

- 四阶表面与边线：`--bg / --paper: #ECEBE6`（画布，与顶栏/侧栏共用）、`--surface: #F9F9F5`（微亮纸面，仅用于照片画廊卡、发布台双栏纸面、登录卡与浮层）、`--input-bg: #FFFFFF`、`--surface-subtle: #E3E1DA`、`--surface-hover: #DAD7CE`、`--line: #CBC9C1`（静音横线）、`--control-edge: color-mix(in srgb, var(--ink) 48%, var(--bg))`（清晰控件边线）
- 文字：`--ink: #222222`、`--ink-2: #5C5953`、`--ink-3: #6E6A62`
- 主操作色（砖橙）：`--accent: #B4370A`、`--accent-hover: #8F2D0A`、`--accent-soft: #F3DBD0`
- 独立危险色：`--danger: #A32720`、`--danger-hover: #821D17`、`--danger-soft: #F6DEDD`、`--danger-border: #DFB3B0`
- 语义状态：`--ok-ink: #1D5137` / `--ok-bg: #DDECE3` / `--ok-border: #B4D4C1`；`--warn-ink: #6B4910` / `--warn-bg: #F6ECD4` / `--warn-border: #E1CC99`
- 圆角与动效：`--radius-sm: 8px`、`--radius: 10px`、`--radius-lg: 14px`、`--motion-effects: 150ms cubic-bezier(0.2, 0, 0, 1)`、`--motion-fast: 200ms cubic-bezier(0.2, 0, 0, 1)`
- 字体与层级：统一无衬线栈，移除 `SimSun`。页面主标题 `clamp(26px, 2.4vw, 32px)`（字重 700，紧凑字距 `-0.02em`），正文 `14.5px–15px`，数字使用 `tabular-nums`。
- 无障碍与稳定性：桌面端启用 `scrollbar-gutter: stable`，补齐 `:focus-visible`、`prefers-contrast: more`、`forced-colors: active`、`prefers-reduced-motion: reduce`。

## 2. 动作与控件层级

1. **主操作**：实底砖橙 `#B4370A` 白字（如 `进入管理`、`公开发布`、`新建项目`、`按站提交`）。每屏/每面板仅突出最关键的下一步。
2. **次操作**：纸面 `--surface` 配 `--control-edge` 清晰细边深字（如 `保存草稿`、`导出`、`预览`、`取消`），悬停切至 `--surface-hover` 与砖橙描边。
3. **导航与行内轻操作**：无边框文字或浅灰悬停底，当前项用 `--accent-soft`、砖橙字重及柔细内描边区分。
4. **危险操作**：独立 `--danger: #A32720` 文字或描边，悬停淡红底（如 `撤回公开`、`删除`），不与主操作色混用。

## 3. 导航壳层与信息架构

- **桌面端（`> 820px`）**：固定左侧导航栏（`236px`）+ 右侧 `54px` 吸顶顶栏 + 内容区（`max-width: 1240px`）。
  - 顶栏品牌 `SWEET少年` 回 `/admin/projects`。
  - 主区：`研学项目`。
  - 进入某一期次后，侧栏展示当前项目名、期次副标与 `<nav aria-label="本期导航">`，并保留辅助入口 `期次与资料`、`课堂投屏 / 公开页`（不与公开分享页混淆）。
  - 侧栏底部（仅总管理员）：`教师团队`、`系统运维`；最底直接展示账号与 `退出` 按钮，不再把退出藏进孤立的 `<details>`。
- **移动端（`≤ 820px`）**：单行吸顶顶栏提供 `菜单` 按钮、当前页标题；点击打开左侧抽屉（遮罩/Esc 关闭）。
- **项目与期次入口**：项目列表与期次行直接给出 `进入管理` 主按钮，旁侧保留 `作品`、`期次与资料`、`投屏 / 公开页` 入口；总管理员点 `开设新一期` 才出现开期表单。
- **作品管理拆分**：
  - 长征课程将 `站点提交`（`/admin/collaborative/inbox?campaign=X&view=stations`，专注 10 站进度与提交入口）与 `全部作品`（`/admin/collaborative/inbox?campaign=X`，纯净 4 列画廊 + 单行筛选栏）拆为独立 Tab。
  - 个人创作《一纸千年》的 `作品` Tab 升级为 4 列缩略图画廊，图片支持灯箱放大查看原图，视频/Word/文章保留明确类型卡片与下载入口。
  - 展示发布页修正主次：`公开发布` 为实底主按钮，`保存草稿` 为次级按钮，`撤回公开` 为独立危险按钮；右侧候选池统一为白底卡片面板。

## 4. 研学项目独立风格（前台与学生端）

- **《一纸千年》学生个人空间（`personal.css`）**：通过 `html:has(.student-space), body:has(.student-space)` 锁定独立的松烟宣纸绿 `pine`（`#EDF2ED` / `#F7FAF7` / `#FFFFFF` / `#246649`），不随平台暖纸砖橙变化；课程介绍页（`.paper-course`）保留宣纸暖灰与衬线排印。
- **红联长征公开端、学生协同空间、课堂投屏与班级纪念册（`collaborative.css` / `gallery.css` / `collaborative-space.css` / `route.css` / `present.css` / `collaborative-book.css`）**：保留纸墨砖橙山河风（`#ECEBE6` / `#F9F9F5` / `#B4370A` / `#1D5137` / `#8C6216`），展馆进度与纪念册目录采用横细线分隔行，后台代传页继承平台壳层样式。
- 课堂投屏保留教室后排大字号与高对比聚焦环；班级纪念册完整保留 `@page` 与 `@media print` 纯白打印规则；路线地图不改动 Three.js/2D 几何计算逻辑。

## 5. 验收要求

- 使用脱敏虚构数据与本地样图，通过无头浏览器（严禁弹窗抢占桌面焦点）同时验收桌面端（`1440×900`）与手机端（`390×844`）真实渲染截图。
- 回归覆盖全部权限隔离与课程隔离约束：助教不可见管理/团队/导出入口；通用/小组课程不出现长征专用词；长征页不泄露个人访问码；`<nav aria-label="本期导航">`、表单挂载点与分页断言全部通过。
