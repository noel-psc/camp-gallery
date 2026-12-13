# OSS 异地备份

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
python3 -m unittest tests.test_backup_oss tests.test_deploy
```

CI 应执行上面的命令，并可额外执行 `bash -n deploy/backup-oss.sh`。测试使用假的 Docker 与 OSS CLI，验证上传、远端存在性、下载校验和恢复；不要在 CI 中注入真实 OSS 凭据。
