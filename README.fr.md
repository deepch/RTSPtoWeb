[English](README.md) · [简体中文](README.zh-CN.md) · [Español](README.es.md) · [Русский](README.ru.md) · [Português (Brasil)](README.pt-BR.md) · [日本語](README.ja.md) · [Deutsch](README.de.md) · **Français**

# RTSPtoWeb

[![Go 1.26.10](https://img.shields.io/badge/Go-1.26.10-00ADD8?logo=go&logoColor=white)](go.mod) [![GitHub release](https://img.shields.io/github/v/release/deepch/RTSPtoWeb)](https://github.com/deepch/RTSPtoWeb/releases)

Regardez vos caméras IP dans un navigateur. Un seul binaire Go sert l’interface et transmet les pistes d’origine via WebRTC, MSE, HLS ou LL-HLS.

<p align="center">
  <img src="doc/img/desktop-live.jpg" alt="Mosaïque en direct" width="74%">
  &nbsp;
  <img src="doc/img/mobile-player.jpg" alt="WebRTC sur téléphone" width="22%">
</p>

> Code source et captures · [master @ 45b03f8](https://github.com/deepch/RTSPtoWeb/tree/45b03f85154e9d9e2d1efced25b54a05995c3112) · [Source de la version v3.1.2](https://github.com/deepch/RTSPtoWeb/releases/tag/v3.1.2)

- **Live** — Sélectionnez une vignette, puis une autre caméra dans la liste. Les autres flux continuent. Vous pouvez changer le canal ou le protocole de cette seule vignette.
- **Multiview** — Déplacez et redimensionnez les vignettes, enregistrez vos dispositions dans le navigateur ou affichez une caméra en plein écran.

| [Guide](doc/guide.md) | [Architecture](doc/architecture.md) | [API](doc/api.md) |
|---|---|---|
| Docker · ICE · [master](doc/guide.md#migration-from-master) | RTSP → Go → Web | HTTP · WebSocket |

## Démarrage rapide

Les [lecteurs](docs/recovery.md) se reconnectent automatiquement. Activez le basculement entre les flux principal et secondaire par caméra dans Automatic quality.

Utilisez Go 1.26.10 ou une version ultérieure. Exécutez ces commandes depuis le dépôt avec un nouveau fichier local. L’exemple démarre sans caméra.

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

[Flux de test local](doc/guide.md#first-run-without-a-camera) · `rtsp://127.0.0.1:19554/demo`

<http://127.0.0.1:8083/> — Ouvrez **Add camera**, saisissez votre URL RTSP et enregistrez. Commencez par H.264. Gardez cet exemple sans authentification sur l’interface de bouclage.

Construisez l’image Docker localement. Sous Linux, le réseau hôte conserve l’adresse locale de l’exemple. Montez un répertoire de configuration accessible en écriture pour conserver vos modifications.

```bash
docker build -t rtsptoweb:local .
docker run --rm --network host --user "$(id -u):$(id -g)" \
  -v "$PWD/../camera-config:/config" rtsptoweb:local
```

### [Docker Compose](compose.yaml)

Arrêtez d’abord le serveur précédent. Compose publie HTTP sur 127.0.0.1:8083 et utilise des volumes nommés distincts. Pour WebRTC, vérifiez aussi la connectivité ICE.

```bash
docker compose up --build -d
```

<http://127.0.0.1:8083/> · `docker compose down`

## Fonctionnement

Le [tableau de bord](docs/dashboard.md) affiche les statistiques sans réveiller les sources inactives.

Chaque canal actif partage une connexion entre plusieurs lecteurs. Avec `on_demand`, le premier spectateur déclenche la connexion. Sinon, le serveur la maintient ouverte.

```mermaid
flowchart LR
  A["RTSP / RTMP"] --> B["RTSPtoWeb"]
  B --> C["WebRTC / MSE"]
  B --> D["HLS / LL-HLS"]
```

## Configuration

Les [commandes PTZ](docs/ptz.md) exigent des identifiants de gestion et une caméra ONVIF.

Remplacez l’adresse par celle de votre caméra. Une liste ICE vide désactive les serveurs STUN et TURN externes. Pour un accès distant, configurez l’authentification, HTTPS et des candidats ICE joignables.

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

La [lecture WHEP](docs/whep.md) utilise le SDP brut et une URL de session.

Listez les caméras et intégrez le lecteur MSE. Ces exemples utilisent le flux `gate` et le canal `0`.

```bash
curl -fsS http://127.0.0.1:8083/streams
```

```html
<iframe title="Gate" src="http://127.0.0.1:8083/ui/player/mse/gate/0?embed=1"
        width="640" height="360" allow="autoplay; fullscreen"></iframe>
```

## Galerie

![Disposition avec vue principale](doc/img/desktop-focus.jpg)

*Vue principale · Multiview*

<p align="center">
  <img src="doc/img/desktop-player.jpg" alt="Lecteur individuel" width="74%">
  &nbsp;
  <img src="doc/img/mobile-live.jpg" alt="Mosaïque sur téléphone" width="22%">
</p>

| Catalogue de caméras | Paramètres du serveur |
|---|---|
| ![Catalogue de caméras](doc/img/desktop-cameras.jpg) | ![Paramètres du serveur](doc/img/desktop-settings.jpg) |

## Limites

Aucun transcodage ni sortie RTSP. La lecture dépend des codecs du navigateur. HLS met davantage de vidéo en mémoire tampon que WebRTC. Raccourcissez l’intervalle entre les images clés pour accélérer le démarrage.

[Dépannage](doc/guide.md#troubleshooting) · Si la lecture se bloque, vérifiez le codec source, les images clés et les candidats ICE.

## Développement

```bash
CGO_ENABLED=0 go build -o rtsptoweb ./cmd/rtsptoweb
make check CONFIG=../camera-config/config.json
bin/rtsptoweb --version
go vet ./...
go test -race ./...
```

[RTSPtoWebRTC](https://github.com/deepch/RTSPtoWebRTC) · [vdk](https://github.com/deepch/vdk) · [onvif](https://github.com/deepch/onvif)

## Licence

[MIT](LICENSE.md) · [Andrey Semochkin](https://github.com/deepch) · [Dmitriy Vladykin](https://github.com/vdalex25) · [GitHub](https://github.com/deepch/RTSPtoWeb/graphs/contributors)
