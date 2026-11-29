# carbonioce-quota

CLI in Go (zero dipendenze esterne) per gestire e aggregare le quote su **Carbonio CE 26.9.2** utilizzando le **Storages Quota API** (`/admin/quota/...`) e le **Admin SOAP API** per il discovery di domini, account e COS.

## Build

```bash
go build -o carbonio-quota ./cmd/carbonio-quota
```

Cross-compile per Linux amd64:

```bash
GOOS=linux GOARCH=amd64 go build -o carbonio-quota-linux-amd64 ./cmd/carbonio-quota
```

## Utilizzo

```bash
# Login e salvataggio token
eval "$(./carbonio-quota --url https://mail.tuodominio.tld --user zextras --password 'PASSWORD' --insecure login)"
export CARBONIO_URL="https://mail.tuodominio.tld"

# Utente
./carbonio-quota --insecure user get alice@tuodominio.tld
./carbonio-quota --insecure user set alice@tuodominio.tld 10GiB
./carbonio-quota --insecure user set alice@tuodominio.tld unlimited
./carbonio-quota --insecure user unset alice@tuodominio.tld

# Dominio
./carbonio-quota --insecure domain list
./carbonio-quota --insecure domain get tuodominio.tld
./carbonio-quota --insecure domain set tuodominio.tld 500GiB
./carbonio-quota --insecure domain unset tuodominio.tld
./carbonio-quota --insecure domain report tuodominio.tld
./carbonio-quota --insecure domain aggregate tuodominio.tld
./carbonio-quota --insecure --csv domain aggregate tuodominio.tld > report.csv

# COS
./carbonio-quota --insecure cos list
./carbonio-quota --insecure cos get default
./carbonio-quota --insecure cos set default 5GiB
./carbonio-quota --insecure cos unset default
```

## Test

```bash
go test -v ./...
```
