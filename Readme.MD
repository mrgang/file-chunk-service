# File Chunk Service

一个基于 Go 标准库的 HTTP 文件分片上传服务，支持断点续传、并发分片写入和合并后 MD5 完整性校验。

## 功能

- 将文件按配置的分片大小上传，减少单次请求的内存占用。
- 通过文件 MD5 和已上传分片索引恢复中断的上传。
- 请求体使用原始二进制数据，分片元数据放在 HTTP Header 中。
- 服务端校验请求参数、分片完整性和合并后的文件 MD5。
- 支持空文件；同一文件的并发分片请求会串行处理。

## 环境要求

- Go 1.25 或更高版本

## 构建和运行

```sh
cd file-chunk-service
go test ./...
go build -o fileChunkService .
```

配置 `my.ini` 后，在项目目录启动服务端或客户端：

```sh
go run . server
go run . client
```

命令行参数 `server` 或 `client` 会覆盖 `my.ini` 中的 `app.run_mode`。客户端会递归扫描当前目录下的 `./files`；目录不存在时会创建该目录并提示放入待上传文件。

## 配置

```ini
[app]
run_mode = server

[server]
port = 59981
base_path = /filechunkupload

[client]
base_url = http://localhost:59981

[chunk]
size = 1048576

[storage]
path = ./storage
```

配置读取顺序为内置默认值、`my.ini`，最后由命令行模式参数覆盖运行模式。分片大小必须是正整数。客户端与服务端使用同一份配置结构；分别运行在不同机器时，请为两端配置匹配的服务地址和分片大小。

服务端将未完成分片写入 `<storage.path>/<md5>_temp/chunk_<index>`，合并后的文件保存为 `<storage.path>/<md5>`，不保留原始文件名。

## HTTP 接口

`<base_path>` 默认为 `/filechunkupload`。

### 查询上传进度

`POST <base_path>/check`，JSON 请求体：

```json
{"file_md5":"<32 位十六进制 MD5>"}
```

返回示例：

```json
{"exists":false,"uploaded_chunks":[0,1]}
```

### 上传分片

`POST <base_path>/upload`，请求体为 `application/octet-stream` 原始分片数据，并携带以下 Header：

| Header | 含义 |
| --- | --- |
| `X-File-MD5` | 完整文件的 32 位十六进制 MD5 |
| `X-Chunk-Index` | 从 0 开始的分片索引 |
| `X-Total-Chunks` | 分片总数 |

客户端和服务端必须使用相同的分片大小。服务端只在所有索引齐全且合并文件 MD5 匹配时，才将文件作为已完成上传。

## 验证

```sh
go test ./...
go test -run '^TestClientUploadFileEndToEnd$' .
go vet ./...
gofmt -w *.go
```

GitHub Actions 会在推送和 Pull Request 时运行格式检查、测试、静态分析和构建。推送形如 `v1.0.0` 的标签会构建并发布 Linux、macOS（amd64/arm64）和 Windows（amd64）可执行文件。

## 安全说明与限制

MD5 在此项目中用于文件一致性校验，不应作为身份认证或抗恶意篡改机制。服务目前不提供用户认证或 TLS；不要将其直接暴露给不可信网络，公开部署时请在可信反向代理后配置 TLS、访问控制和请求限制。HTTP 基础路径不是安全边界。

这是一个基于本地文件系统的单服务进程工具，不包含下载接口、集群协调、存储清理或数据库。

## 许可证

[MIT](LICENSE)
