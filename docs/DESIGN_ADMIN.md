# 教师后台与全站设计基线（与 noel-psc.cn 同源）

本文件记录 `camp-gallery` 的当前设计依据，覆盖教师后台（清泉钴蓝 `cobalt`）以及首页、学生空间、对外展馆、课堂投屏与班级纪念册（松烟苔绿 `pine` / 纸墨砖橙 `paper`）。全站默认白昼模式，不引入访客配色器，确保照片显色准确和教室投影清晰。

## 1. 教师后台视觉与排版 Token（统一来源：`web/static/teacher.css`）

教师后台所有页面通过 `body.teacher-site`（及登录页 `body.teacher-login`）加载同一套借鉴自 `noel-psc.cn` `cobalt` 的 Token，不混用公开端纸墨砖橙变量（后台代传页同样继承钴蓝）：

- 四阶表面与边线：`--bg: #F4F7FC`、`--surface: #FFFFFF`、`--surface-subtle: #E8EFFA`、`--surface-hover: #DDE6F7`、`--line: #DCE4F2`（静音分隔线）、`--line-strong: #B6C3DA`、`--control-edge: color-mix(in srgb, var(--ink) 45%, var(--surface))`（交互控件清晰边线）
- 文字：`--ink: #151B28`、`--ink-2: #4E586C`、`--ink-3: #647087`
- 主操作色（清泉钴蓝）：`--accent: #2F4C8F`、`--accent-hover: #243B70`、`--accent-soft: #DCE6FF`
- 独立危险色：`--danger: #A32720`、`--danger-hover: #8C1F19`、`--danger-soft: #F6DEDD`、`--danger-border: #E5B7B4`
- 语义状态：`--ok-ink: #1D5137` / `--ok-bg: #DDECE3` / `--ok-border: #B8D8C5`；`--warn-ink: #6B4910` / `--warn-bg: #F6ECD4` / `--warn-border: #E3D0A0`
- 圆角与动效：`--radius-sm: 8px`、`--radius: 10px`、`--radius-lg: 14px`、`--motion-effects: 150ms cubic-bezier(0.2, 0, 0, 1)`、`--motion-fast: 200ms cubic-bezier(0.2, 0, 0, 1)`
- 字体：统一无衬线栈（`PingFang SC`、`Hiragino Sans GB`、`Microsoft YaHei UI`、`Microsoft YaHei`、`Noto Sans CJK SC`、`system-ui`），不在后台引入 `SimSun` 宋体。正文 `14.5px–15px`，`h1` `22px–24px`（字重 600），`h2` `16px–18px`（字重 600），数字使用 `tabular-nums`。
- 无障碍与稳定性：启用 `scrollbar-gutter: stable`、清晰的 `:focus-visible` 焦点环，以及 `prefers-contrast: more`、`forced-colors: active`、`prefers-reduced-motion: reduce` 适配。

## 2. 动作与控件层级

废除“全站链接和折叠标题统一套 1px 硬方框”的写法。可点击区域通过 `padding` 与 `min-height`（桌面 `34px–40px`，移动触控 `44px`）保证，视觉上严格区分三级：

1. **主操作**：实底钴蓝 `#2F4C8F` 白字（如 `进入管理`、`公开发布`、`新建项目`、`按站提交`）。每屏/每面板仅突出最关键的下一步。
2. **次操作**：白底 `--control-edge` 清晰细边深字（如 `保存草稿`、`导出`、`预览`、`取消`），悬停切至 `--surface-hover` 与钴蓝描边。
3. **导航与行内轻操作**：无边框文字或浅蓝灰悬停底，当前项用 `--accent-soft`、钴蓝字重及柔细内描边区分（如侧栏链接、表格内 `代传` / `二维码` / `资料` / `投屏`）。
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

## 4. 公开端与学生端配色规范（与 noel-psc.cn 同源）

- **首页与个人创作端（`pine` 松烟苔绿：`style.css` / `personal.css` / `course.css`）**：
  - 画布 `#EDF2ED`、浅面 `#F7FAF7`、卡片 `#FFFFFF`（确保儿童绘画/照片显色准确）、细线 `#C5D3C5`、主字 `#19241D`、次字 `#4C5D51`、主色 `#246649` / `#1B4F38` / 柔底 `#D4E8DD`。
  - 消除学生个人空间内的红绿打架，操作主色统一为松烟苔绿；折叠提示与文件选择取消刺眼红框，改用 `--control-edge` 安静边线。
  - 《一纸千年》课程介绍页（`.paper-course`）使用纸墨暖灰 `#ECEBE6` 与无 `SimSun` 的衬线栈。
- **红联公开端、学生协同空间、课堂投屏与班级纪念册（`paper` 纸墨砖橙：`collaborative.css` / `gallery.css` / `collaborative-space.css` / `route.css` / `present.css` / `collaborative-book.css`）**：
  - 画布 `#ECEBE6`、纸面 `#F9F9F5`、次级容器 `#E3E1DA`、悬停 `#DAD7CE`、细线 `#CBC9C1`、主字 `#222222`、正文 `#353430`、次字 `#5C5953`、砖橙主色 `#B4370A` / `#8F2D0A` / 柔底 `#F3DBD0`、森林绿状态 `#1D5137` / `#DDECE3`、琥珀金 `#8C6216` / `#F6ECD4`。
  - 展馆未发布站点进度列表与纪念册目录改为横细线分隔行，去掉旧版三文鱼色 `#B38179` 独立方框；`<summary>` 披露控件去框化；`collaborative-space.css` 不硬写砖橙变量，使教师后台代传页自然继承 `cobalt` 主题。
  - 标题衬线栈统一为 `"Noto Serif CJK SC", "Source Han Serif SC", "Songti SC", "STSong", serif`（移除 `SimSun`）。
  - 课堂投屏保留教室后排大字号与高对比聚焦环；班级纪念册完整保留 `@page` 与 `@media print` 纯白打印规则；路线地图不改动 Three.js/2D 几何计算逻辑。

## 5. 验收要求

- 使用脱敏虚构数据与本地样图，通过无头浏览器（严禁弹窗抢占桌面焦点）同时验收桌面端（`1440×900`）与手机端（`390×844`）真实渲染截图。
- 回归覆盖全部权限隔离与课程隔离约束：助教不可见管理/团队/导出入口；通用/小组课程不出现长征专用词；长征页不泄露个人访问码；`<nav aria-label="本期导航">`、表单挂载点与分页断言全部通过。
