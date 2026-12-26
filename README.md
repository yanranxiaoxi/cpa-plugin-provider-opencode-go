[English](#) | [简体中文](./README.zh-Hans.md)

# OpenCode Go Provider

A native [CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI) (CPA) v8 plugin that connects
[OpenCode Go](https://opencode.ai/docs/go/), Go Plus and Go Teams subscriptions by device authorisation or API key.

This is an unofficial plugin, not affiliated with OpenCode.

## Features

| | |
|---|---|
| **Two ways to connect** | Device authorisation with automatic renewal by default, or an existing API key |
| **Live model catalogue** | Read from OpenCode, including context, modalities and reasoning levels. No built-in list |
| **Quota** | 5-hour, weekly and monthly windows from the official usage endpoint |
| **Native protocols** | Chat Completions, Responses and Anthropic Messages are passed straight through; CPA converts others |

## Quick start

You need CPA v8 with plugin support and its management panel, CPAMC.

### 1. Install

Add the plugin registry to your CPA config, then install and enable `provider-opencode-go` from the plugin store:

```yaml
plugins:
  enabled: true
  store-sources:
    - https://cpa.registry.soraharu.com/registry.json
```

<details>
<summary>Install manually</summary>

Download the package for your platform from [Releases](https://gitlab.soraharu.com/XiaoXi/cpa-plugin-provider-opencode-go/-/releases) and put the library in the
matching plugin directory, for example `plugins/linux/amd64/provider-opencode-go.so` (`.dylib` on macOS,
`.dll` on Windows). Merge this into your config and restart CPA:

```yaml
plugins:
  enabled: true
  configs:
    provider-opencode-go:
      enabled: true
```

</details>

| Channel | Platforms | Registry |
|---|---|---|
| Stable | Linux, macOS 12+, Windows; amd64 and arm64 | `https://cpa.registry.soraharu.com/registry.json` |
| Nightly | Linux amd64 | `https://cpa.registry.soraharu.com/nightly/registry.json` |

Use one channel at a time. Linux builds need glibc 2.17 or later, so Alpine and other musl systems are not supported.

### 2. Connect an account

In CPAMC open **OAuth Login → OpenCode Go**, check the code and approve the request on the official OpenCode page
within 10 minutes. The workspace you approve must have a Go subscription. If the approval covers no single
workspace, the plugin uses the first one that Go covers.

To use a [personal or service account API key](https://opencode.ai/docs/console/api/) instead, set
`OPENCODE_GO_AUTH_MODE=key` and restart CPA. The same entry then opens a form served by your own CPA.
The form asks for the CPA management key in plain text, because the config file stores only a bcrypt hash.

In key mode: copying the link, or running CPAMC and CPA at different addresses, requires the `CPA_ORIGIN` environment
variable, for example `https://cpa.example.org`. A reverse proxy must forward `/v0/resource/plugins/` and
`/v8/management/`. Restart CPA after changing environment variables.

The account type is `opencode-go`; do not enable another plugin that registers it.

### 3. Check the result

The account appears under **Auth Files**, where you can view its models and set aliases or exclusions.
Refresh **Quota Management** to see the balance.

## Models

- Only text chat models are registered. Decision and embedding models are not.
- Models whose IDs end in `-free` are left out, because OpenCode serves its free tier only to its own client.
- Descriptions mark models whose requests may be used for training, and models blocked in some regions.
- Some models need a workspace owner to change **Settings › Privacy** first, for example DeepSeek needs the Global region. Until then OpenCode refuses the request and the plugin passes its message on.
- The same credential reuses its catalogue for up to 5 minutes; if it cannot be refreshed after that, calls stop.

## Requests

OpenCode [requires](https://opencode.ai/docs/go/#where-can-i-use-it) third-party clients to name themselves and to send a stable session ID.
The plugin sends the `cpa-opencode-go` user agent and a hashed ID per conversation, which also helps prompt caching.
Go is meant for coding agents; other kinds of traffic may be treated as abuse.

> [!NOTE]
> With **Use balance** enabled in the OpenCode console, requests continue on your paid balance after the Go limits run out.

## Quota

- All paid models share one allowance. Several API keys of one member do not add up.
- After an HTTP 429 the plugin checks the usage endpoint. The credential cools down until the reset only when a window is really used up; other limits affect only the model.

## Security

- Restart CPA after upgrading to reschedule existing device logins. Device credentials support automatic, individual and bulk refresh. API keys are not rotated; an individual refresh only checks usage.
- Credential files grant access to your account. Restrict who can read them and the management panel, and never commit, share or log them.
- Do not share sign-in links. Use HTTPS when CPA is reachable from a public network.
- In device mode the file holds an access token and a refresh token, which rotates. Let CPA manage the file, and do not use copies of it elsewhere.
- In key mode, the management key is used only by your browser for this request. It is not saved in the credential file.
- Follow the OpenCode terms. Do not resell access or share accounts.
- Upstream APIs and terms may change. Make sure your use is permitted.

## Development

Requires Go 1.26.12, CGO and a C compiler. On Linux:

```sh
go test -race -mod=readonly ./...
mkdir -p dist
CGO_ENABLED=1 go build -mod=readonly -trimpath -buildmode=c-shared \
  -ldflags '-s -w -X main.version=0.1.0-dev' \
  -o dist/provider-opencode-go.so .
```

| Trigger | Published |
|---|---|
| Push to `main` | Nightly for Linux amd64; only the latest is kept |
| `vX.Y.Z` tag | Stable packages for 6 platforms and a GitLab Release |

Both refresh the [plugin registry](https://gitlab.soraharu.com/XiaoXi/cpa-plugins-registry), which also documents how
long older packages are kept.

## Licence

[MIT](LICENSE). Redistributions must keep [NOTICE](NOTICE). The provider's name and icon are used for identification only.

The device flow uses the public client of the OpenCode sign-in page. Its workspace header was checked against [esauvisky/CLIProxyAPI-OpenCode-Go-Plugin](https://github.com/esauvisky/CLIProxyAPI-OpenCode-Go-Plugin) (MIT); no code was copied.
