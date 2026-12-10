# Caddy DNS provider for Febas

Dieses Caddy-Modul löst ACME-DNS-01-Challenges über die
[Febas DNS-API](https://www.febas.de/doku/api/). Es unterstützt ausschließlich
TXT-Einträge. Caddy übernimmt die Propagationsprüfung und das Cleanup.

## Voraussetzungen

- Die Domain muss die Febas-Nameserver verwenden.
- Febas-Kunden-ID und **API-Token** (nicht Bestell-Token).
- Febas erlaubt höchstens 60 `add`- und `delete`-Aufrufe pro Stunde.
  Das Modul wiederholt fehlgeschlagene Anfragen nicht automatisch; auch andere
  Anwendungen mit demselben Konto können das Limit verbrauchen.

## Docker

Das Image wird bei Änderungen an `main` und bei Tags mit Präfix `v` nach
`ghcr.io/masterzydra/caddy-febas-dns-module` veröffentlicht. `latest` folgt
`main`; Versionstags werden als Image-Tags übernommen. Pull Requests bauen
das Image, veröffentlichen es aber nicht. Bei Veröffentlichungen löscht der
Workflow außerdem alle vorhandenen Image-Tags mit Präfix `sha-`. Er kann auch
manuell gestartet werden.

Ungetaggte GHCR-Versionen mit `sha256`-Digest sind nicht automatisch alte
Images: Sie können zu einem getaggten Image gehören. Der manuelle Workflow
**Preview untagged GHCR cleanup** zeigt im Trockenlauf an, welche ungetaggten
Images bereinigt würden; er löscht nichts. Verknüpfte Manifeste und
Attestierungen werden dabei von der Auswahl ausgenommen.

```sh
docker pull ghcr.io/masterzydra/caddy-febas-dns-module:latest
```

Die Sichtbarkeit des GHCR-Pakets wird in den GitHub-Paketeinstellungen
festgelegt; für ein privates Paket ist eine Anmeldung erforderlich.
Alternativ lässt sich das Image lokal bauen:

```sh
docker build -t caddy-febas .
```

Beispiel für die `Caddyfile`:

> **Hinweis:** `propagation_delay 2m` ist notwendig, da die Veröffentlichung bei
> Febas eine Weile dauern kann – auch wenn Caddys Propagationsprüfung den Eintrag
> bereits erkennt.

```caddyfile
{
    cert_issuer acme {
        dns febas {env.FEBAS_CUSTOMER_ID} {env.FEBAS_API_TOKEN}
        propagation_delay 2m
    }
}

my-app.my-domain.com {
    reverse_proxy my-app:8080
}
```

`FEBAS_CUSTOMER_ID` und `FEBAS_API_TOKEN` müssen als Umgebungsvariablen im
Container verfügbar sein. Die Caddy-Konfiguration und das Datenverzeichnis
`/data` müssen wie beim offiziellen Caddy-Image eingebunden werden.
In JSON heißen die Felder `customer_id` und `api_token`; auch dort werden
Caddy-Platzhalter wie `{env.FEBAS_API_TOKEN}` unterstützt.

Beispiel für `docker-composer.yml`:

```yaml
services:
    caddy:
        image: ghcr.io/masterzydra/caddy-febas-dns-module:latest
        container_name: caddy

        environment:
            FEBAS_CUSTOMER_ID: "${FEBAS_CUSTOMER_ID:?Set FEBAS_CUSTOMER_ID in .env}"
            FEBAS_API_TOKEN: "${FEBAS_API_TOKEN:?Set FEBAS_API_TOKEN in .env}"

        ...
```

Beispiel für `.env`

```env
# Febas customer ID and API token (not the order token)
FEBAS_CUSTOMER_ID="1234"
FEBAS_API_TOKEN="abcdefghijklmnopqrstuvw"
```


Alternativ lässt sich das Modul mit `xcaddy` einbauen:

```sh
xcaddy build --with github.com/MasterZydra/Caddy-Febas-DNS-Module
```

## Verhalten

Anfragen werden per HTTPS-POST an `dns.php` gesendet. Beim Löschen wird immer
der konkrete, nicht leere TXT-Wert übergeben; andere Werte bleiben erhalten.
Ein bereits vorhandener identischer Wert wird von Febas beim Hinzufügen als
erfolgreich behandelt und beim Cleanup gelöscht. Mehrere verschiedene Werte
unter demselben Namen werden unterstützt.

Febas verwendet standardmäßig TTL 300 Sekunden; explizite TTL-Werte müssen
zwischen 60 und 86400 ganzen Sekunden liegen. Mehrere Datensätze werden
einzeln und nicht atomar verarbeitet. Bei einem Fehler können vorherige
Änderungen bereits durchgeführt worden sein. Das Modul unterstützt weder
allgemeine Zonenverwaltung noch das Löschen aller Werte eines Namens.
