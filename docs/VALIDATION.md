# Go 版验证记录

## GitHub Actions · Camp CI

- Push 和 PR：`go vet ./...`、`go test -short ./...`（含 HTTP 兼容性）、Node 测试及使用模拟 Docker 和 SSH 的部署脚本测试。
- 本地和 CI 先运行 `pnpm install --frozen-lockfile`、`pnpm typecheck`、`pnpm build`，再编译或测试 Go。Push 和 PR 在临时数据库上运行 `python tests/browser/browser_smoke.py` 的 `--projects`、`--staff`、`--operations`、`--upload`、`--editor`、`--book`、`--chunks`、`--live`、`--exports`、`--lighting` 和 `python tests/browser/browser_exhibit.py`。浏览器使用 Chrome、Playwright 1.56.0、Pillow 和 jsonschema。设置 `SMOKE_SCREENSHOTS` 为已有临时目录可留存模拟数据截图，含分享码的打印件仅限本机查看。浏览器模拟视口不代表真机或打印机验收。
- `--staff` 使用一名负责人和五名助教的独立浏览器会话，检查素材收集、旧草稿冲突、发布、撤回、撤权和审计。`--operations` 检查一纸千年选择框即时反馈；`--chunks` 在确认第一片后中断传输，检查续传偏移和最终回执。`--live` 验证教师进度更新，`--exports` 从本期的下载记录取回两种 ZIP 并核对清单与期次隔离。
- 仅手动：在 Actions → Camp CI → Run workflow 选择 `load`（旧站 81 人、普通小组研学 9 组和 81 人并发、`TestMixedTeacherClassroom` 混合图片、视频样本和文字，五名助教代传、一名负责人查看进度）或 `browser`（临时站点的 Chrome 教师操作、预览、投屏、桌面与手机尺寸地图切换、贴图失败和重试）。不定时执行，不自动部署。

`--upload` 和 `--editor` 按 [OpenAPI 表单契约](openapi.json) 校验上传回执、发布表单、保存结果和过期草稿的冲突响应。两类学生空间逐件保留请求标识；脚本不可用时普通表单仍可整批提交。上传和发布成功时，普通表单返回 303，接受 JSON 的请求返回 200 和下一页地址。失败时根据 `code`、`error`、`retryable` 和可选的 `field`、`retry_after` 提示处理。

`--editor` 检查长征课堂空名单、选站提交、同组多件计一次、实时回执与公开隔离、分页内多选、封面与顺序、撤销、未保存离开提醒、断线后保留输入、预览发布、归档后只读与紧急撤回。`--operations` 还核对同号变更、筛选导出和个人码打印范围。

`--projects` 从登录开始，检查桌面侧栏、手机菜单、单期直达管理、多期选择学校、课堂投屏返回本期和主动开期后才显示表单。覆盖同校跨征集方式开期、修改任务、复用设置、归档恢复及无路线和无全营的小组课堂。`browser_exhibit.py` 从项目进入长征路线，检查教师选站、课堂任务、作品、全营成果、投屏和管理链接均属于所选期次。两项检查均覆盖手机和桌面宽度。Go 用例覆盖独立前端与旧链接、名单重新分组、调组后进度与选材一致、发布快照、教师权限和各类存储独立迁移。

## 沿线分级地图

Push 和 PR 检查覆盖区域、父级匹配、缓存淘汰、私有读取和发布器的防覆盖行为。手动 `load` 另含 81 路本地签名并发，不连接 OSS。制作完真实图块和校验清单后，从项目根目录运行：

```bash
COLLABORATIVE_TEST_ROUTE_DIR="$HOME/.cache/camp-gallery/route-geo-50m" node --test tests/js/test_pyramid.js
COLLABORATIVE_TEST_ROUTE_DIR="$HOME/.cache/camp-gallery/route-geo-50m" uv run --with playwright==1.56.0 --with pillow python tests/browser/browser_smoke.py
```

首项验证九段中点的真实地形、同级接缝、跨区选档和延迟加载时的画面保留。第二项在临时站点读取本地成品，检查桌面和手机视口、连续平移多屏时是否闪回底图、首次放大传输量、缩小与刷新后高程复用，单块缺失时是否只在缺图处退档，以及从精细档退回沿线档后地形是否出现黑块。读到的字节数不含网络协议开销，不代表校园网络延迟。云端发布后仍要核实地图页跳转后的响应、跨域下载和实际浏览器显示。
## 历史验证记录

日期：2026 年 11 月 14 日。所有操作在开发机、本地临时数据目录及专用测试容器完成，未访问生产数据或部署服务器。

## 自动化

- `go test -race -v ./...`：14 项通过，覆盖迁移、活动隔离、CSRF、上传幂等、限制、清理、Range、ZIP、归档、并发和共享带宽。
- `go vet ./...`：通过。
- 进程退出实测：上传中发送 SIGTERM，进程继续等待，上传收到 HTTP 200、文件 SHA-256 正确后正常退出。
- `node --test tests/js/test_upload.js`：10 项通过，覆盖真实字节进度、保存状态、防止重复提交、JSON 成功确认、批次重试、文件保留、拖放和大小检查。
- Go 单独的并发用例：81 个各 1 MiB 的真实 HTTP 上传，全部成功，文件大小一致，活动保存并发没有超过配置。
- `bash -n run.sh deploy/push-acr.sh`、浏览器脚本语法检查及 Compose YAML 解析：通过。

## 容器与带宽

使用实际 Dockerfile，由 Podman 构建并运行静态 Go 镜像；只读根文件系统、UID/GID `1000:1000`、`--init`、去掉 capabilities，限制为 1.5 CPU、768 MiB 内存，`GOMEMLIMIT=512MiB`。上传并发为 8，额外队列 128；上传合计 90 Mbps，作品和 ZIP 出站合计 80 Mbps。

| 指标 | 结果 |
| --- | --- |
| 同时发起上传 | 81 路 |
| 每路文件大小 | 2 MiB，总计 162 MiB |
| 成功 | 81 / 81 |
| 完成用时 | 15.273 秒 |
| 应用文件吞吐 | 88.98 Mbps |
| 同期首页、后台、健康检查 | 441 次，全成功 |
| 页面请求 P95 | 2.14 ms |
| 页面请求最大值 | 86.0 ms |
| Podman 内存采样峰值 | 25.05MB |
| Podman CPU 采样峰值 | 24.16% |
| 健康检查 | healthy |
| 镜像大小 | 约 15.2 MB |

资源每秒采样，采集 35 个样本；内存为 Podman 报告口径，不能视为绝对瞬时峰值。测试共进行了两轮上传，最终只读校验 162 份文件，SHA-256 均与原始测试数据一致，staging 目录为空。上传过程中同时请求控制页面，验证其不进入大文件等待队列。

共享下载限速另有集成测试：作品文件与 ZIP 同时下载时共用同一个速率预算。排队占满上传通道时，首页、后台和健康检查仍可完成。取消等待会释放预算与上传名额。

## 真实浏览器

用 Chrome CDP 在 1360 px 桌面及 390 × 844 px 手机视口检查：

- 首页、登录、名单导入、新建活动、活动切换、学生空间、后台与活动管理，无水平溢出。教师菜单在手机端收起，展开后能进入项目，按 Esc 可关闭并返回菜单按钮。
- `--workbench` 覆盖预计人数留空、同名期次分流、从本期进入教师分工、未发布时归档与恢复。`--staff` 验证同名教师按账号区分，`--operations` 核对导入预览和筛选。
- 实际限速网络上传 2 MiB 图片，看到持续变化的字节和百分比，双击提交只产生一件作品，成功后回到查看状态。
- 不支持格式、大小超限、断网提示可见，所选文件保留，按钮恢复可重试。
- 实际生成并上传 H.264 MP4，浏览器能够加载并解码。
- `--operations` 粘贴带表头的 Excel 文本，检查两类名单筛选下载的 ZIP 只有匹配学生的 `学号姓名.png`。`TestCLIManageTwoSessions` 通过临时 HTTP 站点覆盖按项目期号开期、预览、导入、分工、下载、归档和恢复。
- 无未捕获 JavaScript 异常、无 CSP 阻止记录。

## 2026-11-19 安全加固

- `go vet ./...`、`go test ./...`、`go test -race -short ./...` 通过；新增 `internal/app/security_test.go` 覆盖旧 HTTP 配置兼容、HTTPS 代理可选启用、HTTPS 强制跳转/拒绝、HSTS、Secure cookie、可信代理客户端 IP 与 `X-Forwarded-Proto`，以及登录限流按客户端 IP。
- `python3 -m unittest tests.test_deploy` 8 项通过，原有更新、备份、回滚和并发锁行为保持不变。
- `node --test tests/js/test_upload.js` 15 项通过。
- `docker-compose.yml` 由 `podman-compose config`（含 `--profile tls` 和 build overlay）解析通过；未在真实 Docker 和公网证书环境执行。

## 适用范围

该压测使用本机回环网络、2 MiB 测试图片和开发机磁盘。CPU 配额及内存上限与目标主机留余量的配置一致，CPU 型号、磁盘性能、网络链路与真实 ECS 不同。不能据此保证 81 人从校园网络上传大视频的耗时，或承诺所有网络情况下均无超时。

上线前应备份原数据，按 `MIGRATION.md` 切换，再使用接近实际活动的文件和手机网络复测，观察云带宽、磁盘、页面响应及上传耗时。初始配置允许等待以保护页面；队列容量、磁盘余量或超时达到上限时会返回可重试提示。
