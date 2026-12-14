#!/usr/bin/env bash
set -euo pipefail

TAG=${1:?用法: $0 <version_tag>}
SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd -- "$SCRIPT_DIR/../.." && pwd)"
IMAGE="dst-admin-go:$TAG"
BUILD_CONTEXT="$(mktemp -d)"
trap 'rm -rf "$BUILD_CONTEXT"' EXIT

for command in go pnpm docker; do
    command -v "$command" >/dev/null || { echo "未找到命令: $command" >&2; exit 1; }
done

# 前端必须预先放在项目根目录 web/，脚本只负责构建本地代码。
if [[ ! -d "$PROJECT_ROOT/web" ]]; then
    echo "缺少前端目录: $PROJECT_ROOT/web" >&2
    exit 1
fi
WEB_DIR="$PROJECT_ROOT/web"
echo "使用本地前端目录 $WEB_DIR"

echo "更新并构建前端依赖..."
(cd "$WEB_DIR" && pnpm update && pnpm install --frozen-lockfile && pnpm run build)

copy_dir() {
    local name="$1" source=""
    if [[ -d "$PROJECT_ROOT/$name" ]]; then
        source="$PROJECT_ROOT/$name"
    elif [[ -d "$SCRIPT_DIR/$name" ]]; then
        source="$SCRIPT_DIR/$name"
    else
        echo "缺少构建目录: $name（请放在项目根目录或 $SCRIPT_DIR）" >&2
        return 1
    fi
    cp -a "$source" "$BUILD_CONTEXT/$name"
}

cd "$PROJECT_ROOT"
echo "编译 Linux/amd64 后端..."
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o "$BUILD_CONTEXT/dst-admin-go" ./cmd/server
cp -a "$PROJECT_ROOT/config.yml" "$BUILD_CONTEXT/config.yml"
if [[ ! -d "$WEB_DIR/dist" ]]; then
    echo "前端构建未生成目录: $WEB_DIR/dist" >&2
    exit 1
fi
cp -a "$WEB_DIR/dist" "$BUILD_CONTEXT/dist"
copy_dir static
cp -a "$SCRIPT_DIR/Dockerfile" "$BUILD_CONTEXT/Dockerfile"
cp -a "$SCRIPT_DIR/docker-entrypoint.sh" "$BUILD_CONTEXT/docker-entrypoint.sh"
cp -a "$SCRIPT_DIR/docker_dst_config" "$BUILD_CONTEXT/docker_dst_config"
 
echo "构建镜像 $IMAGE..."
docker build \
    --build-arg "BAKE_GAME_SERVER=${BAKE_GAME_SERVER:-false}" \
    -t "$IMAGE" "$BUILD_CONTEXT"

echo "镜像已生成: $IMAGE"
