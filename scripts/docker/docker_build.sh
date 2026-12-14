#!/bin/bash
set -euo pipefail

# 获取命令行参数
TAG=${1:?用法: $0 <version_tag>}
SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd -- "$SCRIPT_DIR/../.." && pwd)"
IMAGE="hujinbo23/dst-admin-go:$TAG"
BUILD_CONTEXT="$(mktemp -d)"
trap 'rm -rf "$BUILD_CONTEXT"' EXIT

# 优先从项目根目录取构建产物，也支持已放入 docker 目录的发布文件。
copy_input() {
    local name="$1" kind="$2" source=""
    if [[ "$kind" == dir ]]; then
        [[ -d "$PROJECT_ROOT/$name" ]] && source="$PROJECT_ROOT/$name"
        [[ -z "$source" && -d "$SCRIPT_DIR/$name" ]] && source="$SCRIPT_DIR/$name"
        [[ -n "$source" ]] || { echo "缺少构建目录: $name（请先生成或放入 $PROJECT_ROOT/$name）" >&2; return 1; }
        cp -a "$source" "$BUILD_CONTEXT/$name"
    else
        [[ -f "$PROJECT_ROOT/$name" ]] && source="$PROJECT_ROOT/$name"
        [[ -z "$source" && -f "$SCRIPT_DIR/$name" ]] && source="$SCRIPT_DIR/$name"
        [[ -n "$source" ]] || { echo "缺少构建文件: $name" >&2; return 1; }
        cp -a "$source" "$BUILD_CONTEXT/$name"
    fi
}

copy_input dst-admin-go file
copy_input config.yml file
copy_input static dir
copy_input dist dir
cp -a "$SCRIPT_DIR/Dockerfile" "$BUILD_CONTEXT/Dockerfile"
cp -a "$SCRIPT_DIR/docker-entrypoint.sh" "$BUILD_CONTEXT/docker-entrypoint.sh"
cp -a "$SCRIPT_DIR/docker_dst_config" "$BUILD_CONTEXT/docker_dst_config"

# 临时上下文包含二进制、配置、静态资源和前端 dist，避免依赖当前工作目录。
docker build -t "$IMAGE" "$BUILD_CONTEXT"

# 仅在构建成功后推送镜像。
docker push "$IMAGE"