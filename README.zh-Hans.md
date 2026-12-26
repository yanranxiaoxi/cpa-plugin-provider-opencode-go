[English](./README.md) | [简体中文](#)

# OpenCode Go Provider

[CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI)（CPA）v8 原生插件，通过设备授权或 API Key 接入
[OpenCode Go](https://opencode.ai/docs/go/)、Go Plus 和 Go Teams 订阅。

本项目为非官方插件，与 OpenCode 无隶属关系。

## 特性

| | |
|---|---|
| **两种接入方式** | 默认使用设备授权并自动续期，也可使用已有的 API Key |
| **动态模型目录** | 从 OpenCode 读取，包含上下文、模态和推理档位，没有内置名单 |
| **额度** | 通过官方用量接口显示 5 小时、每周和每月窗口 |
| **原生协议** | Chat Completions、Responses 和 Anthropic Messages 直通，其他协议由 CPA 转换 |

## 快速开始

需要支持插件的 CPA v8 及其管理面板 CPAMC。

### 1. 安装

在 CPA 配置中加入插件源，然后在插件商店安装并启用 `provider-opencode-go`：

```yaml
plugins:
  enabled: true
  store-sources:
    - https://cpa.registry.soraharu.com/registry.json
```

<details>
<summary>手动安装</summary>

从 [Releases](https://gitlab.soraharu.com/XiaoXi/cpa-plugin-provider-opencode-go/-/releases) 下载对应平台的安装包，将动态库放入相应的插件目录，例如
`plugins/linux/amd64/provider-opencode-go.so`（macOS 为 `.dylib`，Windows 为 `.dll`）。合并以下配置并重启 CPA：

```yaml
plugins:
  enabled: true
  configs:
    provider-opencode-go:
      enabled: true
```

</details>

| 通道 | 平台 | 插件源 |
|---|---|---|
| 正式版 | Linux、macOS 12+、Windows，amd64 与 arm64 | `https://cpa.registry.soraharu.com/registry.json` |
| Nightly | Linux amd64 | `https://cpa.registry.soraharu.com/nightly/registry.json` |

两个通道请二选一。Linux 包需要 glibc 2.17 及以上，不支持 Alpine 等 musl 系统。

### 2. 接入账号

在 CPAMC 打开 **OAuth 登录 → OpenCode Go**，在 OpenCode 官方页面核对代码，并在 10 分钟内批准。
所选工作区必须有 Go 订阅。如果授权没有指定工作区，插件会使用第一个有 Go 订阅的工作区。

如需改用[个人或服务账号 API Key](https://opencode.ai/docs/console/api/)，请设置 `OPENCODE_GO_AUTH_MODE=key` 并重启 CPA，
同一入口会改为打开由你自己的 CPA 提供的接入页。
接入页需要填写 CPA 管理密钥明文，因为配置文件中只保存了 bcrypt 密文。

密钥模式下，如需使用「复制链接」，或 CPAMC 与 CPA 不在同一地址，请设置环境变量 `CPA_ORIGIN`，例如 `https://cpa.example.org`。
反向代理需转发 `/v0/resource/plugins/` 和 `/v8/management/`。修改环境变量后请重启 CPA。

账号类型为 `opencode-go`，不要同时启用其他占用它的插件。

### 3. 确认结果

账号会出现在**认证文件**中，可在此查看模型、设置别名和排除规则。在**额度管理**中刷新即可查看余额。

## 模型

- 只注册文本对话模型，不包含决策模型和向量模型。
- 不注册 ID 以 `-free` 结尾的模型，因为 OpenCode 的免费模型只供其官方客户端使用。
- 模型说明会标出请求可能用于训练的模型，以及部分地区不可用的模型。
- 部分模型需要工作区所有者先调整 **Settings › Privacy**，例如 DeepSeek 需要启用 Global 区域。未启用时 OpenCode 会拒绝请求，插件会显示其原始提示。
- 同一凭据的目录最多复用 5 分钟，过期后无法刷新时停止调用。

## 请求

OpenCode [要求](https://opencode.ai/docs/go/#where-can-i-use-it)第三方客户端标明自己的身份，并发送稳定的会话 ID。
插件使用 `cpa-opencode-go` 作为 User-Agent，并为每个对话发送一个哈希后的 ID，这也有助于命中提示词缓存。
Go 面向编程智能体，其他类型的流量可能被视为滥用。

> [!NOTE]
> 如果在 OpenCode 控制台启用了 **Use balance**，Go 额度用完后会继续使用付费余额。

## 额度

- 所有付费模型共享同一份额度，同一成员的多个 API Key 不会叠加额度。
- 收到 HTTP 429 后，插件会查询用量接口。只有窗口确实用尽时，才会冷却该凭据直到重置；其他限流只影响对应模型。

## 安全

- 升级后请重启 CPA，以便为已有设备授权重新安排续期。设备授权支持后台自动续期、单独续期和批量续期；API Key 不轮换，单独续期只检查用量。
- 认证文件等同于账号访问权限。请限制认证文件和管理面板的访问，切勿提交、分享或写入日志。
- 不要分享登录链接。CPA 可从公网访问时，请使用 HTTPS。
- 设备授权模式下，认证文件包含访问令牌和会轮换的刷新令牌。请让 CPA 管理该文件，不要在别处使用其副本。
- 密钥模式下，管理密钥仅供浏览器发起本次请求，不会写入认证文件。
- 请遵守 OpenCode 条款，勿转售或共享账号。
- 上游接口与条款可能变化，请确认你的使用方式符合平台规定。

## 开发

需要 Go 1.26.12、CGO 和 C 编译器。以 Linux 为例：

```sh
go test -race -mod=readonly ./...
mkdir -p dist
CGO_ENABLED=1 go build -mod=readonly -trimpath -buildmode=c-shared \
  -ldflags '-s -w -X main.version=0.1.0-dev' \
  -o dist/provider-opencode-go.so .
```

| 触发 | 发布内容 |
|---|---|
| 推送 `main` | Linux amd64 Nightly，只保留最新一个 |
| `vX.Y.Z` 标签 | 6 个平台的正式包，并创建 GitLab Release |

两者都会刷新[插件注册表](https://gitlab.soraharu.com/XiaoXi/cpa-plugins-registry)，旧包的保留规则也见该仓库。

## 许可证

[MIT](LICENSE)。再分发时请保留 [NOTICE](NOTICE)。服务商名称与图标仅用于标识。

设备授权使用 OpenCode 登录页的公开客户端。工作区请求头参照 [esauvisky/CLIProxyAPI-OpenCode-Go-Plugin](https://github.com/esauvisky/CLIProxyAPI-OpenCode-Go-Plugin)（MIT）核对，未复制其代码。
