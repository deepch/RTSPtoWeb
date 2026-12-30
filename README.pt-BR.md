[English](README.md) · [简体中文](README.zh-CN.md) · [Español](README.es.md) · [Русский](README.ru.md) · **Português (Brasil)** · [日本語](README.ja.md) · [Deutsch](README.de.md) · [Français](README.fr.md)

# RTSPtoWeb

[![Go 1.26.10](https://img.shields.io/badge/Go-1.26.10-00ADD8?logo=go&logoColor=white)](go.mod) [![GitHub release](https://img.shields.io/github/v/release/deepch/RTSPtoWeb)](https://github.com/deepch/RTSPtoWeb/releases)

Veja câmeras IP no navegador. Um único executável em Go inclui a interface e distribui as faixas originais por WebRTC, MSE, HLS ou LL-HLS.

<p align="center">
  <img src="doc/img/desktop-live.jpg" alt="Seis câmeras ao vivo" width="74%">
  &nbsp;
  <img src="doc/img/mobile-player.jpg" alt="WebRTC no celular" width="22%">
</p>

> Código e capturas de tela · [master @ 45b03f8](https://github.com/deepch/RTSPtoWeb/tree/45b03f85154e9d9e2d1efced25b54a05995c3112) · [Código da versão v3.1.2](https://github.com/deepch/RTSPtoWeb/releases/tag/v3.1.2)

- **Live** — Selecione um quadro e escolha outra câmera na lista. Os demais continuam tocando. Você pode trocar o canal ou o protocolo só desse quadro.
- **Multiview** — Mova e redimensione os quadros, salve visualizações com nome neste navegador e abra uma câmera em tela cheia.

| [Guia](doc/guide.md) | [Arquitetura](doc/architecture.md) | [API](doc/api.md) |
|---|---|---|
| Docker · ICE · [master](doc/guide.md#migration-from-master) | RTSP → Go → Web | HTTP · WebSocket |

## Início rápido

[Os players](docs/recovery.md) reconectam automaticamente. Automatic quality ativa a troca de fluxo por câmera.

Use Go 1.26.10 ou superior. Execute na pasta desta versão com um arquivo local novo. O exemplo inicia sem câmeras.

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

[Fluxo de teste local](doc/guide.md#first-run-without-a-camera) · `rtsp://127.0.0.1:19554/demo`

<http://127.0.0.1:8083/> — Abra **Add camera**, informe a URL RTSP e salve. Comece com H.264. Mantenha este exemplo sem autenticação restrito à interface de loopback.

Crie a imagem Docker localmente. No Linux, a rede do host preserva o vínculo com o endereço local do exemplo. Monte um diretório de configuração gravável para salvar alterações.

```bash
docker build -t rtsptoweb:local .
docker run --rm --network host --user "$(id -u):$(id -g)" \
  -v "$PWD/../camera-config:/config" rtsptoweb:local
```

### [Docker Compose](compose.yaml)

Pare o servidor anterior primeiro. O Compose publica HTTP em 127.0.0.1:8083 e usa volumes nomeados separados. Para WebRTC, verifique também a conectividade ICE.

```bash
docker compose up --build -d
```

<http://127.0.0.1:8083/> · `docker compose down`

## Como funciona

[O painel](docs/dashboard.md) mostra estatísticas sem ativar câmeras ociosas.

Cada canal ativo compartilha uma conexão de origem entre os espectadores. Com `on_demand`, o primeiro espectador inicia a conexão. Caso contrário, o servidor a mantém aberta.

```mermaid
flowchart LR
  A["RTSP / RTMP"] --> B["RTSPtoWeb"]
  B --> C["WebRTC / MSE"]
  B --> D["HLS / LL-HLS"]
```

## Configuração

[O controle PTZ](docs/ptz.md) requer credenciais de administração e uma câmera ONVIF.

Substitua o endereço pelo da sua câmera. Uma lista ICE vazia desativa STUN e TURN externos. Para acessar remotamente, configure autenticação, HTTPS e candidatos ICE acessíveis.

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

[A reprodução WHEP](docs/whep.md) usa SDP e uma URL de sessão.

Liste as câmeras e incorpore o reprodutor MSE. Os exemplos usam o fluxo `gate` e o canal `0`.

```bash
curl -fsS http://127.0.0.1:8083/streams
```

```html
<iframe title="Gate" src="http://127.0.0.1:8083/ui/player/mse/gate/0?embed=1"
        width="640" height="360" allow="autoplay; fullscreen"></iframe>
```

## Galeria

![Layout em destaque](doc/img/desktop-focus.jpg)

*Layout em destaque · Multiview*

<p align="center">
  <img src="doc/img/desktop-player.jpg" alt="Reprodutor individual" width="74%">
  &nbsp;
  <img src="doc/img/mobile-live.jpg" alt="Grade no celular" width="22%">
</p>

| Catálogo de câmeras | Configurações do servidor |
|---|---|
| ![Catálogo de câmeras](doc/img/desktop-cameras.jpg) | ![Configurações do servidor](doc/img/desktop-settings.jpg) |

## Limitações

Sem transcodificação ou saída RTSP. A reprodução depende dos codecs do navegador. HLS acumula mais vídeo em buffer que WebRTC. Intervalos menores entre quadros-chave aceleram o início.

[Solução de problemas](doc/guide.md#troubleshooting) · Se a reprodução travar, verifique o codec de origem, os quadros-chave e os candidatos ICE.

## Desenvolvimento

```bash
CGO_ENABLED=0 go build -o rtsptoweb ./cmd/rtsptoweb
make check CONFIG=../camera-config/config.json
bin/rtsptoweb --version
go vet ./...
go test -race ./...
```

[RTSPtoWebRTC](https://github.com/deepch/RTSPtoWebRTC) · [vdk](https://github.com/deepch/vdk) · [onvif](https://github.com/deepch/onvif)

## Licença

[MIT](LICENSE.md) · [Andrey Semochkin](https://github.com/deepch) · [Dmitriy Vladykin](https://github.com/vdalex25) · [GitHub](https://github.com/deepch/RTSPtoWeb/graphs/contributors)
