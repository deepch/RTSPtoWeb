[English](README.md) · [简体中文](README.zh-CN.md) · [Español](README.es.md) · [Русский](README.ru.md) · [Português (Brasil)](README.pt-BR.md) · [日本語](README.ja.md) · **Deutsch**

# RTSPtoWeb

IP-Kameras im Browser ansehen. Eine einzige Go-Binärdatei enthält die Oberfläche und verteilt die Originalspuren über WebRTC, MSE, HLS oder LL-HLS.

<p align="center">
  <img src="doc/img/desktop-live.jpg" alt="Sechs Livebilder" width="74%">
  &nbsp;
  <img src="doc/img/mobile-player.jpg" alt="WebRTC auf dem Smartphone" width="22%">
</p>

> Vorschau der Überarbeitung in [#645](https://github.com/deepch/RTSPtoWeb/pull/645). Die Bilder stammen aus einem gemeinsamen Build. ONVIF braucht [#638](https://github.com/deepch/RTSPtoWeb/pull/638), die RTMP-Ausgabe braucht [#639](https://github.com/deepch/RTSPtoWeb/pull/639). Veröffentlichte Images können abweichen.

- **Live** — Wähle eine Kachel und dann eine andere Kamera aus der Liste. Die übrigen Bilder laufen weiter. Kanal und Protokoll lassen sich pro Kachel wechseln.
- **Multiview** — Verschiebe die Kacheln, passe ihre Größe an, speichere benannte Ansichten in diesem Browser und öffne einzelne Kameras im Vollbild.

| [Anleitung](doc/guide.md) | [Architektur](doc/architecture.md) | [API](doc/api.md) |
|---|---|---|
| Docker · ICE · [master](doc/guide.md#migration-from-master) | RTSP → Go → Web | HTTP · WebSocket |

## Schnellstart

[Player](docs/recovery.md) verbinden sich automatisch erneut. Automatic quality aktiviert den Streamwechsel pro Kamera.

Verwende Go ab 1.26.10. Führe die Befehle im Verzeichnis dieser Version mit einer neuen lokalen Datei aus. Das Beispiel startet ohne Kamera.

```bash
mkdir -m 700 ../camera-config &&
cat > ../camera-config/config.json <<'JSON'
{"server":{"http_port":"127.0.0.1:8083","http_demo":true,"ice_servers":[]},"streams":{}}
JSON
go run ./cmd/rtsptoweb -config ../camera-config/config.json
```

<http://127.0.0.1:8083/> — Öffne **Add camera**, gib die RTSP-Adresse ein und speichere sie. Beginne mit H.264. Beschränke dieses Beispiel ohne Anmeldung auf die Loopback-Schnittstelle.

Erstelle das Docker-Image lokal. Unter Linux bleibt mit dem Hostnetz die Loopback-Bindung des Beispiels erhalten. Binde ein beschreibbares Konfigurationsverzeichnis ein, um Änderungen zu speichern.

```bash
docker build -t rtsptoweb:local .
docker run --rm --network host --user "$(id -u):$(id -g)" \
  -v "$PWD/../camera-config:/config" rtsptoweb:local
```

## Funktionsweise

[Das Dashboard](docs/dashboard.md) zeigt Kamerastatistiken, ohne inaktive Quellen zu starten.

Pro aktivem Kanal teilen sich die Zuschauer eine Verbindung zur Quelle. Mit `on_demand` startet der erste Zuschauer die Verbindung. Sonst hält der Server sie offen.

```mermaid
flowchart LR
  A["RTSP / RTMP"] --> B["RTSPtoWeb"]
  B --> C["WebRTC / MSE"]
  B --> D["HLS / LL-HLS"]
```

## Konfiguration

[PTZ-Steuerung](docs/ptz.md) erfordert Administratorzugang und eine ONVIF-Kamera.

Ersetze die Beispieladresse durch die deiner Kamera. Eine leere ICE-Liste deaktiviert externe STUN- und TURN-Server. Richte für Fernzugriff Authentifizierung, HTTPS und erreichbare ICE-Kandidaten ein.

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
        "0": {"url": "rtsp://192.0.2.10/live", "on_demand": true}
      }
    }
  }
}
```

[WebRTC · ICE · TURN](doc/server-settings.md) · [RTSP · RTMP · ONVIF](doc/guide.md#sources)

## API

[WHEP-Wiedergabe](docs/whep.md) verwendet SDP und eine Sitzungs-URL.

Liste die Kameras auf und bette den MSE-Player ein. Die Beispiele verwenden die Stream-ID `gate` und Kanal `0`.

```bash
curl -fsS http://127.0.0.1:8083/streams
```

```html
<iframe title="Gate" src="http://127.0.0.1:8083/ui/player/mse/gate/0?embed=1"
        width="640" height="360" allow="autoplay; fullscreen"></iframe>
```

## Galerie

![Fokusansicht](doc/img/desktop-focus.jpg)

*Fokusansicht · Multiview*

<p align="center">
  <img src="doc/img/desktop-player.jpg" alt="Einzelansicht" width="74%">
  &nbsp;
  <img src="doc/img/mobile-live.jpg" alt="Raster auf dem Smartphone" width="22%">
</p>

| Kameraliste | Servereinstellungen |
|---|---|
| ![Kameraliste](doc/img/desktop-cameras.jpg) | ![Servereinstellungen](doc/img/desktop-settings.jpg) |

## Einschränkungen

Keine Transkodierung oder RTSP-Ausgabe. Die Wiedergabe hängt von den Browser-Codecs ab. HLS puffert mehr Video als WebRTC. Kürzere Schlüsselbildintervalle verkürzen die Startzeit.

## Entwicklung

```bash
CGO_ENABLED=0 go build -o rtsptoweb ./cmd/rtsptoweb
make check CONFIG=../camera-config/config.json
bin/rtsptoweb --version
go vet ./...
go test -race ./...
```

## Lizenz

[MIT](LICENSE.md) · [Andrey Semochkin](https://github.com/deepch) · [Dmitriy Vladykin](https://github.com/vdalex25) · [GitHub](https://github.com/deepch/RTSPtoWeb/graphs/contributors)
