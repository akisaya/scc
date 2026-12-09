# 命令行与配置

首页见 [README](../README.md)。本文说明账号配置、路径语法、命令行为和大批量操作脚本。

## 文档导航

- [账号管理](#账号管理)：添加、查看和删除账号。
- [路径、key 与 prefix](#路径key-与-prefix)：理解单斜杠、双斜杠、默认桶和 S3 prefix。
- [命令总览](#命令总览)：全部命令及参数。
- [命令说明](#命令说明)：`ls` 的输出与截断、`cat`、`cp`、`get`、`put`、`rm` 的具体行为。
- [统计数量](#统计数量)：用 `ls` 接 `awk` 统计对象和直接子目录。
- [传输进度与覆盖](#传输进度与覆盖)：进度显示、Ctrl-C 清理、`--skip-existing`。
- [桶与网页界面](#桶与网页界面)：`mb`、`rb`、`scc web`。
- [配置](#配置)：配置文件位置、字段和 `env:` 凭证。
- [超时](#超时)：`SCC_TIMEOUT` 与大批量操作如何调整。

## 账号管理

### 添加账号

填写自定义 `endpoint` 时会自动启用 path-style 寻址；AWS 不填 `endpoint`，使用虚拟主机寻址。

```bash
# 自建 MinIO / Ceph
scc account add minio \
  -endpoint http://127.0.0.1:9000 \
  -access-key minioadmin -secret-key minioadmin \
  -default-bucket data

# Cloudflare R2
scc account add r2 \
  -endpoint https://<account-id>.r2.cloudflarestorage.com \
  -access-key env:R2_ACCESS_KEY -secret-key env:R2_SECRET_KEY

# AWS S3
scc account add aws -region ap-northeast-1 \
  -access-key env:AWS_ACCESS_KEY_ID -secret-key env:AWS_SECRET_ACCESS_KEY
```

常用参数：`-endpoint`、`-region`、`-access-key`、`-secret-key`、`-default-bucket`、`-path-style`。

`-access-key` / `-secret-key` 可以写成 `env:NAME`，`scc` 会在使用时从环境变量读取，避免把密钥写入配置文件。

```bash
scc account list          # 列出账号；不会输出 secret
scc account rm <name>     # 删除账号
```

`account list` 还会显示当前实际读取的配置文件路径。`account` 可以简写为 `acct`，例如 `scc acct list`。

账号命令会严格检查参数数量，额外的账号名或路径会报错，且不会修改配置。`account add` 的选项可以放在账号名前后；以 `-` 开头的账号名可以放在 `--` 后面，例如 `scc account rm -- -name`。

对已有账号再次执行 `account add` 就是更新：**没有给出的选项保持原值**。例如只轮换密钥时，endpoint、region、默认桶和 path-style 都不会变：

```bash
scc account add minio -secret-key env:NEW_SECRET   # 只换 secret，其余保持
scc account add minio -region eu-west-1      # 只改 region
```

有两个例外需要知道：

- 新账号的 `-region` 默认是 `us-east-1`，留空的选项就是空。
- `-path-style` 默认跟随 `-endpoint`（有 endpoint 用 path-style，没有则用虚拟主机寻址）。更新时如果给出了 `-endpoint` 而没给 `-path-style`，会按新的 endpoint 重新取默认值；要保留原来的值就显式写出 `-path-style` 或 `-path-style=false`。

`-endpoint` 必须是 `http://` 或 `https://` 开头的完整 URL（AWS 留空），写错会在保存前报错。

## 路径、key 与 prefix

### 路径语法

账号和桶由路径前缀指定，`//` 始终表示桶名：

| 路径 | 含义 |
| --- | --- |
| `acct:` | 账号默认桶的根目录 |
| `acct:/dir/file` | 默认桶内的路径 |
| `acct://bucket/key` | 显式指定桶，始终不受默认桶影响 |

`acct:/`（斜杠后没有路径）与 `acct:` 是同一个位置。未设置默认桶时，单斜杠写法不指向任何桶：`acct:` 和 `acct:/dir/file` 都会报错，只能用 `acct://bucket/key`。列桶用 `scc lb acct`，见 [`lb`](#桶与网页界面)。

Windows 本地绝对路径（如 `C:\data\a.txt` 和 `C:/data/a.txt`）按本地路径处理。Windows 上使用单字母账号的对象路径时，请用 `c://bucket/key` 显式指定桶，以免与盘符路径混淆。

`lb` 使用账号名（也接受 `acct:` 或 `acct://`）。`mb` 和 `rb` 必须使用 `acct://bucket`，避免桶名被默认桶重定向。`account use` 把账号名和桶名分成两个参数，见下一节。

### 默认桶

为账号设置默认桶后，可以用单斜杠路径省略桶名：

```bash
scc acct use minio reports
scc ls minio:/2025/         # 实际读取 reports 桶中的 2025/
scc ls minio://data/logs/   # 仍然可以显式读取 data 桶

scc acct use minio --clear  # 清除默认桶
```

也可以写成路径形式：`scc acct use minio://reports` 设置，`scc acct use minio:` 清除。添加账号时也可以直接用 `-default-bucket` 指定默认桶。

### key、目录与原始 prefix

- **key** 是对象的完整名称，例如 `reports/2025/q3.pdf`。
- **目录前缀**通常以 `/` 结尾，例如 `reports/2025/`。
- **原始 prefix** 是任意字符串，例如 `reports/202`。S3 返回所有以这些字符开头的 key。

S3 没有传统文件夹。列表中的 `DIR` 是 `scc` 根据 `Delimiter=/` 从对象 key 推导出的公共前缀。

`ls`、`get`、`rm` 和以 S3 为源的 `cp` 共用路径规则：默认优先选择精确文件，没有同名文件时补 `/` 选择目录；`-p` 使用原始 prefix；`-r` 控制是否展开所有目录层级。

## 命令总览

```text
scc <command> [args]
```

| 命令 | 作用 |
| --- | --- |
| `account add <name> [flags]` | 添加或更新账号；`account` 可简写为 `acct` |
| `account list` / `account rm <name>` | 列出账号 / 删除账号 |
| `account use <acct> <bucket>` / `account use <acct> --clear` | 设置 / 清除默认桶（也可写 `<acct>://bucket` / `<acct>:`） |
| `ls [-p] [-r] [-n N] <acct>:[/path]` / `<acct>://bucket[/path]` | 列文件或目录；`-p` 按原始 prefix 匹配，`-r` 展开所有层级，`-n` 限制条数 |
| `cat <acct>:/key` / `<acct>://bucket/key` | 把一个对象写到标准输出 |
| `stat <acct>:/key` | 显示一个对象的大小、修改时间、ETag、类型和元数据 |
| `du [-p] [-d N] <S3-path>` | 统计目录、前缀或整个桶的总大小和对象数；`-d N` 再列出 N 层以内各目录 |
| `cp [-p] [-r] [-j N] [--skip-existing] <src> <dst>` | 本地与 S3 互拷，或 S3 之间拷贝；可跳过已有目标 |
| `get [-p] [-r] [-j N] [--skip-existing] <src> [dst]` | 下载到本地；省略目标时使用当前目录 |
| `put [-r] [-j N] [--skip-existing] <src> <dst>` | 上传本地文件或目录内容到 S3 |
| `mv [-p] [-r] [-j N] <src> <dst>` | 移动：像 `cp` 一样复制，每个文件复制成功后删除源 |
| `rm [-p] [-r] [--dry-run] [--log FILE] <S3-path>` | 删除文件或目录；可按前缀匹配、预览、写完整清单 |
| `lb <acct>` | 列出账号下的桶，不受默认桶影响 |
| `mb` / `rb <acct>://bucket` | 创建桶 / 删除空桶 |
| `web [-addr host:port]` | 启动网页界面 |
| `version` | 打印版本号（也可写 `-v`）；发布构建会注入版本信息 |
| `help [command]` / `<command> --help` | 显示命令用法、参数和示例 |

```bash
scc help get
scc rm --help
scc help account add
```

查看帮助不需要读取配置或连接 S3，成功时退出码为 `0`。参数后的 `--` 表示后面的内容按路径参数处理，不再识别选项。

退出码一共四种：`0` 成功；`1` 操作失败（路径不存在、权限不足、传输中断，以及取决于存储内容或配置的情况，比如目录没加 `-r`、账号没有默认桶）；`2` 命令行本身写错了（未知命令、未知选项、参数数量不对），stderr 会提示对应的 `scc help <command>`；`130` 被 Ctrl-C 中断。

出错时 stderr 第一行是 `scc: <原因>`。S3 返回的错误会压缩成 `操作: 错误码: 说明 (HTTP 状态, request ID ...)`，例如 `GetObject: NoSuchKey: The specified key does not exist. (HTTP 404, request ID ...)`；能判断原因时，第二行 `hint:` 给出处理建议。建议只按错误类型和 S3 错误码判断，不会因为路径里恰好有 `timeout`、`certificate` 这样的词而给出错误的提示。

## 命令说明

### `ls`：列文件与目录

`ls` 只列对象，路径必须落在某个桶里。裸账号名、`acct://`，以及未设置默认桶时的 `acct:`（`acct:/` 同义）都不指向桶，`ls` 会报错并提示用 `scc lb acct` 列桶：

```text
$ scc ls minio
scc: expected <account>:[/path] or <account>://bucket[/path], got "minio"; to list buckets, use scc lb minio
$ scc ls minio:          # 未设置默认桶
scc: account "minio" has no default bucket; use minio://<bucket>/, set one with scc account use minio <bucket>, or list buckets with scc lb minio
```

前两种是命令行写错，退出码为 `2`；最后一种取决于配置，退出码为 `1`。设置了默认桶时，`acct:` 就是默认桶的根目录。

不带 `-p` 且路径没有结尾 `/` 时，`ls` 优先匹配完整对象 key。存在同名文件就只列出该文件的大小、修改时间和文件名，带 `-r` 也不会列出名字以它开头的其他对象：

```bash
scc ls minio:/abc.txt
scc ls minio:/reports/README.md
```

没有同名文件时，`ls` 自动补 `/` 并列目录。路径以 `/` 结尾时始终列目录。不带 `-r` 时显示当前目录下的直接文件，以及下一级目录，不列出下一级目录中的对象。输出名称相对于当前目录：

```bash
scc ls minio:/reports/
```

```text
DIR                      models/
DIR                      weights/
12.0M  2026-11-05 10:20  README.md
```

修改时间按本机时区显示（S3 返回的是 UTC），与网页界面一致。

若完整 key 是 `reports/models/run.bin`，在当前目录 `reports/` 下列出时只显示 `models/`。

S3 可以同时存在 `abc.txt` 文件和 `abc.txt/` 目录。`scc ls minio:/abc.txt` 列文件，`scc ls minio:/abc.txt/` 列目录内容。

目录模式要求目录名完整，不做模糊匹配：

```bash
# 没有 reports/cac 文件时查询 reports/cac/，通常没有结果
scc ls minio:/reports/cac

# 目录名完整时正常列出
scc ls minio:/reports/cache/

# 列出父目录可以看到准确名称
scc ls minio:/reports/
```

如果不知道完整目录名，先列父目录。输出中的 `DIR cache/` 给出准确名称。

文件匹配使用 S3 列表接口，无需读取对象内容的权限。省略结尾 `/` 的目录查询会多一次用于判断同名文件的列表请求；显式保留 `/` 可以直接列目录。

`-r` 只控制遍历深度：文件仍然只列该文件，目录则列所有层级的对象，输出保留完整 key。`reports/cache` 和 `reports/cache/` 在没有同名文件时都只列 `reports/cache/` 内的对象：

```bash
scc ls -r minio:/reports/ -n 0
```

```text
12.0M  2026-11-05 10:20  reports/README.md
1.2G   2026-11-04 18:02  reports/models/run.bin
800.0M 2026-11-04 18:05  reports/weights/model.bin
```

显式加 `-p` 后，输入原样作为 S3 `ListObjectsV2` 的 `Prefix`，不补 `/`，也不优先选择同名文件。不带 `-r` 时设置 `Delimiter=/`，更深的匹配对象由 S3 归并成最近一层目录；加 `-r` 时不设置 `Delimiter`，直接列出所有匹配对象：

```bash
scc ls -p minio:/reports/cac          # 可以看到 DIR cache/、DIR cache-old/
scc ls -p -r minio:/reports/cac       # 列出两个目录内的全部匹配对象
scc ls -p minio:/reports/README      # 文件仍显示 README.md，而不是 .md
```

非递归 prefix 模式的名称相对于 prefix 的父目录；递归模式保留完整 key。以 `reports/cache` 为例，四种组合对应：

| 选项 | S3 `Prefix`（默认模式假设没有同名文件） | S3 `Delimiter` |
| --- | --- | --- |
| 无 | `reports/cache/` | `/` |
| `-r` | `reports/cache/` | 不设置 |
| `-p` | `reports/cache` | `/` |
| `-p -r` | `reports/cache` | 不设置 |

旧版 `ls -r` 的任意前缀匹配需要改为 `ls -p -r`。prefix 匹配与 `-n` 的输出数量限制相互独立。

在终端中，`ls` 最多输出 100 条并在 stderr 提示截断；`-n 0` 输出全部，`-n` 不接受负数。通过管道或重定向输出时不会截断。S3 每次最多返回 1000 个 key，`-n` 大于这个数时 `ls` 会继续翻页，直到凑够条数。选项可以写在路径前后：

```bash
scc ls minio:/reports -n 20
scc ls -n 20 minio:/reports
```

普通路径不存在时明确报错并返回非零退出码。真正的空目录（包含仅有 `/` 占位对象的目录）正常返回，在 stderr 提示 `empty directory`；prefix 没有匹配对象时正常返回，在 stderr 提示 `no objects match prefix`。这些提示不写入 stdout，数量统计仍只计算对象行。

### 统计数量

`scc du` 直接给出总大小和对象数，见 [`du`](#du统计大小)。下面是只用 `ls` 和 `awk` 的做法。

S3 没有传统目录，对象数量通常就是文件数量。递归统计指定目录下的全部对象：

```bash
set -o pipefail
scc ls -r minio:/reports/ -n 0 |
awk 'END { print NR + 0 }'
```

`awk` 使用 `NR` 统计 `ls` 输出的对象行；没有对象时仍输出 `0`。`set -o pipefail` 让 `scc` 列举失败时整条管道也返回失败，避免把错误误报为 `0`。

按任意 prefix 统计时，使用 `scc ls -p -r minio:/reports/202 -n 0` 再接同样的 `awk`。

如果存储中存在以 `/` 结尾的目录占位对象，而只想统计非目录对象：

```bash
set -o pipefail
scc ls -r minio:/reports/ -n 0 |
awk 'substr($0, length($0)) != "/" { n++ } END { print n + 0 }'
```

统计 prefix **直接下一层**的目录数量时，不要加 `-r`，只计算 `DIR` 行：

```bash
set -o pipefail
scc ls minio:/reports/ -n 0 |
awk '$1 == "DIR" { n++ } END { print n + 0 }'
```

这条命令只统计 `reports/` 的直接子目录，不会把更深层目录重复计算，也不会把当前层文件计算在内。

### `cp`：复制

```bash
# 上传文件
scc cp ./q4.pdf minio:/reports/

# 上传目录内容
scc cp -r ./assets minio:/reports/

# 下载指定目录的内容
scc cp -r minio:/reports/2025/ ./downloads/reports-2025

# 同账号服务端复制
scc cp minio:/a.txt minio://data/b.txt
```

普通 `cp` 只操作一个精确对象或本地文件，给目录源需要加 `-r`。完整文件源带 `-r` 时仍只复制该文件。目标为 S3 路径且 key 为空或以 `/` 结尾时，会把源文件 basename 拼到目标路径；本地目标是已有目录或以路径分隔符结尾时也一样。例如 `scc cp minio:/reports/q4.pdf ./downloads/` 会写成 `downloads/q4.pdf`。S3 目标没写结尾 `/`、但这个名字已经是一个目录（下面有对象）时，文件同样放进目录，和本地 `cp` 一样：`scc put q4.pdf minio:/reports` 写成 `reports/q4.pdf`，而不是新建一个与目录同名、会把目录在 `ls` 里挡住的对象 `reports`。同名对象已经存在时仍覆盖该对象（与 `ls`、`get`、`rm` 中文件优先的规则一致）；目标名字还不存在时按原样作为 key。源和目标是同一个对象时直接报错，`cp -r` 把目录复制到它自己也一样。同一个桶里，如果目标 key 恰好也是源里的某个 key（比如 `cp -r a a/b` 而 `a/b/` 下已经有文件），也会直接报错：多个文件同时复制，那个 key 可能在被复制走之前就被覆盖了。

以 S3 为源时，`cp` 和 `ls` 使用同样的文件、目录识别规则。`cp -r` 自动给目录源补 `/`，不会匹配到同前缀的其他目录：

```bash
scc cp -r minio:/reports/cache ./cache  # 只复制 reports/cache/ 内的内容
```

`cp -r` 复制的是目录的**内容**，源路径末尾的 `/` 不改变是否包含源目录名。例如：

```bash
scc cp -r minio:/reports/2025/ ./out
```

会得到 `./out/<reports/2025/ 内的相对 key>`。上传本地目录时不会查询 S3 prefix；`scc` 遍历本地文件系统，并把文件写到目标 S3 路径下。

需要按原始 S3 prefix 匹配源对象时，显式加 `-p`。`cp -p` 只复制直接匹配到的对象，子目录需要加 `-r` 才展开。目标按目录处理，对象名称相对于 prefix 的父目录保留完整路径：

```bash
scc cp -p minio:/reports/README ./out/  # reports/README.md -> out/README.md
scc cp -p -r minio:/reports/cac ./out/  # reports/cache/a.txt -> out/cache/a.txt
                                      # reports/cache-old/b.txt -> out/cache-old/b.txt
scc cp -p -r minio:/reports/cac minio:/backup/
                                      # 同样得到 backup/cache/a.txt 等 key
```

旧版 `cp -r` 的原始 prefix 匹配需要显式加 `-p`；prefix 模式按父目录保留名称，避免把部分文件名裁掉。`-p` 仅接受 S3 源，本地源请使用普通 `cp` 或 `cp -r`。目录复制跳过以 `/` 结尾的占位对象。

S3 可以同时存在同名文件与目录，本地文件系统不能。prefix 下载遇到 `abc.txt` 与 `abc.txt/child.txt` 这样的路径冲突时，会在下载前报错。

超过 5 GiB 的对象无法用一次 CopyObject 复制，`cp` 会先 HEAD 源对象，再按 512 MiB 一段用 UploadPartCopy 分段复制，Content-Type、Cache-Control 等头和用户元数据会带过去，对象标签不会。

跨账号复制不受支持，需要先下载再上传。

### `get`：下载到本地

```bash
scc get minio:/reports/q4.pdf                   # 保存为当前目录的 q4.pdf
scc get minio:/reports/q4.pdf ./downloads/      # 保存为 downloads/q4.pdf
scc get minio:/reports/q4.pdf ./renamed.pdf     # 指定本地文件名
scc get -r minio:/reports/2025 ./out            # 下载目录内容到 out/
scc get -p minio:/reports/README ./out          # 下载直接匹配的文件
scc get -p -r minio:/reports/202 ./out          # 下载所有层级的前缀匹配对象
scc get -r minio://data/ ./backup              # 下载整个桶的内容
scc get -r minio: ./backup                    # 下载默认桶的内容
```

`get` 复用 `cp` 的 S3 到本地下载逻辑，源必须是 S3 路径，目标必须是本地路径；省略目标时使用当前目录 `.`。文件、目录、`-p`、`-r`、目标命名及下载前路径冲突检查都与 `cp` 相同，选项可以写在路径前后。普通下载使用源文件名，给目录源需要加 `-r`；递归下载复制目录内容。

### `put`：上传到 S3

```bash
scc put ./abc.txt minio:/docs/                 # 保存为 docs/abc.txt
scc put ./abc.txt minio:/renamed.txt           # 指定目标 key
scc put -r ./assets minio:/backup              # 上传目录内容到 backup/
scc put -r --skip-existing ./assets minio:/backup/
```

`put` 复用 `cp` 的本地到 S3 上传逻辑，源必须是本地路径，目标必须是 S3 路径。目录源需要 `-r`，递归上传复制目录内容；单文件源带 `-r` 时仍只上传该文件。目标 key 为空或以 `/` 结尾时保留源文件名，目标是已有目录时放进该目录（规则同 `cp`）。支持 `--skip-existing`、进度、传输摘要，以及 `put --help` 和 `scc help put`。选项可以写在路径前后。

超过 64 MiB 的文件分片上传：每片 16 MiB（文件很大时自动加大，保证不超过 10000 片），一个文件同时传 4 片。上传失败或被 Ctrl-C 中断时，会发 `AbortMultipartUpload` 清掉已传的分片；清理也失败时，错误信息里会给出 upload ID，这些分片会一直占用存储，直到被手动中止或被桶的生命周期规则清掉。

上传文件符号链接时使用目标文件的完整内容和实际大小。入口路径可以是目录符号链接；目录内部的子目录符号链接会跳过并提示，不会循环遍历。悬空链接或非普通文件会在上传前报错。这些规则同样适用于 `cp` 的本地上传。

### 并发

`cp -r`、`get -r`、`put -r` 和 `mv -r` 默认同时传 4 个文件，用 `-j N` 调整，`-j 1` 恢复逐个传输。`-j` 大于 1 时，stdout 里的 `源 -> 目标` 按完成顺序输出，不一定是 key 的顺序。

### 传输进度与覆盖

`get`、`put`、`cp` 和 `mv` 在终端中显示当前文件、完成数量、已传输大小、百分比和速度；同时有多个文件在传时，进度行改为显示整体的已传大小、百分比和速度，以及最早开始的那个文件名和其余在传的个数。S3 内的服务端复制只显示文件数量和当前对象，不推测字节进度。动态进度写入 stderr，stdout 或 stderr 任一不是终端（接了管道或重定向到文件）时自动关闭。路径比终端宽时会从开头截断，保留末尾的文件名，不会折行残影。

按 Ctrl-C 会取消当前传输并清理未完成的 `.scc-download-*.part` 临时文件，已经下载完的文件保留，退出码为 `130`；连按两次会立即退出。

结束时在 stderr 汇报成功文件数、总大小和跳过数量，例如 `downloaded 12 file(s), 8.2M; skipped 3`；还没传完任何文件就失败时只报错误，不输出全为 0 的摘要。成功的源和目标映射仍写入 stdout。prefix 仅匹配到子目录而没有直接文件时，会提示使用 `-r`；递归下载一个空目录时提示 `empty directory`。

递归传输中途失败时，不再开始新的文件，已经在传的文件会传完；错误会指出第一个失败的文件，以及还有多少个文件没有开始，其余同时失败的文件逐条写在 stderr。macOS（默认）和 Windows 的文件系统不区分大小写，`A.txt` 和 `a.txt` 在本地是同一个文件；递归下载遇到这种只差大小写的 key 时，会在下载前报冲突，不会让后一个悄悄覆盖前一个。

本地下载先写入目标目录中的临时文件，完整接收、检查长度并关闭文件后再替换最终文件；失败时保留已有目标并清理临时文件。替换已有普通文件时保留它的权限，新文件默认仅当前用户可读写。

默认允许覆盖已有目标。`--skip-existing` 在传输前检查目标，已有文件或对象会被跳过，并计入跳过数量。下载、上传和 S3 内复制均支持这个选项：

本地下载在最终保存时也以原子方式拒绝覆盖，因此传输期间新出现的目标仍会保留并计入跳过数量。此模式要求目标文件系统支持同目录硬链接；不支持时明确报错，不会退回可能覆盖目标的保存方式。

```bash
scc get -r --skip-existing minio:/reports ./out
scc cp -r --skip-existing ./assets minio:/assets/
scc cp -r --skip-existing minio:/reports minio:/backup/
```

### `mv`：移动

```bash
scc mv minio:/draft.txt minio:/docs/final.txt   # S3 内改名
scc mv -r minio:/inbox minio:/archive/2026      # 移动整个目录
scc mv -r ./export minio:/uploads/              # 上传后删除本地文件
scc mv -r minio:/reports/2025 ./out             # 下载后删除 S3 上的对象
```

`mv` 的源、目标、`-p`、`-r`、`-j` 和目标命名规则都与 `cp` 相同，只是每个文件复制成功后马上删除它的源。S3 没有改名操作，S3 内的移动就是一次服务端复制加一次删除。删除源在 Ctrl-C 之后也会完成，所以中断时每个文件要么已经移走，要么还在原处；删除源失败时，这个文件算失败，错误写成 `copied to ... but could not delete the source`，两边各有一份。

- 目录里以 `/` 结尾的占位对象在所有文件移完之后再处理：S3 内移动时复制到新位置再删除，下载到本地时变成空目录再删除，空目录因此不会丢。
- 从本地移到 S3 时，所有文件都传完后，从深到浅删除已经变空的本地目录；里面还有东西（比如没有跟随的目录符号链接）的目录会保留。源本身是目录符号链接时，只删其中的文件，不删链接指向的目录。
- 目标和源重叠（目标 key 也是源里的 key）时直接报错，规则同 `cp`。
- 不支持 `--skip-existing`，也不支持跨账号移动。

### `rm`：删除

普通 `rm` 优先选择精确文件；目录源需要 `-r`。带 `-r` 的精确文件仍然只删除该文件：

```bash
scc rm minio:/reports/q3.pdf
```

`rm -r` 自动为目录补 `/`，只删除指定目录内的对象和占位对象。文件与目录同名时，用结尾 `/` 明确选择目录：

```bash
# 只删除 reports/ 内的对象，不会匹配 reports-old/
scc rm -r minio:/reports

# 先查看实际选择的对象，不执行删除
scc rm -r --dry-run minio:/reports

# 只有显式 -p 才匹配 reports/、reports-old/、reports2/ 等全部同前缀对象
scc rm -p -r --dry-run minio:/reports
```

`rm -p` 只删除直接匹配的对象，`rm -p -r` 删除所有层级的匹配对象。`--dry-run` 与实际删除共用对象选择逻辑，会列出每个完整路径，并汇报对象数和总大小；预览不会发送删除请求。旧版原始前缀删除需要改用 `-p -r`。所有模式都拒绝空前缀删除整个桶。

删除请求每批最多 1000 个对象。部分失败时返回非零退出码，报告已成功删除的数量及失败对象；普通路径不存在时明确报错，prefix 无匹配时正常返回并提示。实际删除时 stderr 只输出一行摘要（数量、大小和失败数）和最多 20 条失败对象明细（含错误码），不再逐条打印已删对象；需要完整清单时用 `--log FILE`，它会把每个选中的对象逐行写入文件，行首是结果：`deleted`（已删除）、`failed`（服务端拒绝，附错误码）、`unconfirmed`（请求没有拿到应答就结束了，比如被 Ctrl-C 打断或超时，这些对象可能已经删掉了）、`not-attempted`（前一批失败后没有再发送）。日志文件在删除之前打开，路径写不进去时直接报错，不会删除任何对象；普通文件在写入前就改成 0600，`/dev/stdout` 这类设备保持原有权限。出现 `unconfirmed` 时 stderr 摘要会单独提示，可以用 `--dry-run` 看还剩哪些对象。删除时 stdout 不输出内容，摘要只在 stderr。

### `cat`：读取对象

`cat` 精确读取一个完整 key，并把内容写到标准输出：

```bash
scc cat minio:/reports/q3.pdf > q3.pdf
```

`cat` 不支持 prefix、目录或 `-r`；路径必须对应一个完整对象 key。路径不存在时报 `path ... does not exist`，指向目录时提示改用 `scc ls`。

### `stat`：对象详情

```bash
scc stat minio:/reports/q4.pdf
```

```text
Path:          minio://data/reports/q4.pdf
Size:          120.0M (125829120 bytes)
Last modified: 2026-11-05 10:20:31 +0800
ETag:          "9b2cf535f27731c974343645a3985328-8"
Content-Type:  application/pdf
Metadata:
  owner: alice
```

`stat` 用一次 HEAD 读取对象信息，需要读对象的权限。Storage class、Version ID、Cache-Control、Content-Encoding、Content-Disposition 只在服务端返回了才显示，用户元数据（`x-amz-meta-*`）按名称排序列在最后。ETag 以 `-N` 结尾表示对象是分 N 片上传的，这时它不是文件的 MD5。路径是目录时提示改用 `scc ls` 或 `scc du`。

### `du`：统计大小

```bash
scc du minio:/reports
scc du -d 1 minio://data/
scc du -p minio:/logs/2026-
```

```text
SIZE    OBJECTS  PATH
1.2G    3456     models/
40.0M   12       weights/
1.3G    3470     minio://data/
```

`du` 和 `ls` 一样识别文件、目录和 `-p` 前缀，递归列出路径下的所有对象，边列边累加，内存占用和对象数量无关。以 `/` 结尾的占位对象不计入对象数。默认只输出最后的总计一行；`-d N` 再为 N 层以内的每个目录输出一行（大小包含子目录），目录名相对于所列的路径，只有占位对象的空目录显示为 `0B 0`。路径是一个文件时输出它自己的大小。终端里统计过程中 stderr 会显示已经数到的对象数和大小。

## 桶与网页界面

```bash
scc lb minio                         # 列桶
scc mb minio://new-bucket            # 创建桶
scc rb minio://empty-bucket          # 删除空桶
scc web -addr 127.0.0.1:8080         # 启动网页界面
```

`lb` 每行输出一个桶名，不受默认桶影响。`mb` 和 `rb` 始终要求显式写出 `acct://bucket`。AWS 在 us-east-1 以外的区域要求建桶请求带上区域；`mb` 在服务端这样要求时，会用账号的 `-region` 重发一次。其他 S3 服务不会收到这个字段。网页界面的监听地址和认证设置见[配置](#配置)。

## 配置

通过 `account` 命令添加的账号保存在 YAML 配置文件中。也可以直接修改该文件：命令行和网页修改配置时保留文件里的注释（删掉的账号连同它的注释一起去掉），并先写临时文件再整体替换，中途失败不会留下写了一半的文件。配置文件是符号链接时写入链接指向的文件。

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
    - name: r2
      endpoint: https://<account-id>.r2.cloudflarestorage.com
      region: auto
      access_key: env:R2_ACCESS_KEY
      secret_key: env:R2_SECRET_KEY
      path_style: true
```

| 字段 | 说明 |
| --- | --- |
| `listen` | 网页界面的监听地址，默认 `127.0.0.1:8080` |
| `token` | 共享密钥；非空时访问网页需先认证 |
| `name` | 账号名，即命令中的 `acct` |
| `endpoint` | S3 端点；AWS 可留空 |
| `region` | 区域；未指定时为 `us-east-1` |
| `access_key` / `secret_key` | 凭证，可写成 `env:NAME` |
| `path_style` | 是否使用 path-style 寻址；MinIO、Ceph 等网关通常需要 `true` |
| `default_bucket` | 默认桶，使 `acct:/path` 可以直接定位 |

配置文件路径按以下顺序确定，前一项一旦设置就不再往后找：

1. `$SCC_CONFIG`：完整文件路径。
2. `$XDG_CONFIG_HOME/scc/config.yaml`
3. `~/.config/scc/config.yaml`；macOS 和 Linux 一致。

环境变量指向的文件还不存在也没关系：这个路径就是配置文件的路径，首次保存会创建它。

`scc account list` 会输出当前实际使用的路径。任何字符串值（包括 `listen` 和 `token`）都可以写成 `env:NAME`，使用时从环境变量读取；引用的环境变量没有设置时会直接报错，并指出是哪个字段引用了哪个变量，而不是悄悄当成空值。`token` 引用的变量设置了但为空时同样报错，因为空 token 等于关闭认证。

### 超时

每个请求发出后最多等待服务端 `60s` 开始应答，超过即报错，避免端点 accepting 连接后不应答时命令一直挂着。这个限制只作用于"等待应答头"，不会打断正在传输的大文件。用环境变量 `SCC_TIMEOUT` 调整，支持 `30s`、`2m` 这样的时长或纯数字秒数，`0` 表示不限时：

```bash
SCC_TIMEOUT=10s scc ls minio:/          # 内网低延迟环境
SCC_TIMEOUT=0 scc get -r minio:/ ./out  # 经高延迟网关访问，不限时
```

服务端复制（`cp` 两端都是 S3）和 `rm` 的批量删除，要等服务端把整个操作做完才拿到应答。几十 GB 的 `CopyObject` 或上千个对象的删除可能超过 60s，这时把 `SCC_TIMEOUT` 调大即可，例如 `SCC_TIMEOUT=10m scc cp minio://a/big.bin minio://b/big.bin`。否则命令会以超时结束，而服务端可能已经把操作做完了。

`scc web` 使用同一套设置。

> [!NOTE]
> 没有数据库，也没有常驻服务：配置文件是唯一状态来源。`account add` 和网页表单修改同一个文件，CLI 与网页读取的也是同一个文件，因此不会出现状态不一致。
