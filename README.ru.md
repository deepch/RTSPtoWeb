[English](README.md) · [简体中文](README.zh-CN.md) · [Español](README.es.md) · **Русский** · [Português (Brasil)](README.pt-BR.md) · [日本語](README.ja.md) · [Deutsch](README.de.md) · [Français](README.fr.md)

# RTSPtoWeb

[![Go 1.26.10](https://img.shields.io/badge/Go-1.26.10-00ADD8?logo=go&logoColor=white)](go.mod) [![GitHub release](https://img.shields.io/github/v/release/deepch/RTSPtoWeb)](https://github.com/deepch/RTSPtoWeb/releases)

Смотрите IP-камеры в браузере. В один исполняемый файл на Go встроен веб-интерфейс и сервер, который передаёт исходные дорожки через WebRTC, MSE, HLS или LL-HLS.

<p align="center">
  <img src="doc/img/desktop-live.jpg" alt="Шесть камер в прямом эфире" width="74%">
  &nbsp;
  <img src="doc/img/mobile-player.jpg" alt="WebRTC на телефоне" width="22%">
</p>

> Исходный код и снимки экрана · [master @ 45b03f8](https://github.com/deepch/RTSPtoWeb/tree/45b03f85154e9d9e2d1efced25b54a05995c3112) · [Исходники релиза v3.1.2](https://github.com/deepch/RTSPtoWeb/releases/tag/v3.1.2)

- **Live** — Выберите плитку и нажмите на другую камеру в списке. Остальные продолжат играть. Канал и протокол тоже меняются только в выбранной плитке.
- **Multiview** — Перемещайте плитки, меняйте их размер, сохраняйте раскладки под именем в этом браузере и открывайте одну камеру на весь экран.

| [Руководство](doc/guide.md) | [Архитектура](doc/architecture.md) | [API](doc/api.md) |
|---|---|---|
| Docker · ICE · [master](doc/guide.md#migration-from-master) | RTSP → Go → Web | HTTP · WebSocket |

## Быстрый старт

[Плееры](docs/recovery.md) переподключаются автоматически. В Automatic quality можно включить выбор основного и дополнительного потока для каждой камеры.

Нужен Go 1.26.10 или новее. Выполните команды в каталоге этой версии с новым локальным файлом. Для первого запуска камера не нужна.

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

[Локальный тестовый поток](doc/guide.md#first-run-without-a-camera) · `rtsp://127.0.0.1:19554/demo`

<http://127.0.0.1:8083/> — Откройте **Add camera**, вставьте RTSP-адрес и сохраните. Начните с H.264. В примере нет авторизации, оставьте его на петлевом интерфейсе.

Соберите образ Docker локально. В Linux сеть хоста сохраняет привязку к локальному адресу из примера. Для сохранения изменений подключите каталог конфигурации с правом записи.

```bash
docker build -t rtsptoweb:local .
docker run --rm --network host --user "$(id -u):$(id -g)" \
  -v "$PWD/../camera-config:/config" rtsptoweb:local
```

### [Docker Compose](compose.yaml)

Сначала остановите предыдущий сервер. Compose публикует HTTP на 127.0.0.1:8083 и использует отдельные именованные тома. Для WebRTC проверьте также доступность ICE.

```bash
docker compose up --build -d
```

<http://127.0.0.1:8083/> · `docker compose down`

## Как это работает

[Панель статистики](docs/dashboard.md) показывает показатели камер без запуска неактивных источников.

Для каждого активного канала сервер открывает одно соединение с источником на всех зрителей. С `on_demand` его запускает первый зритель, иначе сервер поддерживает соединение постоянно.

```mermaid
flowchart LR
  A["RTSP / RTMP"] --> B["RTSPtoWeb"]
  B --> C["WebRTC / MSE"]
  B --> D["HLS / LL-HLS"]
```

## Конфигурация

[Управление PTZ](docs/ptz.md) требует учётных данных администратора и камеры ONVIF.

Замените адрес в примере на адрес камеры. Пустой список ICE отключает внешние STUN и TURN. Для удалённого просмотра настройте авторизацию, HTTPS и доступные адреса ICE.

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

[Воспроизведение WHEP](docs/whep.md) использует SDP и URL сессии.

Получите список камер и вставьте плеер MSE на страницу. В примерах используются поток `gate` и канал `0`.

```bash
curl -fsS http://127.0.0.1:8083/streams
```

```html
<iframe title="Gate" src="http://127.0.0.1:8083/ui/player/mse/gate/0?embed=1"
        width="640" height="360" allow="autoplay; fullscreen"></iframe>
```

## Галерея

![Раскладка с крупным кадром](doc/img/desktop-focus.jpg)

*Раскладка с крупным кадром · Multiview*

<p align="center">
  <img src="doc/img/desktop-player.jpg" alt="Отдельный плеер" width="74%">
  &nbsp;
  <img src="doc/img/mobile-live.jpg" alt="Сетка на телефоне" width="22%">
</p>

| Каталог камер | Настройки сервера |
|---|---|
| ![Каталог камер](doc/img/desktop-cameras.jpg) | ![Настройки сервера](doc/img/desktop-settings.jpg) |

## Ограничения

Перекодирования и выхода RTSP нет. Воспроизведение зависит от кодеков браузера. HLS буферизует больше видео, чем WebRTC. Сократите интервал между ключевыми кадрами для быстрого старта.

[Диагностика](doc/guide.md#troubleshooting) · Если видео зависает, проверьте кодек источника, ключевые кадры и адреса ICE.

## Разработка

```bash
CGO_ENABLED=0 go build -o rtsptoweb ./cmd/rtsptoweb
make check CONFIG=../camera-config/config.json
bin/rtsptoweb --version
go vet ./...
go test -race ./...
```

[RTSPtoWebRTC](https://github.com/deepch/RTSPtoWebRTC) · [vdk](https://github.com/deepch/vdk) · [onvif](https://github.com/deepch/onvif)

## Лицензия

[MIT](LICENSE.md) · [Andrey Semochkin](https://github.com/deepch) · [Dmitriy Vladykin](https://github.com/vdalex25) · [GitHub](https://github.com/deepch/RTSPtoWeb/graphs/contributors)
