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

# 前端目录：优先使用 DST_ADMIN_WEB_DIR 指定的路径，否则使用项目里的
# dst-manage-web/，并兼容 CI 习惯的 web/ 目录。
WEB_DIR="${DST_ADMIN_WEB_DIR:-}"
if [[ -z "$WEB_DIR" ]]; then
    for candidate in "$PROJECT_ROOT/dst-manage-web" "$PROJECT_ROOT/web"; do
        if [[ -d "$candidate" ]]; then
            WEB_DIR="$candidate"
            break
        fi
    done
fi
if [[ -z "$WEB_DIR" || ! -d "$WEB_DIR" ]]; then
    echo "缺少前端目录: $PROJECT_ROOT/dst-manage-web（或 $PROJECT_ROOT/web）" >&2
    exit 1
fi
WEB_DIR="$(cd -- "$WEB_DIR" && pwd)"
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

# Windows 下 core.autocrlf=true 会把脚本和 Dockerfile 检出为 CRLF，
# 直接 COPY 进镜像后 entrypoint 的 shebang 会变成 /bin/bash\r 导致容器
# 启动失败（8082 不监听）。写入构建上下文时统一规范为 LF。
stage_text_file() {
    local src="$1" dest="$2"
    tr -d '\r' < "$src" > "$dest"
}

cd "$PROJECT_ROOT"
echo "编译 Linux/amd64 后端..."
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o "$BUILD_CONTEXT/dst-admin-go" ./cmd/server
stage_text_file "$PROJECT_ROOT/config.yml" "$BUILD_CONTEXT/config.yml"
if [[ ! -f "$WEB_DIR/dist/index.html" ]]; then
    echo "前端构建未生成入口文件: $WEB_DIR/dist/index.html" >&2
    exit 1
fi
cp -a "$WEB_DIR/dist" "$BUILD_CONTEXT/dist"
copy_dir static
stage_text_file "$SCRIPT_DIR/Dockerfile" "$BUILD_CONTEXT/Dockerfile"
stage_text_file "$SCRIPT_DIR/docker-entrypoint.sh" "$BUILD_CONTEXT/docker-entrypoint.sh"
chmod 755 "$BUILD_CONTEXT/docker-entrypoint.sh"
stage_text_file "$SCRIPT_DIR/docker_dst_config" "$BUILD_CONTEXT/docker_dst_config"

echo "构建镜像 $IMAGE..."
docker build \
    --build-arg "BAKE_GAME_SERVER=${BAKE_GAME_SERVER:-false}" \
    -t "$IMAGE" "$BUILD_CONTEXT"

echo "镜像已生成: $IMAGE"
