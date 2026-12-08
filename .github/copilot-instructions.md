# File Chunk Service

## Build and run

- Run locally: `go run . server` or `go run . client`
- Build: `go build -o fileChunkService .`
- The Windows executable command documented in `main.go` is `go build -ldflags="-s -w -buildid=" -trimpath -o fileChunkService.exe .`
- Start one mode or the other with a command-line argument; the CLI mode overrides `app.run_mode` from `my.ini`.
- The server listens on `server.port` and the client uploads files found recursively under `./files`.
- Storage is created under `storage.path`; the default is `./storage`.

## Validation

- Run all package tests: `go test ./...`
- Run the end-to-end upload test: `go test -run '^TestClientUploadFileEndToEnd$' .`
- Run static checks: `go vet ./...`
- Format Go files: `gofmt -w *.go`
- CI runs formatting checks, tests, vet, and builds on Linux, macOS, and Windows.
- Pushing a `v*` tag triggers cross-platform release builds and a GitHub release.

## Architecture

This is a small, single-package Go HTTP file-transfer service (`package main`).

- `main.go` loads `my.ini`, applies a command-line `server` or `client` mode override, and dispatches to `NewServer` or `NewClient`.
- `config.go` owns defaults and INI loading. The configured values cover the HTTP mode, server port/base path, client base URL, chunk size, and storage path.
- `server.go` exposes `POST <base_path>/check` for resumability state and `POST <base_path>/upload` for chunk transfer through a server-owned `http.ServeMux`.
- `client.go` computes a file MD5, checks existing progress, reads fixed-size chunks, and uploads only chunks not already present on the server. Empty files are sent as one empty chunk.
- `utils.go` contains shared file/MD5 helpers. It recursively discovers upload candidates and computes whole-file MD5 values.
- Uploaded chunks are stored as `<storage>/<md5>_temp/chunk_<index>`; completed files are named `<storage>/<md5>` and retain no original filename in server storage. The server verifies the merged file MD5 before publishing it.
- The transport sends chunk bytes directly as `application/octet-stream`. Metadata is carried in `X-File-MD5`, `X-Chunk-Index`, and `X-Total-Chunks` headers; do not reintroduce a filename dependency because storage is content-addressed.

## Repository conventions

- Configuration is resolved as: built-in defaults, values in `my.ini`, then the command-line mode argument for `run_mode` selection. Change `my.ini` when local test ports or paths differ.
- The server and client share `Config` and construct their behavior from it; keep transport and storage changes aligned on both sides.
- Chunk indexes are zero-based and chunk bodies are read and written as raw bytes.
- Server chunk and final-file paths are derived from the MD5 rather than the user-provided file name.
- The check endpoint distinguishes a completed file (`exists=true`, including empty files) from a set of resumable uploaded chunk indexes.
- Keep endpoint construction under `ServerBasePath` and validate MD5 values before using them to derive storage paths.
- Public and private symbols in this codebase use exported Go names for the types and constructors (`Config`, `Server`, `NewClient`) but comments and local messages are primarily in Chinese.
