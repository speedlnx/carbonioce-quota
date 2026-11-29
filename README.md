# carbonioce-quota

CLI in Go (zero dipendenze esterne) per gestire e aggregare le quote per **utente**, **dominio** e **COS** su **Carbonio CE 26.9.2**.

Supporta sia le **Carbonio Storages Quota API** (`/admin/quota/...`) sia il **backend Admin SOAP nativo** (`urn:zimbraAdmin` su `:7071/service/admin/soap`) con **fallback automatico `REST → SOAP`** (`--backend auto`, attivo di default).

## Installazione (binari precompilati)

Scarica l'eseguibile per la tua piattaforma dalla sezione [Releases](https://github.com/speedlnx/carbonioce-quota/releases) (Linux amd64/arm64, macOS amd64/arm64, Windows amd64) e rendilo eseguibile:

```bash
chmod +x carbonio-quota-linux-amd64
mv carbonio-quota-linux-amd64 /usr/local/bin/carbonio-quota
```

### Compilazione da sorgente

```bash
go build -o carbonio-quota ./cmd/carbonio-quota
```

Cross-compile per Linux amd64:

```bash
GOOS=linux GOARCH=amd64 go build -o carbonio-quota-linux-amd64 ./cmd/carbonio-quota
```

## Configurazione e autenticazione automatica

Al primo utilizzo puoi salvare URL e credenziali amministrative (permessi `0600` in `~/.config/carbonio-quota/config.json`) e generare il token in cache (`~/.config/carbonio-quota/token.json`):

```bash
carbonio-quota --url https://mail.tuodominio.tld --insecure configure
```

* Se non passi `--token`, `--user` o `--password`, la CLI riutilizza automaticamente il token valido in cache (o legge `config.json`, oppure chiede le credenziali in modo interattivo mascherando la password).
* Se esegui la CLI direttamente su un nodo Carbonio senza `--url`, usa di default `https://127.0.0.1:7071/service/admin/soap` per Admin SOAP e tenta l'auto-discovery della Storages REST API (con fallback automatico su SOAP se non disponibile).
* Comandi dedicati alla sessione:
  * `carbonio-quota login` — autentica e aggiorna la cache del token (stampa anche `export CARBONIO_TOKEN=...`).
  * `carbonio-quota logout` — rimuove il token salvato in cache.

## Utilizzo

```bash
# Utente
carbonio-quota --insecure user get alice@tuodominio.tld
carbonio-quota --insecure user set alice@tuodominio.tld 10GiB
carbonio-quota --insecure user set alice@tuodominio.tld unlimited
carbonio-quota --insecure user unset alice@tuodominio.tld

# Dominio
carbonio-quota --insecure domain list
carbonio-quota --insecure domain get tuodominio.tld
carbonio-quota --insecure domain set tuodominio.tld 500GiB
carbonio-quota --insecure domain unset tuodominio.tld
carbonio-quota --insecure domain aggregate tuodominio.tld
carbonio-quota --insecure --csv domain aggregate tuodominio.tld > report.csv
carbonio-quota --insecure --json domain aggregate tuodominio.tld

# COS (Class of Service)
carbonio-quota --insecure cos list
carbonio-quota --insecure cos get default
carbonio-quota --insecure cos set default 5GiB
carbonio-quota --insecure cos unset default
```

### Flag principali e variabili d'ambiente

| Flag | Variabile d'ambiente | Descrizione |
| :--- | :--- | :--- |
| `--url` | `CARBONIO_URL` | Base URL Storages API (auto-rilevato se omesso) |
| `--admin-url` | `CARBONIO_ADMIN_URL` | URL Admin SOAP (default `https://<host>:7071/service/admin/soap`) |
| `--user` | `CARBONIO_USER` | Username amministratore |
| `--password` | `CARBONIO_PASSWORD` | Password amministratore |
| `--token` | `CARBONIO_TOKEN` | Token `ZM_ADMIN_AUTH_TOKEN` esplicito |
| `--backend` | `CARBONIO_BACKEND` | Backend quote: `auto` (default), `rest`, `soap` |
| `--insecure` | — | Ignora verifica certificati TLS self-signed |
| `--debug` | `CARBONIO_DEBUG=1` | Log dettagliato su `stderr` (`[auth]`, `[discover]`, `[soap]`, `[quota]`, `[backend]`) |
| `--no-discover` | — | Disabilita auto-discovery REST |
| `--json` | — | Output in formato JSON |
| `--csv` | — | Output in formato CSV (per `domain aggregate`) |
| `--workers` | — | Worker concorrenti per `domain aggregate` REST (default `8`) |

## Test

```bash
go test -v ./...
```
