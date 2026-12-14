# 数据库快照与 OSS 异地备份

## 在线加密快照

适用于 v15 及以上、作品和共享资料都在私有 OSS 的站点。`deploy/backup-db.py` 只备份 SQLite、`.env` 与 `docker-compose.yml`，不启动第二个应用，不停服。与发布共用 `.camp-update.lock`。使用 Linux、Python 3.11+、GnuPG 2.4，`/dev/shm` 至少预留两份数据库的空间。备份前核实两个桶已完成迁移，确认 `--data` 是当前容器的 `/data` 挂载源目录。

1. 在恢复机保管带口令的 GPG 解密密钥，另留离线副本。用 `gpg --export 指纹 > recipient.gpg` 只导出公钥，核对指纹后交给备份机。不要将私钥或口令放到服务器、Git 或备份目录。
2. 在部署目录执行下列命令，输出选择独立存储的新文件。备份目录必须已存在。记录输出的 SHA-256 到独立可信位置，并核对异机收到的密文；仅保留同机文件不算异地备份。

```bash
python3 backup-db.py backup --site . --data /实际挂载源目录 \
  --recipient /安全目录/recipient.gpg --out /独立存储/camp-20261214.gpg
```

3. 在恢复机上用原密钥解密到不存在的新目录。脚本检查密文摘要、解密结果、文件清单、SQLite 完整性和外键。脚本不覆盖任何已有文件。**解密后目录含学生信息及部署密钥**，只用于隔离演练或经授权的恢复，不提交、不外传。恢复中断时另选新目录。

```bash
python3 backup-db.py restore /独立存储/camp-20261214.gpg \
  --sha256 已单独保存的64位摘要 --dest /恢复区/camp-20261214
```

4. 先不要启动网站。使用包含 `works-oss restore all` 的程序，给恢复进程配置与备份对应的两桶只读访问权限、站点配置和 `DATA_DIR=/恢复区/camp-20261214/data`。本机二进制不自动加载 `.env`。仅在隔离卷执行 `camp works-oss restore all`，再执行 `camp works-oss verify all`。前者按期次回填原件、预览、发布快照引用和共享资料，遇已有文件只核对不覆盖，缺件或内容冲突即停止。可重跑，已启动过的卷拒绝回填。新卷属主需匹配运行用户。不要直接用恢复出来的 Compose 启动，它默认使用命名卷。
5. 比对期次、学生与作品数，在隔离环境抽查原二维码及原件。实际接管前须停写、保全线上卷并单独确认。不要让演练应用连接生产写权限或执行生产队列。

快照不包含临时上传、导出包、部署镜像或媒体历史版本。回填比对的是 OSS **当前**内容，不是快照时间点的文件摘要。OSS 对象已删除、已替换或仅在本地时，仍需相应时点的完整备份。快照命令本身不配置定时任务或上传目标。

## 完整卷备份

`deploy/backup-oss.sh` 将正在运行的 camp 容器的完整 `/data` 卷（包括 `camp.sqlite3`、原始媒体和上传目录）制作成 gzip tar 包，上传到**独立的 OSS 桶**，并上传 SHA-256 校验文件。脚本不会删除或迁移本地数据；备份完成后会恢复服务。执行期间会有短暂维护窗口，请避开上传高峰。

## 前置条件

- 在服务器部署目录执行，目录中有 `.env` 和 `docker compose`；运行账号能访问 Docker。
- 安装阿里云 `ossutil`，并先用 `ossutil config` 配置专用、最小权限的 RAM 账号。也可用 `OSSUTIL_BIN` 指定 CLI，`OSSUTIL_CONFIG` 指定权限为 `600` 的配置文件。
- 设置 `OSS_BUCKET`、`OSS_ENDPOINT`、`OSS_PREFIX`。endpoint 必须是 `https://`；备份桶应为独立桶、私有读写、开启版本控制和服务端加密，不要配置匿名访问或公共读。建议把 endpoint 固定为地域内网/专用域名（仍使用 HTTPS）。

示例（不要把密钥写入脚本或提交仓库）：

```bash
export OSS_BUCKET=camp-gallery-disaster-recovery
export OSS_ENDPOINT=https://oss-cn-hangzhou.aliyuncs.com
export OSS_PREFIX=camp-gallery/data
export OSSUTIL_CONFIG=/root/.ossutilconfig
chmod 600 "$OSSUTIL_CONFIG"
```

## 备份、校验、恢复

```bash
# 名称应使用不含秘密的时间戳或事件编号
sudo -E bash ./deploy/backup-oss.sh backup "$(date -u +%Y%m%dT%H%M%SZ)"
sudo -E bash ./deploy/backup-oss.sh verify 20261214T120000Z
sudo -E bash ./deploy/backup-oss.sh restore 20261214T120000Z /var/lib/camp-restore
```

`restore` 只解包到明确指定的目标目录，目标不能是 `/`；它不会覆盖线上容器，也不会自动替换现有 `/data`。核对数据库和媒体后，按维护流程停站并由管理员将恢复目录导入数据卷。恢复前应保留现有数据卷快照。下载后脚本先校验 SHA-256，再解包；缺少校验文件或对象不完整会失败。

远端对象为 `<OSS_PREFIX>/<名称>.tar.gz` 和对应 `.sha256`。对象和日志中不包含管理员密码、密钥或 OSS 访问密钥；请仍按机密数据处理备份内容，限制 RAM 账号仅能访问该桶/前缀，定期轮换密钥。禁止把备份 URL 放到网页、工单或聊天中。

## CI

本地脚本测试不访问网络或真实桶：

```bash
python3 -m unittest discover -s tests/ops
go test ./internal/app -run 'TestWorkRestore|TestWorkMigration|TestProjectMaterials'
```

CI 使用临时 GPG 密钥与合成数据验证在线备份，使用本地对象服务验证回填。完整卷测试使用模拟 Docker 与 OSS CLI，无需云端凭据。
