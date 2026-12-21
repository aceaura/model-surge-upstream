#!/bin/sh
set -eu

# 仅在空配置卷首次启动时生成默认配置；后续升级和重建不覆盖管理员修改。
config_dir=/usr/local/etc/redis
config_file=$config_dir/redis.conf
if [ ! -s "$config_file" ]; then
  umask 077
  cat > "$config_file" <<'EOF'
# 仅通过 Compose 私网供 backend 使用，不发布宿主机端口。
bind 0.0.0.0
protected-mode no
dir /data
dbfilename dump.rdb
appendonly yes
appendfsync everysec
save 3600 1
save 300 100
save 60 10000
EOF
fi
# CONFIG REWRITE 还需要在配置目录创建临时文件，不能只给配置文件本身授权。
mkdir -p /var/log/redis
chown redis:redis "$config_dir" "$config_file" /data /var/log/redis

# 交回官方 entrypoint，沿用镜像的非 root 用户切换逻辑。
exec docker-entrypoint.sh redis-server "$config_file" --logfile /var/log/redis/redis.log
