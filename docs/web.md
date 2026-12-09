# 网页界面与 Web API

首页见 [README](../README.md)。

## 启动

`scc web` 通过同一监听端口提供界面与 JSON API（默认为 `127.0.0.1:8080`，或使用配置中的 `listen`）。可用 `-addr host:port` 临时覆盖。

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="screenshot-dark.png">
  <img src="screenshot-light.png" alt="scc 网页界面：左侧是账号与桶，右侧是目录列表">
</picture>

## 界面行为

- 侧栏列出账号和桶，点击 `＋ 添加账户` 可直接新增或更新账号。
- 侧栏品牌旁显示当前运行二进制的版本；发布构建中的值与 `scc version` 一致。
- 目录浏览支持面包屑；当前路径会写入 URL（`#/account/bucket/prefix`），刷新和前进/后退均可正常使用。含空路径段的目录（如 `/x/`、`a//b/`）写成 `#/account/bucket?prefix=<编码后的完整前缀>`。
- 上传支持按钮和拖拽操作，并显示进度；此外还支持新建文件夹、下载、重命名、删除以及创建/删除桶。进度条衡量的是传到 scc 的字节，之后 scc 还要把文件整个写入 S3，这段时间进度卡片显示「正在写入 S3」。用搜索框回车跳到一个不完整的前缀（如 `photos/2024-0`）后，上传和新建文件夹都落在该前缀所在的目录（`photos/`）。
- 预览弹窗显示路径、大小和修改时间，并提供 `下载` 和 `新标签打开` 操作。图片、视频/音频（可拖动进度条）、PDF、文本和代码可内联显示，其他类型支持一键下载。
- 目录采用分页加载：每页 200 条，底部的「加载更多」会持续追加内容并显示已加载数量，无需一次性加载完整目录。
- 上传、批量删除、重命名开始时会记下当时的账号、桶和目录，进行中切到别的位置也不会让剩下的请求落到新位置；加载新目录期间仍留在屏幕上的旧行，其按钮也只作用于旧行所在的位置。
- 顶部搜索框一个控件两用：输入即过滤**已加载**的项（底部会说明只在已加载的部分里查找），按回车则把输入当作 S3 前缀直接跳转，不受已加载页数限制。
- 点击表头可循环切换排序状态：升序 → 降序 → 恢复默认顺序（即服务端返回的 key 顺序），不会陷在某个排序里出不来。名称顺序与 `scc ls` 一致（目录在前，组内按 key 字典序）。修改时间按 `2026-11-03 01:42` 显示，悬停可看含秒的完整时间。
- 每行左侧的勾选框支持多选，选择后可批量下载或批量删除；行内操作是图标按钮，悬停或键盘聚焦到该行时出现。
- 行内操作与预览弹窗都提供 `复制路径`，复制的是 `acct://bucket/key`（目录带结尾 `/`），与命令行路径语法一致，可直接粘到终端；不安全的 http 地址上浏览器不给剪贴板权限时，提示里会给出完整路径。
- 全程可用键盘：Tab 走到桶、面包屑和每一行，回车打开，↑/↓ 在行间移动，Delete（或 ⌘⌫）删除当前行（会先确认）。上传按钮是真按钮，回车即可打开文件选择框。桶、目录和面包屑都是真链接，中键或 ⌘ 点击可在新标签打开。
- 预览弹窗里用 ←/→ 或标题栏的箭头切换到上一个/下一个文件，顺序与当前列表（含过滤和排序）一致。
- 窄屏（640px 以下）时侧栏收进左上角的抽屉，面包屑单独占一行。宽度不足 860px 时，大小和修改时间折到文件名下面一行，不再各占一列。
- 上传和批量删除的进度条与操作提示分开显示，提示最多叠放三条，不会把进行中的进度条顶掉。
- 上传与重命名在覆盖前会先向服务端确认目标 key 是否存在，目标不在已加载的页里也不会静默覆盖。账号没有列桶权限时，S3 对不存在的 key 的 HEAD 返回 403，服务端会改用列表确认；确认本身失败时界面会先询问，而不是当作不存在直接覆盖。
- 每个 `/api/` 请求都会将状态码和耗时记录到日志中，便于区分浏览器端和服务端的失败。
- 破坏性操作（删除文件、目录、桶，以及上传或重命名时的覆盖）都会弹出应用内确认框。
- 默认跟随系统的深色 / 浅色主题；手动切换会保留选择，切回系统当前所用的配色则恢复跟随系统。

## 安全

> [!WARNING]
> 该服务持有 S3 凭证，因此默认仅绑定回环地址。如需在其他网络接口上暴露，请先在配置中设置 `token`：此后访问界面需先通过 `?token=...` 完成一次认证（写入 30 天有效的 cookie），或使用 `Authorization: Bearer <token>`。服务不提供按用户划分的权限控制，token 仅作为共享密钥使用。

- 未设置 `token` 时，服务只接受 Host 为 IP 地址、`localhost`（含 `*.localhost`）或监听地址主机名的请求，其余返回 `403`。这挡住 DNS rebinding：恶意网页把自己的域名解析到 127.0.0.1 后，请求的 Host 仍是它的域名。设置了 `token` 后不做这项检查，可以用局域网主机名访问。
- `-addr :8080`、`0.0.0.0:8080` 这类监听所有网卡的地址不算本地；没有 `token` 时启动会打印警告。
- 对象内容由能写桶的人决定，所以 `/raw/` 的响应一律带 `Content-Security-Policy: sandbox`：HTML、SVG、XML 等仍能显示，但没有脚本，也拿不到本站的源。唯一例外是类型能正常解析的 PDF，因为浏览器在 sandbox 文档里不启动 PDF 阅读器；解析不了的 `Content-Type` 按 `application/octet-stream` 发送。
- cookie 使用 `SameSite=Lax`，从别的网站点进来的链接也能保持登录；跨站的非导航请求仍不带 cookie。日志里的 `?token=` 会被替换成 `REDACTED`。

## Web API

界面是这些接口的轻量客户端，因此界面上的操作均可通过脚本完成：

| 方法 | 路径 | 用途 |
| --- | --- | --- |
| `GET` | `/api/accounts` | 账号列表（不含 secret）；`env:` 引用已解析 |
| `POST` | `/api/accounts` | 添加或更新（`replace: true` 表示覆盖；同名账号已存在且未带该字段时返回 `409`） |
| `GET` | `/api/b/{acct}/buckets` | 列桶 |
| `POST` | `/api/b/{acct}/buckets` | 创建桶（`{"name": "..."}`） |
| `DELETE` | `/api/b/{acct}/buckets/{bucket}` | 删除空桶 |
| `GET` | `/api/b/{acct}/objects/{bucket}?prefix=&cursor=&limit=&recursive=1` | 列一层或列前缀；`limit` 默认 200、上限 1000，`recursive=1` 展开所有层级，一页返回一个游标（`next_cursor`） |
| `GET` | `/api/b/{acct}/raw/{bucket}/{key}` | 流式读取对象（支持 `Range`、`?download=1`） |
| `PUT` | `/api/b/{acct}/raw/{bucket}/{key}` | 上传；未带 `Content-Type`（或只给了 `application/octet-stream`）时按 key 的扩展名推断 |
| `DELETE` | `/api/b/{acct}/raw/{bucket}/{key}` | 删除；`?recursive=1`（或以 `/` 结尾的 key）删除目录 `key/` 及其全部内容，不会波及 `key-old/` 这样的同前缀对象。有对象删不掉时返回错误并指出是哪个 |
| `POST` | `/api/b/{acct}/copy` | 服务端拷贝 `{from_bucket, from_key, to_bucket, to_key}`；省略 `to_bucket` 时与 `from_bucket` 相同 |
| `POST` | `/api/b/{acct}/stat` | 批量判断 key 是否存在：`{bucket, keys}` → `{existing}`（最多 200 个） |

POST 请求必须携带 `Content-Type: application/json`，这同时可阻止跨站表单提交。

`{key}` 应整体做 URL 编码，`/` 写成 `%2F`（界面就是这样做的）。原样写 `/` 也能用，但 key 含空路径段、`.` 或 `..` 段（如 `a//b`、`/x`）时，服务会把路径规整后重定向到另一个 key。

列表接口返回 `{prefix, prefixes, objects, truncated, next_cursor}`：`prefixes` 是下一级目录，`objects` 是当前层的对象，最后一页的 `next_cursor` 为空。`objects` 的每一项是 `{key, size, last_modified, etag}`，`size` 为字节数，`last_modified` 是 RFC 3339 时间。所有响应字段都是 snake_case。
