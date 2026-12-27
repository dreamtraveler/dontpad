# Dontpad 内网版

一个 Go 程序提供共享记事本、Markdown 预览和本地存储。网页资源已编入程序。运行时无需安装 Go、Node.js 或数据库服务，也无需联网。

## 内网启动

将对应平台的可执行文件复制到服务器的可写目录，在该目录运行。

**Windows PowerShell**

```powershell
.\dontpad.exe -addr :8080 -db .\data\dontpad.db
```

**Linux（x86-64）**

```sh
chmod +x dontpad-linux-amd64
./dontpad-linux-amd64 -addr :8080 -db ./data/dontpad.db
```

**macOS**

Apple 芯片使用 `dontpad-darwin-arm64`。Intel Mac 将下面的文件名换成 `dontpad-darwin-amd64`。

```sh
chmod +x dontpad-darwin-arm64
./dontpad-darwin-arm64 -addr :8080 -db ./data/dontpad.db
```

服务器本机打开 <http://localhost:8080/>。其他设备将 `localhost` 换成服务器的内网 IP，例如 `http://192.168.1.10:8080/团队/周会`。从内网地址打开页面再复制链接，其他设备就能用该地址访问。

- `-addr` 默认是 `:8080`，监听所有网卡。可指定单个内网地址，如 `-addr 192.168.1.10:8080`。只在本机使用时可设为 `127.0.0.1:8080`。
- `-db` 默认为当前工作目录下的 `dontpad.db`。程序在数据库同级创建 `uploads/`。例如 `-db ./data/dontpad.db` 对应 `./data/uploads/`。每次启动应使用同一数据库路径，只运行一个实例。
- 服务使用 HTTP，无账号、密码和访问权限控制。能访问服务并知道地址的人都可以修改或清空页面。父页可列出子页并打包下载。仅在可信内网开放，避免记录敏感信息。

### Linux 和 macOS 后台启停

将 `daemon.sh` 与对应平台的程序放在同一个可写目录中。如果已在前台运行，请先停止该进程。按系统选择一条命令设置执行权限。

| 平台 | 首次运行前执行 |
| --- | --- |
| macOS（Apple 芯片） | `chmod +x daemon.sh dontpad-darwin-arm64` |
| macOS（Intel） | `chmod +x daemon.sh dontpad-darwin-amd64` |
| Linux（x86-64） | `chmod +x daemon.sh dontpad-linux-amd64` |
| 本机源码构建 | `chmod +x daemon.sh dontpad` |

脚本自动选择当前平台的可执行文件，也支持从源码构建的 `dontpad`。macOS 可直接在终端运行。Linux 需要 Bash 和 `flock`（util-linux）。

```sh
./daemon.sh start
./daemon.sh status
./daemon.sh restart
./daemon.sh stop
```

脚本默认监听 `:8080`，使用脚本所在目录下的 `data/dontpad.db` 和 `data/uploads/`，与上面的前台示例一致。日志追加到同目录的 `dontpad.log`，可用 `tail -f dontpad.log` 查看。停止或重启前，请先确认页面显示“已同步”。

可用环境变量修改监听地址和数据库路径。使用自定义配置时，`start` 和 `restart` 都要带上相同的配置，或在当前终端先执行 `export`。

```sh
export DONTPAD_ADDR=127.0.0.1:9090
export DONTPAD_DB=/srv/dontpad/data/dontpad.db
./daemon.sh start
```

## 使用

- 首页输入名称或点击骰子生成名称。也可以直接打开 `/团队`、`/团队/周会`。首次写入后保存，清空并同步后删除本页正文，保留子页。
- 每页最多 1 MiB UTF-8 文本。停止输入约半秒后自动保存，前台页面每 2 秒检查一次更新。也可按 Ctrl / ⌘ + S。离开前确认显示“已同步”。
- 同时修改时会暂停保存并展示两个版本。请先复制需保留的文字，或关闭对话框整理本地内容，再选择保留哪个版本。无自动合并或历史版本。
- 桌面可切换编辑、分栏和预览，手机可切换编辑与预览。支持 Markdown 表格、代码块、任务清单和删除线。预览禁用原始 HTML，并限制外部图片加载。
- 下载按钮或 `/团队.zip` 可导出本页、子页面和附件。页面路径按大小写区分，附件路径遵循本机文件系统规则。首段 `_`、`uploads` 和页面名的 `.zip` 后缀保留。每段最长 128 字节，完整名称最长 512 字节。

## 上传到子页面

把一个或多个文件拖到顶部“子页面”按钮或展开的侧栏，也可点击侧栏中的上传框选择文件。文件名会保留扩展名。同一位置已有同名页面、目录或附件时会跳过该文件并提示改名。

- **文本**会按原文件名创建普通子页面，支持编辑、自动保存、多人同步和 Markdown 预览。支持 UTF-8 和带 BOM 的 UTF-16，转为 UTF-8 后每页上限 1 MiB。
- **附件**在子页面列表中仅提供下载，保留原文件名和原始字节，每个文件上限 32 MiB。无法识别编码的文件及 `.zip` 文件也按附件处理。

## 附件与静态地址

非文本附件按页面路径存放，数据库只记录附件的原文件名、相对路径和字节数。例如向 `/团队/周会` 上传 `截图.png` 后，文件位于数据库同级的 `uploads/团队/周会/截图.png`。右键复制附件链接即可获得静态地址，也可以在 Markdown 中引用。

```markdown
![周会截图](/uploads/团队/周会/截图.png)
```

服务对 `/uploads/` 提供静态文件访问，支持 GET、HEAD 和分段读取，不列出目录。手动放入该目录的文件也能通过对应网址读取，但不会自动加入子页面列表或 ZIP 导出。请勿在此目录存放私密文件。

本开发版本按空库启动，不迁移旧版内嵌附件。移动新版数据时，请同时保留数据库文件和同级 `uploads/` 目录。

## 从源码构建

需要 Go 1.25 或更新版本。首次构建需要获取 go.mod 中的依赖，可在联网机器上编译后复制可执行文件至内网。

```sh
go test ./...
go build -trimpath -o dontpad .
```

Windows 构建时将输出文件名改为 `dontpad.exe`。
