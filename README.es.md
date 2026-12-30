[English](README.md) · [简体中文](README.zh-CN.md) · **Español** · [Русский](README.ru.md) · [Português (Brasil)](README.pt-BR.md) · [日本語](README.ja.md) · [Deutsch](README.de.md) · [Français](README.fr.md)

# RTSPtoWeb

[![Go 1.26.10](https://img.shields.io/badge/Go-1.26.10-00ADD8?logo=go&logoColor=white)](go.mod) [![GitHub release](https://img.shields.io/github/v/release/deepch/RTSPtoWeb)](https://github.com/deepch/RTSPtoWeb/releases)

Ve tus cámaras IP en el navegador. Un único ejecutable de Go incluye la interfaz y distribuye las pistas originales por WebRTC, MSE, HLS o LL-HLS.

<p align="center">
  <img src="doc/img/desktop-live.jpg" alt="Seis cámaras en directo" width="74%">
  &nbsp;
  <img src="doc/img/mobile-player.jpg" alt="WebRTC en el móvil" width="22%">
</p>

> Código y capturas · [master @ 45b03f8](https://github.com/deepch/RTSPtoWeb/tree/45b03f85154e9d9e2d1efced25b54a05995c3112) · [Código de la versión v3.1.2](https://github.com/deepch/RTSPtoWeb/releases/tag/v3.1.2)

- **Live** — Selecciona una celda y elige otra cámara en la lista. Las demás siguen reproduciéndose. Puedes cambiar el canal o protocolo de esa celda.
- **Multiview** — Mueve las celdas, ajusta su tamaño, guarda vistas con nombre en este navegador y amplía una cámara a pantalla completa.

| [Guía](doc/guide.md) | [Arquitectura](doc/architecture.md) | [API](doc/api.md) |
|---|---|---|
| Docker · ICE · [master](doc/guide.md#migration-from-master) | RTSP → Go → Web | HTTP · WebSocket |

## Inicio rápido

[Los reproductores](docs/recovery.md) se reconectan automáticamente. Automatic quality permite cambiar de flujo por cámara.

Usa Go 1.26.10 o posterior. Ejecuta el ejemplo desde esta copia del repositorio con un archivo local nuevo. Arranca sin cámara.

```bash
(
set -e
mkdir -m 700 ../camera-config
cat > ../camera-config/config.json <<'JSON'
{"server":{"http_port":"127.0.0.1:8083","http_demo":true,"ice_servers":[]},"streams":{}}
JSON
go run ./cmd/rtsptoweb --check --config ../camera-config/config.json &&
go run ./cmd/rtsptoweb --config ../camera-config/config.json
)
```

[Flujo de prueba local](doc/guide.md#first-run-without-a-camera) · `rtsp://127.0.0.1:19554/demo`

<http://127.0.0.1:8083/> — Abre **Add camera**, introduce la URL RTSP y guarda. Empieza con H.264. Limita este ejemplo sin autenticación a la interfaz de bucle local.

Compila la imagen Docker localmente. En Linux, la red del anfitrión mantiene el enlace local del ejemplo. Monta un directorio de configuración con permiso de escritura para guardar los cambios.

```bash
docker build -t rtsptoweb:local .
docker run --rm --network host --user "$(id -u):$(id -g)" \
  -v "$PWD/../camera-config:/config" rtsptoweb:local
```

### [Docker Compose](compose.yaml)

Detén primero el servidor anterior. Compose publica HTTP en 127.0.0.1:8083 y utiliza volúmenes con nombre independientes. Para WebRTC comprueba también la conectividad ICE.

```bash
docker compose up --build -d
```

<http://127.0.0.1:8083/> · `docker compose down`

## Funcionamiento

[El panel](docs/dashboard.md) muestra estadísticas sin activar cámaras inactivas.

Cada canal activo comparte una conexión de origen entre varios espectadores. Con `on_demand`, el primero inicia la conexión. De lo contrario el servidor la mantiene abierta.

```mermaid
flowchart LR
  A["RTSP / RTMP"] --> B["RTSPtoWeb"]
  B --> C["WebRTC / MSE"]
  B --> D["HLS / LL-HLS"]
```

## Configuración

[El control PTZ](docs/ptz.md) requiere credenciales de administración y una cámara ONVIF.

Sustituye la dirección por la de tu cámara. Una lista ICE vacía desactiva STUN y TURN externos. Para el acceso remoto configura autenticación, HTTPS y candidatos ICE accesibles.

```json
{
  "server": {
    "http_demo": true,
    "http_port": "127.0.0.1:8083",
    "ice_servers": []
  },
  "streams": {
    "gate": {
      "name": "Gate",
      "channels": {
        "0": {"url": "rtsp://127.0.0.1:19554/demo", "on_demand": true}
      }
    }
  }
}
```

[WebRTC · ICE · TURN](doc/server-settings.md) · [RTSP · RTMP · ONVIF](doc/guide.md#sources)

## API

[La reproducción WHEP](docs/whep.md) usa SDP y una URL de sesión.

Lista las cámaras e integra el reproductor MSE. Los ejemplos usan el flujo `gate` y el canal `0`.

```bash
curl -fsS http://127.0.0.1:8083/streams
```

```html
<iframe title="Gate" src="http://127.0.0.1:8083/ui/player/mse/gate/0?embed=1"
        width="640" height="360" allow="autoplay; fullscreen"></iframe>
```

## Galería

![Vista destacada](doc/img/desktop-focus.jpg)

*Vista destacada · Multiview*

<p align="center">
  <img src="doc/img/desktop-player.jpg" alt="Reproductor individual" width="74%">
  &nbsp;
  <img src="doc/img/mobile-live.jpg" alt="Cuadrícula móvil" width="22%">
</p>

| Catálogo de cámaras | Ajustes del servidor |
|---|---|
| ![Catálogo de cámaras](doc/img/desktop-cameras.jpg) | ![Ajustes del servidor](doc/img/desktop-settings.jpg) |

## Limitaciones

Sin transcodificación ni salida RTSP. La reproducción depende de los códecs del navegador. HLS almacena más vídeo en búfer que WebRTC. Un intervalo menor entre fotogramas clave acelera el inicio.

[Solución de problemas](doc/guide.md#troubleshooting) · Si se bloquea la reproducción, revisa el códec de origen, los fotogramas clave y los candidatos ICE.

## Desarrollo

```bash
CGO_ENABLED=0 go build -o rtsptoweb ./cmd/rtsptoweb
make check CONFIG=../camera-config/config.json
bin/rtsptoweb --version
go vet ./...
go test -race ./...
```

[RTSPtoWebRTC](https://github.com/deepch/RTSPtoWebRTC) · [vdk](https://github.com/deepch/vdk) · [onvif](https://github.com/deepch/onvif)

## Licencia

[MIT](LICENSE.md) · [Andrey Semochkin](https://github.com/deepch) · [Dmitriy Vladykin](https://github.com/vdalex25) · [GitHub](https://github.com/deepch/RTSPtoWeb/graphs/contributors)
