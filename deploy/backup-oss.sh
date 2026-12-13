#!/usr/bin/env bash
# 将本地完整 /data 卷备份到独立 OSS 桶；仅供运维人员在服务器上执行。
set -euo pipefail
umask 077
usage() {
  echo "用法：$0 backup [名称] | verify 名称 | restore 名称 目标目录" >&2
  echo '需要 OSS_BUCKET、OSS_ENDPOINT（必须为 https://）、OSS_PREFIX；可用 OSSUTIL_BIN、OSSUTIL_CONFIG。' >&2
  exit 2
}
[[ $# -ge 1 && $# -le 3 ]] || usage
command -v docker >/dev/null || { echo '缺少工具：docker' >&2; exit 1; }
command -v tar >/dev/null || { echo '缺少工具：tar' >&2; exit 1; }
command -v sha256sum >/dev/null || { echo '缺少工具：sha256sum' >&2; exit 1; }
ossutil=${OSSUTIL_BIN:-ossutil}
command -v "$ossutil" >/dev/null || { echo "缺少工具：$ossutil" >&2; exit 1; }
bucket=${OSS_BUCKET:?请设置 OSS_BUCKET}
endpoint=${OSS_ENDPOINT:?请设置 OSS_ENDPOINT}
prefix=${OSS_PREFIX:-camp-gallery}
[[ "$endpoint" == https://* ]] || { echo 'OSS_ENDPOINT 必须使用 HTTPS' >&2; exit 1; }
[[ "$bucket" =~ ^[A-Za-z0-9][A-Za-z0-9-]{1,62}$ ]] || { echo 'OSS_BUCKET 格式无效' >&2; exit 1; }
[[ "$prefix" =~ ^[A-Za-z0-9][A-Za-z0-9._/-]*$ && "$prefix" != */ && "$prefix" != /* ]] || { echo 'OSS_PREFIX 格式无效' >&2; exit 1; }
script_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
cd -- "${DEPLOY_DIR:-$script_dir/..}"
[[ -f .env ]] || { echo '请在部署目录执行，缺少 .env' >&2; exit 1; }
compose=(docker compose --env-file .env)
config_args=()
if [[ -n "${OSSUTIL_CONFIG:-}" ]]; then
  [[ -f "$OSSUTIL_CONFIG" && ! -L "$OSSUTIL_CONFIG" ]] || { echo 'OSSUTIL_CONFIG 必须是普通配置文件' >&2; exit 1; }
  config_args=(-c "$OSSUTIL_CONFIG")
fi
remote="oss://$bucket/$prefix"
name=${2:-$(date -u +%Y%m%dT%H%M%SZ)-$$}
[[ "$name" =~ ^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$ ]] || { echo '备份名称格式无效' >&2; exit 1; }
archive_key="$remote/$name.tar.gz"
checksum_key="$archive_key.sha256"
oss() { "$ossutil" "${config_args[@]}" -e "$endpoint" "$@"; }
fetch_verified() {
  oss cp "$archive_key" "$tmp/$name.tar.gz"
  oss cp "$checksum_key" "$tmp/$name.tar.gz.sha256"
  read -r digest _ < "$tmp/$name.tar.gz.sha256"
  [[ "$digest" =~ ^[a-f0-9]{64}$ ]] || return 1
  (cd "$tmp" && printf '%s  %s.tar.gz\n' "$digest" "$name" | sha256sum -c -)
}
case "$1" in
verify)
  tmp=$(mktemp -d "${TMPDIR:-/tmp}/camp-oss-verify.XXXXXX")
  trap 'rm -rf -- "$tmp"' EXIT
  fetch_verified
  echo "远端备份校验通过：$name"
  ;;
backup)
  exec 9>.camp-update.lock
  flock -n 9 || { echo '正在更新或备份' >&2; exit 1; }
  cid=$("${compose[@]}" ps -q camp)
  [[ -n "$cid" && "$cid" != *$'\n'* ]] || { echo '需要正在运行的 camp 容器' >&2; exit 1; }
  tmp=$(mktemp -d "${TMPDIR:-/tmp}/camp-oss-backup.XXXXXX")
  trap 'rm -rf -- "$tmp"; [[ "${stopped:-0}" == 1 ]] && "${compose[@]}" start camp >/dev/null || :' EXIT
  mkdir -p "$tmp/data"
  stopped=1
  "${compose[@]}" stop camp >/dev/null
  docker cp -a "$cid:/data/." "$tmp/data/"
  [[ -f "$tmp/data/camp.sqlite3" ]] || { echo '数据卷缺少 camp.sqlite3' >&2; exit 1; }
  "${compose[@]}" start camp >/dev/null
  stopped=0
  tar -C "$tmp/data" -czf "$tmp/$name.tar.gz" .
  (cd "$tmp" && sha256sum "$name.tar.gz" > "$name.tar.gz.sha256")
  oss cp "$tmp/$name.tar.gz" "$archive_key"
  oss cp "$tmp/$name.tar.gz.sha256" "$checksum_key"
  oss stat "$archive_key" >/dev/null
  oss stat "$checksum_key" >/dev/null
  trap - EXIT
  rm -rf -- "$tmp"
  echo "备份完成：$name"
  ;;
restore)
  [[ $# -eq 3 ]] || usage
  destination=$3
  [[ "$destination" != / && "$destination" != '' ]] || { echo '恢复目标不能是根目录' >&2; exit 1; }
  [[ ! -e "$destination" && ! -L "$destination" ]] || { echo '恢复目标必须是新目录' >&2; exit 1; }
  tmp=$(mktemp -d "${TMPDIR:-/tmp}/camp-oss-restore.XXXXXX")
  trap 'rm -rf -- "$tmp"' EXIT
  fetch_verified
  mkdir -- "$destination"
  tar -C "$destination" -xzf "$tmp/$name.tar.gz"
  [[ -f "$destination/camp.sqlite3" ]] || { echo '恢复结果缺少 camp.sqlite3' >&2; exit 1; }
  echo "恢复完成：$destination"
  ;;
*) usage ;;
esac
