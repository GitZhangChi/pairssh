# PairSSH

[English](README.md) · [配置参考](docs/configuration.md) · [云服务器与桌面部署](docs/deployment.md) · [安全说明](SECURITY.md)

**通过 SSH 读取指定目录的文件、运行管理员预先登记的任务，无需给使用者开放 Shell。** Linux、macOS 和 Windows 都能作为客户端或服务端。两端使用独立公钥配对，服务端按设备限制来源 IP 或网段。

例如，运维人员可以从 Windows 笔记本读取云主机导出的巡检报告。笔记本无需监听端口，也不需要云主机上的系统登录账号。

```console
$ pairssh reports hostname
reports-01
$ printf 'cd daily\npwd\ncat status.txt\n' | pairssh reports
/daily
Backup completed
```

批处理复用一次 SSH 认证，当前目录在同一连接内保留。重新连接从共享根目录 `/` 开始。内置命令直接在服务端进程中执行。服务端不提供任意命令、PTY、端口转发和代理转发。

## 安装

从 [GitHub Releases](https://github.com/GitZhangChi/pairssh/releases/latest) 获取对应平台的压缩包和 `SHA256SUMS`，[校验后解压](docs/deployment.md)。每个包都包含客户端、服务端和文档。

| 系统 | x86-64 | Arm64 |
| --- | --- | --- |
| Linux | `linux-amd64` | `linux-arm64` |
| macOS | `darwin-amd64` | `darwin-arm64` |
| Windows | `windows-amd64` | `windows-arm64` |

也可以在源码根目录使用 Go 1.26 或更新版本编译。

```sh
go mod download
go mod verify
go build -o . ./cmd/pairssh ./cmd/pairsshd
```

只想先体验一次，可复制运行[单机示例](README.md#try-it-on-one-machine)。它在回环地址上启动临时服务，执行后清理。Windows 用户可以直接使用[原生 PowerShell 示例](docs/deployment.md#2-pair-the-windows-client)。

## 把客户端连到云主机

下面用 `desk` 表示客户端，`reports` 表示服务端。默认配置目录为用户主目录下的 `.config/pairssh`，也可以给两端程序传入 `-dir 绝对路径`。

**第一步，分别生成身份。** 在服务器执行 `pairssh -init -key host`，在客户端执行 `pairssh -init -key client`。通过可信渠道交换并核对这两行公钥。私钥始终留在各自机器。重复初始化只补齐缺少的密钥。

**第二步，写入服务器的 `config.json`。** 创建独立目录 `/srv/reports`，只放允许读取的文件。把示例地址换成云主机网卡的实际地址和服务端看到的客户端出口地址。云安全组和主机防火墙也应限制来源和端口。

```json
{
  "name": "reports",
  "listen": "192.0.2.10:24822",
  "share": "/srv/reports",
  "peers": {
    "desk": {
      "sources": ["198.51.100.27/32"],
      "client_key": "ssh-ed25519 <替换为客户端公钥内容>"
    }
  }
}
```

**第三步，写入客户端的 `config.json`。** 如果云厂商做了公网地址转换，`address` 应填写可达的公网域名和端口。IPv6 目标写作 `[2001:db8::10]:24822`。只发起连接的设备无需配置共享目录。

```json
{
  "name": "desk",
  "peers": {
    "reports": {
      "address": "reports.example.com:24822",
      "host_key": "ssh-ed25519 <替换为服务端公钥内容>"
    }
  }
}
```

**第四步，验证并启动。** 在服务端先执行 `pairsshd -check`，通过后执行 `pairsshd`。客户端先执行 `pairssh -check`，再执行下列命令。两端的 `-check` 都是离线检查。跨网使用需要已有的 TCP 路由，程序不会自动打洞、配置防火墙或提供中继。

```sh
pairssh reports hostname
pairssh -time reports whoami
pairssh reports ls
pairssh reports cat "daily/status report.txt"
pairssh -trace reports hostname
```

只执行 `pairssh reports` 可逐行交互，输入 `help` 查看帮助，输入 `exit` 退出。内置命令有 `hostname`、`whoami`、`pwd`、`cd`、`ls`、`cat` 和 `echo`。路径统一使用正斜杠。单条命令最多 4096 字节，文件或目录列表最多 8 MiB，`cat` 只返回 UTF-8 文本。批处理遇错即停。

需要以双向字节流调用固定任务时，使用 `pairssh -service export reports`。子系统默认关闭。管理员须指定程序、脚本摘要、固定参数和授权设备。外部程序按服务账号权限运行，共享目录边界只约束内置文件命令。

## 可选交互式 Shell 与通用命令执行

服务端默认仍关闭系统 Shell。只有在服务端为指定对端显式配置 `"shell": true` 后，该配对设备才能打开交互式 PTY Shell 或执行通用系统命令：

```sh
pairssh reports              # 对端配置 "shell": true 时自动进入交互式 PTY Shell
pairssh reports "uname -a"   # 远端执行通用命令并流式透传 stdin/stdout/stderr 与退出码
pairssh -sh -t reports top   # 显式启用 Shell 模式并分配 PTY
pairssh -builtin reports ls  # 即使已启用 Shell，仍可强制走内置受限只读模式
```

服务端还可通过顶层 `shell` 字段自定义默认 Shell 程序与参数，详见[配置参考](docs/configuration.md)。

## 脚本连续执行命令

使用当前源码编译的客户端，可以启动一次 `pairssh -jsonl reports`，让多条命令共用一个进程、一次认证和一个工作目录。在 Windows PowerShell 中可以这样调用。

```powershell
'{"command":"pwd"}', '{"command":"echo ready"}' | .\pairssh.exe -jsonl reports
```

```jsonl
{"status":0,"stdout":"/\n","stderr":""}
{"status":0,"stdout":"ready\n","stderr":""}
```

调用方每写入一行就刷新输入，再读取一行回复。检查每条回复的 `status`，命令失败后仍能继续。关闭标准输入即可退出。此模式兼容 v0.1.0 服务端。两端都升级后，内置命令还能少一次网络往返。详见[输入输出约定](docs/architecture.md#json-lines)。

切换网络时，可为同一台设备配置[备用地址](docs/configuration.md#alternate-endpoints)。这些地址需要事先可达，并共用同一把已核对的主机公钥。旧配置仍绑定原网卡，不会自动对外开放。

[架构和计时](docs/architecture.md) · [旧配置迁移](docs/configuration.md#existing-installations) · [贡献指南](CONTRIBUTING.md) · [MIT 许可证](LICENSE) · [第三方声明](THIRD_PARTY_NOTICES.md)
