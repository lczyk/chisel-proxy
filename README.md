# chisel-proxy

developement tool for [debcrafting](https://github.com/canonical/debcraft), [chisel](https://github.com/canonical/chisel) and [chisel-releases](https://github.com/canonical/chisel-releases). it lets you serve your own `.deb`s to chisel without uploading them to an archive first, which lets you write and test slice definitions for a package before it lands upstream.

## why

chisel-proxy stands up an in-memory apt archive holding your debs, signs it with an ephemeral key, and runs an HTTP proxy that answers requests for its own suite from memory while streaming everything else through to the real archive untouched. upstream is never re-signed and always wins on priority. the local archive can only supply names upstream does not have.

## use

```shell
cd ~/git/chisel-releases
chisel-proxy cut ./demo-hello_1.0_amd64.deb ./demo-hello.yaml \
    -- demo-hello_bins base-files_base --root ./rootfs
```

each positional before `--` is one of:

- a `.deb` file, served as-is,
- a directory, packed into a `.deb` on the fly (honouring `DEBIAN/control` if present, else fabricating one),
- a `bin-<name>/` directory or a `.tar.xz` file, treated as a bin package (see below),
- a `.yaml`/`.yml` slice definition, spliced into the release checkout for you.

everything after `--` is forwarded to real `chisel cut`. your checkout is never touched: chisel-proxy copies it to a temp dir, injects the archive + public key + your slices there, and points chisel at the copy. a throwaway cache is used per run so every cut starts clean, and chisel's exit code is passed through. the `chisel` binary is found on `PATH`, or set `CHISEL=/path/to/chisel`.

you can also just run the proxy and wire chisel up yourself:

```shell
chisel-proxy serve ./demo-hello_1.0_amd64.deb
```

it prints the `http_proxy` line, the `chisel.yaml` blocks to paste, and a stub slice.

## bins

chisel's newer bin packages come from the snap store over HTTPS, not from an apt archive. following chisel's own `bin-` naming convention, a `bin-<name>/` directory (or a prebuilt `<name>.tar.xz`) is treated as the store package `<name>`: chisel-proxy packs it into a `.tar.xz` and serves it by intercepting the snap store's TLS with an ephemeral CA it hands chisel via `SSL_CERT_FILE`. pass its slice definition alongside:

```shell
CHISEL=/path/to/chisel-with-bins chisel-proxy cut --release ./chisel-releases \
    bin-demo-hello/ demo-hello.yaml -- bin-demo-hello_bins --root ./rootfs
```

a slice definition with a `store:` field is spliced in where chisel reads store slices from: `bin-slices/<package>.yaml` in a format v3 release, `slices/` in later formats. the release has to declare that store in its `chisel.yaml`, as `ubuntu-26.04` does. the slice can also be in the checkout already.

an injected bin answers for its name on every channel, so `bin-demo-hello_bins@2.0/edge` gets the same payload. a bin that was not injected is fetched from the real store as usual.

no chisel release fetches bins yet. this follows the store client of the `feat/bin-preview` branch of `upils/chisel`: `POST /v2/revisions/resolve` on `api.snapcraft.io`, or on `api.staging.snapcraft.io` with `CHISEL_BIN_STAGING` set. bins work on Linux, and on macOS with a chisel built with Go 1.27+ (its `crypto/x509` honours `SSL_CERT_FILE` there; chisel-proxy checks the binary and refuses older builds).

## examples

- `examples/deb/` -- inject a `.deb`, runs anywhere with `chisel` + network.
- `examples/bin/` -- inject a bin over the TLS-intercepted snap store (Linux, or macOS with a Go 1.27+ chisel; bins-capable `CHISEL`).

## build

```shell
make build      # ./bin/chisel-proxy
make test       # unit tests
make e2e        # real chisel cut through the proxy (needs chisel + network)
                # CHISEL_PROXY_E2E_BINS=1 adds the bin cut (needs a bins-capable CHISEL)
```
