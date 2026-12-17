# Go 版迁移与部署

本版本将运行时改为 Go，保留 `data/camp.sqlite3`、`data/uploads/`、学生 token 和 `/s/<token>` 路径。服务名继续使用 `camp`。示例新镜像标签为 `v2.0.0-go`，需要先完成构建推送，服务器才能拉取。

升级后总管理员需重新登录，账号默认 `admin`，原密码不变，不再支持留空账号。可在 `.env` 设置 `ADMIN_USERNAME` 和 `ADMIN_DISPLAY_NAME`，并同步新版 Compose 后重建服务。账号不能与已有教师（含停用账号）重复。教师账号和分工不变。

## 1. 在开发机发布镜像

先运行本地检查，再登录并构建推送。此操作会向仓库发布镜像，请自行选择发布时机：

```bash
pnpm install --frozen-lockfile
pnpm typecheck
pnpm build
go test -race ./...
node --test tests/js/test_*.js
export ACR_REGISTRY=crpi-krl99lxt28fuqfvk.cn-shanghai.personal.cr.aliyuncs.com
export ACR_NAMESPACE=noel-dev
# 按安装的工具二选一；交互输入仓库凭证。
podman login "$ACR_REGISTRY"
# docker login "$ACR_REGISTRY"
./deploy/push-acr.sh v2.0.0-go
```

脚本支持 Docker buildx 或 Podman，默认目标架构 `linux/amd64`。如果已在本机验证镜像，可设置 `SOURCE_IMAGE=localhost/camp-gallery:v2.0.0-go` 后执行脚本，复用它来推送。镜像是否发布，以命令成功结果为准。

在原部署目录更新 `docker-compose.yml`，保持 Compose 项目名和数据卷不变。保留原 `.env`，不要用示例文件覆盖。

正式站点在 `/opt/camp-gallery`，使用 `PUBLIC_BASE_URL=https://camp.noel-psc.cn`、`BIND_ADDR=127.0.0.1`、`PORT=18081`。`TRUSTED_PROXIES` 只填容器实际看到的代理网关地址（单个 IPv4 用 `/32`）。共享 Caddy 负责 HTTPS 和 HTTP 8000 的 308 跳转（私有缓存 24 小时），不启用 Compose 的 `tls` profile。保留旧码期间不启用主域 HSTS。

更新后检查 `curl -fsS http://127.0.0.1:18081/healthz` 和 `curl -fsS https://camp.noel-psc.cn/healthz`，确认旧码的路径与查询参数完整。域名切换回退时先恢复共享代理中活动站点的切换前规则并重载，释放 8000，再恢复同一份备份中的 `.env` 和 Compose 配置，只重建 `camp`。不要覆盖其他站点的新改动。

## 2. 切换前完整备份

首次打开低于第 16 版的已有数据库时，应用先在数据目录的 `backups/` 留存迁移前数据库，再按顺序升级。第 7 版引入教师分工，第 8 版加入后台任务、操作记录和图片预览，第 9 版记录远端导出包的位置和大小，第 10 版仅把旧默认活动名更正为「一纸千年」，自定义标题不变。原管理员密码和学生链接不变。保留单实例，切勿用两个应用进程同时挂载相同数据卷。回退时使用同一时间点的完整数据卷和旧镜像；仅恢复数据库会使后来上传的作品与记录不一致。

第 11 版把每条历史个人活动、小组研学记录各自作为独立项目的第一期。标题相同也不会自动合并。学生链接、公开分享、教师权限和作品仍属于原期次。使用新版本的项目管理入口再次开期。历史数据没有学校、人数等信息时留空，不靠标题猜测。

第 13 版移除未上线的网页编辑器。若曾运行第 12 版，旧编辑内容只保留在升级前的数据库备份中，不再渲染。活动、作品、教师权限和二维码不变。

第 14 版保留项目编号、期号、活动编号和原教师分工。项目的征集方式改为新一期的默认值，不再约束其他期次。升级前原始个人活动（编号 1）保留古风提示；新开个人课需明确选择。已有协作路线、发布记录与全营成果不变。

第 15 版增加可选的教师姓名。已有教师继续用原账号和密码登录，未设置姓名时显示账号。现有教师分工不变，开新一期不会自动授予往期教师权限。

第 17 版将长征课程改为教师按站点提交。仅更新原版活动方式和使用说明，教师自编内容不改。旧个人作品和已发布版本保留。长征课程旧资料包中的个人码不再分发，旧包到期，请从「站点提交 → 下载记录」重新导出。其他课程的资料包不变。

第 16 版将长征课程主题统一为「追寻长征烽火迹，AI激扬少年志」。已有长征期次（含归档期次）逐期更新。只有当前仍以长征课为默认配置的项目才更新项目名称、介绍和默认任务。保留原有站点链接、分享码、学生个人码和名单。

第五站静宁交给第 5 组，第六站六盘山交给第 6 组。迁移会校正这两站的原版任务和任务开头的“第5组”“第6组”分工。自编任务正文中提到的其他小组保留原文，试升级时请核对其中的分工。

**切换前先在隔离副本上试升级。** 需要调整站组关系的期次中，只要两组有素材、草稿或发布版本（含已移除素材和已撤回版本），应用就会停止启动并回滚本次迁移，逐期报告项目号、期号和数量。继续使用原版本，请任课教师确认归属和处理方式后再迁移。不要通过删除作品或修改版本号跳过核对。

第 12 版将旧类型、教师权限、审计、队列、项目编号和发布记录一并迁移。既有活动保留原网页和地图。旧 `/honglian`、`/admin/hl`、`/hl-tiles/` 和旧静态资源地址通过 308 跳转；已发放的个人码和分享码地址不变。

首次打开数据卷时，在 `uploads/` 内按 `projects/项目编号/sessions/期号/` 分开存放 `originals/` 和 `previews/`。文件系统须支持同卷硬链接。全部目标确认后才移除原位置的目录项。缺件或冲突会阻止启动，需从备份核对，不要手工跳过。回退须同时恢复升级前的完整数据卷及镜像。

地图沿用原桶和域名；新配置使用 `COLLABORATIVE_OSS_TILES`、`COLLABORATIVE_ROUTE_TILES`。如切换资源位置，先核验 `MAP_OSS_BUCKET`、`MAP_OSS_DOMAIN`（不带协议）、`MAP_OSS_PREFIX` 下的 `tiles/`。地图读取角色可用 `MAP_OSS_ROLE` 指定，地图与资料共桶时，未指定的地图角色优先沿用 `ASSET_OSS_ROLE`，其次为 `WORK_OSS_ROLE`。应用角色只读地图；发布写入使用单独限定目录的身份。

自定义域名证书由独立的 cert-manager 服务管理，应用只使用已验证的 HTTPS 域名。研学服务器不需要 DNS 改写、证书签发或部署权限。

### 可选：作品与教学资料迁移到私有 OSS

双桶迁移完成后，可为数据库和配置单独做[在线加密快照](OSS-BACKUP.md)。灾后在隔离目录解密后，先用 `works-oss restore all` 从两个私有桶回填引用文件，再验证。不要将这个命令用于正在运行的数据卷，也不要用轻量快照替代升级前的全卷备份。

先备份全卷，参考 [异地备份与恢复](OSS-BACKUP.md)。按需在上海启用作品、教学资料其中一个或两个私有桶，开启阻止公共访问与服务端加密。对应角色需有已启用桶的 GetBucketAcl 和以下目录的 GetObject、PutObject、DeleteObject、AbortMultipartUpload、ListParts 权限：作品桶 `projects/*/sessions/*`、`staging/*`、`exports/*`，教学资源桶 `projects/*/shared/*`。地图瓦片单独授权只读。项目共用课件和地图文件位于教学资源桶  `projects/项目编号/shared/`。各期原件和预览分别位于 `projects/项目编号/sessions/期号/originals/` 和 `projects/项目编号/sessions/期号/previews/`。两个编号均至少六位，项目改名不改变路径。配置 CORS 仅允许正式站 HTTPS 来源的 PUT、GET、HEAD 和 Content-Type、Range 请求头。`staging/` 一天过期，`exports/` 两天过期兜底，清理未完成分片；不要给原件和预览设置过期时间。

以下命令使用含迁移工具的新版镜像和新版 Compose。先在停写的第 8 版或更新的数据卷执行；不要并行启动应用。作品使用 `WORK_OSS_BUCKET` 和 `WORK_OSS_ROLE`，教学资料使用 `ASSET_OSS_BUCKET` 和 `ASSET_OSS_ROLE`（未填沿用 `WORK_OSS_ROLE`）。未启用的桶及其域名留空。`inventory`、`copy` 和 `verify` 后可指定 `works`、`materials` 或 `all`，省略范围时处理已配置的类别，无桶时仅支持本地盘点。先执行 `upgrade` 再复制，任何报错都不要切换。`inventory` 仅读本地文件，`copy` 跳过内容相同的对象，遇到冲突停止；`verify` 按数据库引用逐件比对原件、两档预览及发布快照的长度与 SHA-256。命令只输出汇总，不上传学生名单或数据库。

```bash
docker compose run --rm --no-deps camp works-oss upgrade
docker compose run --rm --no-deps camp works-oss inventory
docker compose run --rm --no-deps camp works-oss copy
docker compose run --rm --no-deps camp works-oss verify
```

核验一致后才用相同配置启动单实例。用隔离活动验证浏览器跨域上传、签名视频拖动、图片显示和导出，再开放入口。若默认域名限制浏览器预览，须先绑定独立域名并启用 HTTPS，将域名（不含协议和路径）分别填入 `WORK_OSS_DOMAIN` 和 `ASSET_OSS_DOMAIN`。不能通过开放公共读绕过。切回本地模式时清空对应桶名、域名及不再使用的角色变量，保留当前数据卷和兼容的应用版本；远端 ZIP 需要重新生成。恢复更早的数据库前须单独保护切换后新收到的作品。

以下命令在服务器原部署目录执行。备份前先拉取用于打包的工具镜像，减少停机时间。请先结束正在进行的上传，选择活动低峰操作。

```bash
cd ~/camp-gallery
mkdir -p backups
chmod 700 backups
docker pull docker.io/library/alpine:3.23
container_id=$(docker compose ps -aq camp)
OLD_IMAGE=$(docker inspect "$container_id" --format '{{.Config.Image}}')
volume_name=$(docker inspect "$container_id" --format '{{range .Mounts}}{{if eq .Destination "/data"}}{{.Name}}{{end}}{{end}}')
test -n "$volume_name" || { echo '未找到原 /data 数据卷，请先核对挂载'; exit 1; }
printf '%s\n' "$OLD_IMAGE" > backups/old-image.txt
cp .env backups/env-before-go
chmod 600 backups/env-before-go
docker compose stop camp
backup_file="camp-before-go-$(date +%Y%m%d-%H%M%S).tar.gz"
docker run --rm --user 0:0 \
  --mount "type=volume,src=$volume_name,dst=/data,readonly" \
  --mount "type=bind,src=$(pwd)/backups,dst=/backup" \
  -e "BACKUP_FILE=$backup_file" \
  docker.io/library/alpine:3.23 \
  sh -c 'tar -czf "/backup/$BACKUP_FILE" -C /data .'
test -s "backups/$backup_file"
```

最后一条成功后，再更新镜像。备份包含 SQLite、WAL/SHM（如存在）、作品原文件及原有子目录。请将备份复制到另一台设备或独立存储。若打包失败，保留数据卷，先恢复旧服务并排查，暂缓切换。

## 3. 启动 Go 版

编辑服务器 `.env`，将 `IMAGE` 改为已成功推送的标签，其余原有设置保留：

```dotenv
IMAGE=crpi-krl99lxt28fuqfvk.cn-shanghai.personal.cr.aliyuncs.com/noel-dev/camp-gallery:v2.0.0-go
PUBLIC_BASE_URL=http://noel-psc.cn:8000
MAX_CONCURRENT_UPLOADS=8
MAX_QUEUED_UPLOADS=128
MIN_FREE_DISK_MB=512
UPLOAD_TIMEOUT_SECONDS=7200
UPLOAD_BANDWIDTH_MBPS=90
DOWNLOAD_BANDWIDTH_MBPS=80
```

然后执行：

```bash
docker compose pull camp
docker compose up -d camp
docker compose ps
docker compose logs --tail=100 camp
curl -fsS http://127.0.0.1:8000/healthz
```

如需 HTTPS，可改用 Caddy（`--profile tls`，设置 `PUBLIC_BASE_URL=https://...`、`SITE_ADDRESS`；`TRUSTED_PROXIES` 可选，填 Caddy 容器 IP/CIDR 才启用应用层强制跳转和真实客户端 IP）或已有 nginx；旧二维码要保留 8000 时设 `BIND_ADDR=0.0.0.0`，否则可设 `127.0.0.1`。HSTS 默认关闭。

原卷由 UID 1000 写入，本版本延续同一 UID。若之前使用自定义宿主目录挂载，需要确认该目录可由 `1000:1000` 读写。避免同时启动两个程序进程访问同一个数据目录。

首次检测旧表结构时，程序先在 `/data/backups/` 写入 `camp-before-go-*.sqlite3`，再用事务补充活动表、活动关联、上传批次表和索引。**此自动备份只有数据库，不能替代上一节的完整备份。** 原学生统一归入默认活动；原文件路径与 token 保持不变。迁移失败会停止启动并打印原因，不要删除数据后重试。

数据库升级到第 6 版时，先备份旧库，再校正未归档的 `honglian-2026` 活动中仍使用原版预置史料的站点，包括第 5 版的何家冲出发时间表述与独树镇战斗地点。站名、时间、地点、故事或来源中任一项已编辑，整条史料保留，需由老师对照[十站考证](COLLABORATIVE_ROUTE.md)复核。分组、排序、任务、标注位置和作品不变。

## 4. 上线验收

1. 扫描一张已印刷的旧二维码，确认姓名、班级、学号及旧作品正常。
2. 用专门的测试学生上传一张图片、一段实际手机视频，查看进度、默认查看页及编辑功能。
3. 在后台导出本期 ZIP，核对原文件和 CSV。打印预览标签、贺卡，试扫其中二维码。
4. 新建下一期测试活动，确认名单和统计相互独立；归档后扫码仍可查看。
5. 观察 `docker stats`、磁盘余量与日志。正式活动前，按接近实际文件大小和网络条件进行并发测试。

本机自动化包含 81 个并发、各 1 MiB 的 HTTP 上传，并在有限制的本地容器中完成 81 路各 2 MiB 上传，详情见 [验证记录](VALIDATION.md)。服务器 2 核 2 GB 是否满足实际活动，还取决于文件总量、磁盘和公网带宽；视频流量需要另测。程序会让超出保存并发的请求等待，队列满后提示重试。请核对云控制台的公网出站带宽，普通 `iperf3 -c` 测到的是客户端发送、服务器接收方向。

## 5. 回退

保留 `backups/old-image.txt` 中的旧镜像和完整数据备份。Go 版增加了多活动数据，旧 Python 程序不会按活动隔离，因此回退时应使用迁移前的完整备份。回退到该备份会丢失备份之后新增的操作；先另存当前数据，再决定。

建议将迁移前备份恢复到一个**新数据卷**，保留当前 Go 数据卷便于核对。下面的 `camp-rollback-YYYYMMDD`、备份文件路径需替换为实际值：

```bash
docker compose stop camp
docker volume create camp-rollback-YYYYMMDD
docker run --rm --user 0:0 \
  --mount type=volume,src=camp-rollback-YYYYMMDD,dst=/data \
  --mount "type=bind,src=$(pwd)/backups,dst=/backup,readonly" \
  docker.io/library/alpine:3.23 \
  sh -c 'tar -xzf /backup/实际完整备份文件.tar.gz -C /data'
```

创建 `docker-compose.rollback.yml`，让同一个服务使用恢复后的外部卷：

```yaml
volumes:
  camp-data:
    external: true
    name: camp-rollback-YYYYMMDD
```

用旧镜像启动：

```bash
OLD_IMAGE=$(cat backups/old-image.txt)
IMAGE="$OLD_IMAGE" docker compose -f docker-compose.yml -f docker-compose.rollback.yml up -d camp
```

之后所有 Compose 操作继续带上此 override 文件，直到有计划地恢复正式卷配置。不要删除当前卷或执行 `down -v`。

## 构建与数据兼容

从项目根目录运行 `go build -o camp ./cmd/camp`。代码分包不改变数据库版本、数据目录、对象键和已印发链接。前端资源位于 `web/`，对外仍使用 `/static/`。

移除：`app.py`、`requirements.txt`、`tests/test_export.py`。原实现仍可从 Git 历史检出，服务器旧镜像需要另外保留。

`docker-compose.build.yml` 和 `deploy/push-acr.sh` 沿用原文件。此次开发不自动推送镜像、不访问生产数据、不修改服务器、不创建 Git 提交。
