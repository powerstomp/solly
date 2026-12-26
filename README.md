# solly

An **experimental** Soulseek client that's decently lightweight. Heavily referenced from [Nicotine+](https://github.com/nicotine-plus/nicotine-plus).

> [!NOTE]
> I run this myself but please make an issue/PR if you find any unintuitive UI/UX or performance issues. Thanks.

<img width="1269" height="436" alt="Search screen" src="https://github.com/user-attachments/assets/a72482f3-bdec-4501-b7ff-65654188304d" />

## Quickstart

Download a release binary for your OS/arch from [GitHub Releases](https://github.com/powerstomp/solly/releases) and verify `SHA256SUMS.txt`.

```sh
./solly serve
```

Default web UI is hosted at `http://127.0.0.1:12235`. Update settings on first start.

> [!IMPORTANT]
> You need to set `http_auth_token` and `allowed_origins` if you want to bind to non-loopback addresses.

## Updating

Automatic update checks are out of scope, but you can check and self-update:

```sh
solly version
solly update -check # dry run
solly update # do the actual update (remember to restart!)
solly update -version vx.y.z -force # downgrade
solly update -channel unstable
```

## Running in `systemd`

A hardened `systemd` unit is at [`contrib/systemd/solly.service`](contrib/systemd/solly.service):

```sh
sudo useradd --system --home-dir /var/lib/solly --shell /usr/sbin/nologin solly
sudo install -Dm755 ./solly /usr/local/bin/solly
sudo install -Dm640 config.example.json /etc/solly/config.json
sudo chown root:solly /etc/solly/config.json
sudo install -Dm644 contrib/systemd/solly.service /etc/systemd/system/solly.service

# Edit /etc/solly/config.json (set username, password, shares, download_dir, http_auth_token)
sudo systemctl daemon-reload
sudo systemctl enable --now solly
sudo journalctl -u solly -f
```

## Building from Source

The web UI needs to be built before `go build` or `go test`:

```sh
# 1. Build the embedded Svelte 5 Web UI
cd web
bun install --frozen-lockfile
bun run build
cd ..

# 2. Build static binary
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o solly ./cmd/solly
```

### Development & Verification

```sh
# Enable repository git hooks (pre-commit autofix/lint, pre-push lint/tests)
git config core.hooksPath .githooks

# Frontend formatting, typecheck, lint, and unit tests
cd web && bun run verify

# Regenerate OpenAPI schema + TypeScript client after API changes
go run ./cmd/openapi-dump > web/openapi.json
cd web && bun run gen:api && cd ..

# Go tests and linter
go test -race -count=1 ./...
golangci-lint run

# Synthetic scale benchmarks (100k files by default; override with SOLLY_BENCH_FILES)
go test -run='^$' -bench=. ./internal/daemon ./internal/search
```

## License

[GPLv3](LICENSE).
