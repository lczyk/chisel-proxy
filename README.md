# chisel-proxy

[![Ubuntu](https://img.shields.io/badge/Ubuntu-E95420?logo=ubuntu&logoColor=white)](https://ubuntu.com)
[![chisel](https://img.shields.io/badge/%F0%9F%94%A8-chisel-E95420)](https://github.com/canonical/chisel)
![GitHub go.mod Go version](https://img.shields.io/github/go-mod/go-version/lczyk/chisel-proxy)
![GitHub Tag](https://img.shields.io/github/v/tag/lczyk/chisel-proxy?filter=v*&sort=semver&label=release)
[![Go Reference](https://pkg.go.dev/badge/github.com/lczyk/chisel-proxy.svg)](https://pkg.go.dev/github.com/lczyk/chisel-proxy)
[![lint_and_test](https://github.com/lczyk/chisel-proxy/actions/workflows/lint_and_test.yml/badge.svg)](https://github.com/lczyk/chisel-proxy/actions/workflows/lint_and_test.yml)

developement tool for [debcrafting](https://github.com/canonical/debcraft), [chisel](https://github.com/canonical/chisel) and [chisel-releases](https://github.com/canonical/chisel-releases). it lets you serve your own `.deb`s to chisel without uploading them to an archive first, which lets you write and test package slices files for a package before it lands upstream.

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
- a directory, packed into a `.deb` on the fly (honouring `DEBIAN/control` if present and filling in any fields it lacks, else fabricating one),
- `<name>=<dir>`, a directory packed as package `<name>` rather than under its own base name, e.g. `rootfs=./rootfs1`. a path that exists is never split at its `=`,
- a `.yaml`/`.yml` package slices file, spliced into the release checkout for you.

everything after `--` is forwarded to real `chisel cut` (or `chisel info`, see below). your checkout is never touched: chisel-proxy copies it to a temp dir, injects the archive + public key + your slices there, and points chisel at the copy. a throwaway cache is used per run so every run starts clean, and chisel's exit code is passed through. the `chisel` binary is found on `PATH`, or set `CHISEL=/path/to/chisel`.

`--release` and `--arch` are chisel-proxy's own flags and go before `--`, never after. `--arch` sets the architecture of the served archive and is forwarded to `chisel cut` when given; without it, chisel picks the host architecture, same as the archive does.

`info` takes the same positionals and flags (except `--arch`, which `chisel info` does not have) and forwards to `chisel info` instead. it gets the identical setup, so it sees exactly the release `cut` would see:

```shell
chisel-proxy info ./demo-hello.yaml -- demo-hello_bins
```

you can also just run the proxy and wire chisel up yourself:

```shell
chisel-proxy serve ./demo-hello_1.0_amd64.deb
```

it prints the `http_proxy` line, the `chisel.yaml` blocks to paste, and a stub slice.

see `example/`.

## without a chisel-releases checkout

when there is no `chisel.yaml` in the working directory and `--release` is not given, `cut` and `info` make a release that holds the proxy archive and your slices and nothing else, at archive version `0.0.0` unless `--version` says otherwise. this is for packages you slice from your own debs and directories alone:

```shell
chisel-proxy cut rootfs=./rootfs1 ./rootfs.yaml -- --root ./out rootfs_all
```

a slice that names an upstream package fails in chisel, since there is no upstream archive to find it in. run inside a checkout, or pass `--release`, to have one.

`--release` also takes the name of a release, as in `ubuntu-24.04`. chisel-proxy then downloads that branch of chisel-releases, the way chisel itself does, and injects into the download. this is for a cut that needs both your own packages and upstream slices, with no checkout at hand:

```shell
chisel-proxy cut --release ubuntu-24.04 rootfs=./rootfs1 ./rootfs.yaml \
    -- --root ./out rootfs_all base-files_base
```

a directory wins over a name: `--release ubuntu-24.04` means the directory `ubuntu-24.04` if there is one, and the download only if there is not. nothing is cached, so each run downloads the release again, and with no `--release` nothing is ever downloaded.

## many runs in a row

every run signs its archive with a fresh key, which is a good part of the cost of a small cut. a caller that runs many can keep one key with `--key <file>`: the file is read if it is there, and written with a new key, mode `0600`, if it is not. a file that does not parse is an error and is left as it is.

the file holds an unencrypted private key. the only thing that trusts it is the temp release copy of a run that uses it, so a leaked key lets nobody sign for anything real, but it is still no file to commit.

## library

the building blocks are importable as `github.com/lczyk/chisel-proxy/pkg`, a module of its own with a short dependency list:

- `pkg/deb` -- build a `.deb` from a directory or read one back, no dpkg.
- `pkg/apt` -- an in-memory, signed apt archive built from `.deb`s. make one `apt.Signer` and pass it to `apt.NewWithSigner` to sign many archives with one key.
- `pkg/temp-release` -- throwaway chisel-releases directories: a copy of a checkout or a fresh one, with slices spliced in.

```shell
go get github.com/lczyk/chisel-proxy/pkg
```

## build

```shell
make build      # ./bin/chisel-proxy
make test       # unit tests
make e2e        # real chisel cut + info through the proxy (needs chisel + network)
```
