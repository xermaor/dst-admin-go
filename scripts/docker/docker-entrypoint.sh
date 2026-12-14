#!/bin/bash

# 修正最大文件描述符数，部分docker版本给的默认值过高，会导致screen运行卡顿
ulimit -Sn 10000

# 获取传入的参数
steam_cmd_path='/app/steamcmd'
steam_dst_server='/app/dst-dedicated-server'
data_dir='/app/data'

# 确保持久化数据目录存在，并在其为空（例如首次挂载一个全新的空 volume）时
# 从镜像内置的默认值播种 dst_config 和管理员账户文件，这样这一步与
# /app/data 是否被挂载为 volume 无关，每次启动都会执行。
mkdir -p "$data_dir"
if [ ! -f "$data_dir/dst_config" ]; then
  cp /app/docker_dst_config.default "$data_dir/dst_config"
fi
if [ ! -f "$data_dir/password.txt" ]; then
  echo "username=admin" >> "$data_dir/password.txt"
  echo "password=123456" >> "$data_dir/password.txt"
  echo "displayName=admin" >> "$data_dir/password.txt"
  echo "photoURL=xxx" >> "$data_dir/password.txt"
fi
mkdir -p "$data_dir/backup"
mkdir -p "$data_dir/mod"
# 与 docker_dst_config 中的 persistent_storage_root=/app/data 和默认的
# cluster=Cluster_1 保持一致（游戏本体自己会在这之下再建一层 DoNotStarveTogether
# 目录），方便直接把已有存档挂载到这个固定路径上，而不需要在面板里修改
# cluster 名称。
mkdir -p "$data_dir/DoNotStarveTogether/Cluster_1"

# 游戏依赖安装不应阻塞管理面板启动。挂载空目录或网络较慢时，原逻辑会
# 一直停留在这里，导致容器虽然运行但 8082 没有监听。
install_game_dependencies() {
  cd "$steam_cmd_path"

  retry=1
  while [ ! -e "${steam_cmd_path}/steamcmd.sh" ]; do
    if [ $retry -gt 3 ]; then
      echo "Download steamcmd failed after three times"
      return 1
    fi
    echo "Not found steamcmd, start to installing steamcmd, try: ${retry}"
    wget http://media.steampowered.com/installer/steamcmd_linux.tar.gz -P "$steam_cmd_path" && \
      tar -zxvf "$steam_cmd_path/steamcmd_linux.tar.gz" -C "$steam_cmd_path"
    sleep 3
    ((retry++))
  done

  retry=1
  while [ ! -e "${steam_dst_server}/bin/dontstarve_dedicated_server_nullrenderer" ]; do
    if [ $retry -gt 3 ]; then
      echo "Download Dont Starve Together Sever failed after three times"
      return 1
    fi
    echo "Not found Dont Starve Together Sever, start to installing it, try: ${retry}"
    bash "$steam_cmd_path/steamcmd.sh" +force_install_dir "$steam_dst_server" +login anonymous +app_update 343050 validate +quit
    sleep 3
    ((retry++))
  done

  echo "SteamCMD installed at $steam_cmd_path"
  echo "SteamDST server installed at $steam_dst_server"
}

# 在后台补齐 SteamCMD/DST；面板本身立即监听 8082。
install_game_dependencies &
cd /app
exec ./dst-admin-go


exec ./dst-admin-go
