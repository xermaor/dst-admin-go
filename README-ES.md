# dst-admin-go
> Panel de administración web para dst-admin-go
>
> Vista previa https://carrot-hu23.github.io/dst-admin-go-preview/

[English](README-EN.md)/[中文](README.md)/[Español](README-ES.md)

**Ahora soporta plataformas Windows y Linux**

## Acerca de

DST Admin Go es un panel de administración web para servidores dedicados de "Don't Starve Together", escrito en Go. Características principales:

- 🚀 **Despliegue sencillo**: Un único binario ejecutable, sin configuración compleja
- 💾 **Bajo consumo de recursos**: Desarrollado en Go, huella de memoria mínima y alto rendimiento
- 🎨 **Interfaz moderna**: Interfaz web limpia e intuitiva
- ⚙️ **Repleto de funciones**:
  - Configuración visual de las salas y los parámetros del mundo
  - Gestión y configuración de mods en línea
  - Soporte para múltiples clústeres y múltiples mundos
  - Copias de seguridad de partidas y restauración de snapshots
  - Gestión de jugadores (lista blanca, lista negra, administradores)
  - Visualización de logs en tiempo real y consola del juego
  - Detección automática de actualizaciones del servidor del juego

## Vista previa

![首页效果](docs/image/dashboard.png)
![首页效果](docs/image/panel.png)
![首页效果](docs/image/toomanyitemplus.png)
![首页效果](docs/image/player.png)
![房间效果](docs/image/home.png)
![世界效果](docs/image/level.png)
![世界效果](docs/image/selectormod.png)
![模组效果](docs/image/mod1.png)
![模组效果](docs/image/mod3.png)
![模组效果](docs/image/mod2.png)
![日志效果](docs/image/playerlog.png)
![大厅效果](docs/image/lobby.png)



## Ejecución

**Edita config.yml**
```yaml
# Dirección de bind
bindAddress: ""
# Puerto
port: 8082
# Base de datos
database: dst-db
```

Ejecutar
```bash
go mod tidy
go run cmd/server/main.go
```

## Compilación

### Compilar para Linux

```bash
bash scripts/build_linux.sh
# Salida: dst-admin-go (binario Linux amd64)
```

### Compilar para Windows

```bash
bash scripts/build_window.sh
# Salida: dst-admin-go.exe (binario Windows amd64)
```

### Compilación cruzada de Windows a Linux

```cmd
# Abrir cmd
set GOARCH=amd64
set GOOS=linux
go build -o dst-admin-go cmd/server/main.go
```

## Contenedor (Docker)

Cada release publica una imagen multiplataforma en GHCR, lista para ejecutarse en cualquier host
con Docker o Podman (incluido Debian) sin necesidad de instalar Go ni Node:

```bash
docker pull ghcr.io/<owner>/dst-admin-go:latest
```

Consulta [`scripts/docker/README.md`](scripts/docker/README.md) para variables de entorno, volúmenes
recomendados y un ejemplo de `docker-compose.yml`.

## Desarrollo y compilación del frontend

El nuevo frontend está en `dst-manage-web/` y requiere Node 22 (>=22.12) con pnpm 10.34.10 activado mediante Corepack:

```bash
cd dst-manage-web
corepack enable
corepack prepare pnpm@10.34.10 --activate
pnpm install --frozen-lockfile
pnpm exec tsc -b
pnpm run lint
pnpm run test
pnpm run build
```

La salida de compilación queda en `dst-manage-web/dist/` y debe copiarse a `./dist` en la raíz del repositorio para el servicio de archivos estáticos de Go:

```bash
cd ..
rm -rf dist && cp -r dst-manage-web/dist dist
```

La documentación de la API está disponible en `/api/v2/openapi.json` (requiere iniciar sesión). Variables de entorno habituales: `DST_ADMIN_PORT`, `DST_ADMIN_DATA_DIR`, `DST_ADMIN_LUAJIT_RELEASE_DIR`, `DST_ADMIN_GITHUB_ACCESS`; las claves opcionales de `config.yml` como `luajitReleaseDir` y `githubAccess` pueden sobrescribirse con las variables correspondientes.

## Grupo de QQ
![QQ 群](docs/image/饥荒开服面板交流issue群聊二维码.png)
