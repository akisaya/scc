<div align="center">
  <img src="internal/web/static/logo.svg" width="64" alt="scc logo">

  # scc

  *`SCC(S3 Compatible Client)` 支持在浏览器或终端中浏览任何 S3 兼容存储*

  [![Go](https://img.shields.io/badge/Go-%3E%3D1.24-00add8?style=flat-square&logo=go&logoColor=white)](https://go.dev)
  [![单文件部署](https://img.shields.io/badge/%E9%83%A8%E7%BD%B2-%E5%8D%95%E4%B8%AA%E4%BA%8C%E8%BF%9B%E5%88%B6-2ea043?style=flat-square)](#%E5%AE%89%E8%A3%85)
  [![无数据库](https://img.shields.io/badge/%E7%8A%B6%E6%80%81-%E9%85%8D%E7%BD%AE%E6%96%87%E4%BB%B6-6b7280?style=flat-square)](#%E9%85%8D%E7%BD%AE)

  [功能](#功能) • [安装](#安装) • [开始使用](#开始使用) • [路径语法](#路径语法) • [命令行](#命令行) • [配置](#配置) • [文档](#文档)
</div>

## 功能

- **两种界面。** 同时支持 cli 和 web 使用。
- **多账号支持。** 增删和切换账号无需重启服务；网页每次请求都会重新读取配置，修改后立即生效。
- **支持默认桶。** `acct:/dir/file` 直接定位到默认桶内，常用路径更简洁。
- **浏览器内预览。** 图片、视频、音频、PDF、文本和代码可内联显示。

## 安装

**一行命令（macOS / Linux）：**

```bash
curl -fsSL https://raw.githubusercontent.com/akisaya/scc/main/install.sh | sh
```

脚本会自动识别平台、下载对应版本的预编译包、校验 `checksums.txt` 中的 SHA-256 并安装到 `PATH`
（优先选 `~/.local/bin`、`/usr/local/bin` 中已在 `PATH` 上且可写的那个；两者都不合适时用可写的 `/usr/local/bin`，否则 `~/.local/bin`）。常用选项：

```bash
curl -fsSL .../install.sh | sh -s -- --version v0.9.0   # 固定版本
curl -fsSL .../install.sh | sh -s -- --dir ~/bin        # 指定安装目录
```

`SCC_VERSION`、`SCC_INSTALL_DIR` 两个环境变量等价于上面两个选项。校验取不到 `checksums.txt` 时（例如内网代理拦截）脚本会直接失败，此时可用 `--no-verify` 显式跳过，不要默认带上它。

macOS amd64、Linux arm64 等没有预编译包的平台，脚本会在检测到 Go 1.24+ 时自动从源码构建。

**未安装 Go：** 从 [Releases](https://github.com/akisaya/scc/releases) 下载对应平台的预编译包（macOS arm64 / Linux amd64 / Windows amd64），解压后将 `scc` 放入 `PATH`。

**已安装 [Go 1.24+](https://go.dev/dl/)：**

```bash
go install github.com/akisaya/scc@latest
# -> $(go env GOPATH)/bin/scc   (Windows: %USERPROFILE%\go\bin)
```

或者从源码构建：

```bash
git clone https://github.com/akisaya/scc && cd scc
go build .          # -> ./scc
```

## 开始使用

```bash
# 自定义 endpoint 会自动启用 path-style 寻址，适合自建 MinIO / Ceph
scc account add minio \
  -endpoint http://127.0.0.1:9000 \
  -access-key minioadmin -secret-key minioadmin \
  -default-bucket data

scc account list      # 不会输出 secret
scc ls minio:         # 默认桶根目录
scc web               # 网页界面
```

> [!TIP]
> 只需在 `-access-key` / `-secret-key` 中写成 `env:NAME`，即可避免把密钥写入配置文件，取值在使用时从环境变量读取。

更多账号添加方式见 [命令行说明](docs/cli.md#添加账号)。

## 路径语法

三种写法，`//` 始终表示桶名：

| 路径 | 含义 |
| --- | --- |
| `acct:` | 账号默认桶的根目录 |
| `acct:/dir/file` | 默认桶内的路径 |
| `acct://bucket/key` | 显式指定的桶，始终不受默认桶影响 |

`acct:/`（斜杠后没有路径）与 `acct:` 等价。未设置默认桶时，单斜杠写法不指向任何桶，只能用 `acct://bucket/key`。列桶用 `scc lb acct`。


## 命令行

```
scc <command> [args]
```

| 命令 | 作用 |
| --- | --- |
| `account add <name> [flags]` | 添加或更新账号；`account` 可简写为 `acct` |
| `account list` / `account rm <name>` | 列出账号 / 删除账号 |
| `account use <acct> <bucket>` / `account use <acct> --clear` | 设置 / 清除该账号的默认桶（也可写 `<acct>://bucket` / `<acct>:`） |
| `ls [-p] [-r] [-n N] <acct>:[/path]` / `<acct>://bucket[/path]` | 列文件或目录；`-p` 按原始前缀匹配，`-r` 展开所有层级，`-n` 限制条数（终端默认 100，`0` 为全部） |
| `cat <acct>:/key` / `<acct>://bucket/key` | 把对象写到标准输出 |
| `stat <acct>:/key` | 显示对象的大小、修改时间、ETag、类型和元数据 |
| `du [-p] [-d N] <S3-path>` | 统计总大小和对象数；`-d N` 再列出 N 层以内各目录 |
| `cp [-p] [-r] [-j N] [--skip-existing] <src> <dst>` | 本地与 S3 互拷，或 S3 之间拷贝；可跳过已有目标 |
| `get [-p] [-r] [-j N] [--skip-existing] <src> [dst]` | 下载到本地，省略目标时保存到当前目录；可跳过已有文件 |
| `put [-r] [-j N] [--skip-existing] <src> <dst>` | 上传本地文件或目录内容到 S3；目标是已有目录时放进目录；可跳过已有对象 |
| `mv [-p] [-r] [-j N] <src> <dst>` | 移动：像 `cp` 一样复制，每个文件成功后删除源 |
| `rm [-p] [-r] [--dry-run] [--log FILE] <S3-path>` | 删除文件或目录；`-p` 按原始前缀匹配，`--dry-run` 预览，`--log` 写出逐条结果 |
| `lb <acct>` | 列桶，不受默认桶影响 |
| `mb` / `rb <acct>://bucket` | 创建桶 / 删除空桶（必须写桶名） |
| `web [-addr host:port]` | 启动网页界面 |
| `version` / `-v` | 打印版本号（由发布构建注入） |
| `help [command]` / `<command> --help` | 显示用法、参数和示例 |

```bash
scc lb minio                           # 列桶
scc ls minio:/abc.txt                  # 列出指定文件的大小、修改时间和名称
scc ls -p minio:/reports/202           # 按前缀寻找文件或目录，只展示一层
scc ls -p -r minio:/reports/202         # 展开全部匹配对象，输出完整 key
scc ls -r minio:/reports/ -n 20         # 递归列出前 20 条，输出完整 key
scc ls minio:/reports/ -n 0 |
  awk '$1 == "DIR" { n++ } END { print n + 0 }'  # 统计直接子目录数
scc du -d 1 minio:/reports              # 总大小和对象数，并列出每个子目录
scc stat minio:/reports/q4.pdf          # 对象的类型、ETag 和元数据
scc put -r ./assets minio:/reports/     # 上传目录内容（默认同时传 4 个文件）
scc mv -r minio:/inbox minio:/archive/  # 移动目录
scc get minio:/abc.txt                # 下载到当前目录的 abc.txt
scc get -r minio:/reports/2025 ./out   # 下载指定目录的内容
scc get -p -r minio:/reports/202 ./out # 按前缀下载到 out/2025/... 等路径
scc get -r --skip-existing minio:/reports ./out # 重复下载时跳过已有文件
scc rm -r --dry-run minio:/tmp         # 预览将删除的对象
scc help get                          # 查看命令帮助
```

> [!NOTE]
> `ls`、`get`、`rm` 和以 S3 为源的 `cp` 默认优先选择完整 key 对应的文件，没有同名文件时补 `/` 操作指定目录；文件与目录同名时，用结尾 `/` 指定目录。`-p` 使用原始 S3 prefix，不补 `/`、不优先选择文件；`-r` 只控制是否展开所有目录层级。需要沿用旧版递归前缀匹配时，请使用 `-p -r`。

> [!WARNING]
> `rm -p -r` 会操作所有同前缀对象，执行前可用 `--dry-run` 查看准确范围。`rm -r docs` 则只删除 `docs/`，不会匹配到 `docs-old/`。

下载完成后才替换本地目标文件，传输失败保留原文件并清理临时文件。目录传输默认同时传 4 个文件（`-j N` 调整）；超过 64 MiB 的文件分片上传，超过 5 GiB 的对象分段复制。`get`、`put`、`cp`、`mv` 在终端中显示进度、大小和速度，结束时在 stderr 汇报文件数、总大小及跳过数量；stdout 或 stderr 接了管道、重定向到文件时关闭动态进度。

完整示例、各命令的 prefix 语义、目录与完整 key 的区别、数量统计、`cp -r` 的复制语义与终端输出截断规则见 [命令行说明](docs/cli.md)。

## 配置

账号实际存储在 YAML 配置文件中，也可以直接编辑该文件，命令行和网页修改配置时会保留其中的注释：

```yaml
listen: 127.0.0.1:8080
token: ""
accounts:
    - name: minio
      endpoint: http://127.0.0.1:9000
      region: us-east-1
      access_key: minioadmin
      secret_key: minioadmin
      path_style: true
      default_bucket: data
```

配置文件路径按顺序确定：`$SCC_CONFIG` → `$XDG_CONFIG_HOME/scc/config.yaml` → `~/.config/scc/config.yaml`，前一项一旦设置就不再往后找（文件尚未创建时同样如此，首次保存会写入该路径）。`scc account list` 会输出当前实际使用的路径。请求超时可用 `SCC_TIMEOUT` 调整（默认 60s，`0` 不限时）。字段含义、`env:` 语法与超时细节见 [配置说明](docs/cli.md#配置)。

## 网页界面

`scc web` 通过同一监听端口提供界面与 JSON API：

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/screenshot-dark.png">
  <img src="docs/screenshot-light.png" alt="scc 网页界面：左侧是账号与桶，右侧是目录列表">
</picture>

- 侧栏列出账号和桶，点击 `＋ 添加账户` 可直接新增或更新账号。
- 目录浏览支持面包屑，当前路径写入 URL（`#/account/bucket/prefix`），刷新和前进/后退均可用。
- 上传支持按钮与拖拽并显示进度，另有新建文件夹、下载、复制路径、重命名、删除和桶管理。
- 目录分页加载（每页 200 条），搜索框可过滤已加载项或按前缀直接跳转，列头点击循环切换排序。
- 全程可用键盘操作，支持多选批量下载/删除，窄屏（640px 以下）时侧栏收进抽屉。

> [!WARNING]
> 该服务持有 S3 凭证，默认仅绑定回环地址；未设置 `token` 时只接受以 IP、`localhost` 或监听地址访问的请求，挡住 DNS rebinding。如需暴露到其他网络接口，请先在配置中设置 `token`。

## 文档

| 文档 | 内容 |
| --- | --- |
| [命令行说明](docs/cli.md) | 路径语义、全部命令与示例、配置字段、`env:` 语法、超时 |
| [网页界面说明](docs/web.md) | 界面交互细节、安全提示、Web API |
| [开发说明](docs/development.md) | 目录结构、单元与端到端测试、mock 环境、CI、S3 兼容性、已知限制 |

## 限制

按单用户场景设计：不支持断点续传上传、预签名分享链接、对象版本管理与跨账号拷贝；界面过滤只作用于已加载的项，大批量操作建议使用命令行。清空整个桶有意不提供单条命令，只能按前缀删除。
