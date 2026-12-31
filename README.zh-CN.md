# LanInput

[English](README.md) | 简体中文

局域网跨平台输入控制工具：在 macOS 上捕获键盘、鼠标和触控板事件，通过 TLS 1.3 加密连接发送到同网段的 Windows 电脑并注入键鼠输入。Windows 端既可以前台交互模式运行（开发测试），也可以安装为 `LocalSystem` Windows 服务，在系统启动后、用户登录前开始监听并由活动会话中的助手进程注入输入。

- 架构、开源项目调研、组件许可证与选型边界：见 [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md)
- macOS 端：MyGo 桌面应用（Go + 系统 WebView + 自动生成的 TypeScript 客户端），目录为仓库根目录和 `src/`
- Windows 端：纯 Go 单二进制 `cmd/lan-input-service`（服务、会话助手、管理 CLI、前台交互模式）

> 范围限制先说清楚：本项目不传屏幕画面（剪贴板仅同步纯文本），不支持 `Ctrl+Alt+Delete`（SAS），也无法保证在所有 Windows 版本或强化安全策略下都能向 Winlogon/UAC 安全桌面注入。详见架构文档第 6 节。

## 界面截图

**已连接 — 设备名册、状态、控制台与活动记录**

![LanInput 主界面](docs/screenshots/dashboard.jpg)

**配对校验 — 6 位验证码与对端证书指纹**

![配对校验弹窗](docs/screenshots/pairing.jpg)

## 仓库结构与关键文件

| 路径 | 说明 |
|---|---|
| `docs/ARCHITECTURE.md` | 技术调研、许可证选型表、GPL/AGPL 边界、协议、安全设计与 Winlogon 可行性评估 |
| `docs/E2E-VERIFICATION.md` | 真机 Mac↔Windows 验证清单（配对、心跳重连、输入注入、服务/交互模式切换） |
| `docs/screenshots/` | 界面截图（`dashboard.jpg`、`pairing.jpg`） |
| `main.go`、`controller.go` | macOS MyGo 应用入口（含托盘菜单与全局热键）和绑定给前端的 `LanInput` 控制器（`//go:build darwin`） |
| `main_other.go` | 非 macOS 平台的占位入口，仅保证 `go build ./...` 可跨平台编译 |
| `controller_test.go` | 控制器单元测试与端到端集成测试（真实 `receiver.Server` + 记录型注入器） |
| `index.html`、`src/main.ts`、`src/style.css`、`src/mygo.ts` | 前端页面、交互与样式；`src/mygo.ts` 由 `mygo generate` 自动生成 |
| `mygo.config.ts`、`package.json`、`vite.config.ts`、`tsconfig.json` | MyGo 与 Vite/Bun 构建配置 |
| `resources/icon.png`、`resources/tray.png` | 应用图标与 macOS 模板托盘图标 |
| `cmd/lan-input-service/main_windows.go` | Windows 单二进制入口：`install`/`uninstall`/`start`/`stop`/`status`/`ctl`/`pair`/`interactive`/`agent` |
| `cmd/lan-input-service/main_other.go` | 非 Windows 平台占位入口 |
| `cmd/lan-input-tray/` | Windows 托盘伴侣入口（普通用户权限 GUI：连接状态、配对审批、暂停/恢复与允许配对开关） |
| `scripts/build-windows.sh`、`scripts/build-windows.ps1` | 统一 Windows 构建脚本（macOS/Linux 交叉编译与 Windows 本机 PowerShell）：构建 service 与 tray 的 amd64/arm64 版本，托盘固定为 GUI 子系统 2 并校验 PE `Subsystem` |
| `internal/companion/` | 托盘伴侣的状态控制器、本地伴随管道客户端与 Win32 托盘/窗口实现 |
| `internal/protocol/` | 帧格式、控制消息 JSON、输入事件二进制编码、Key/Mods/Button 枚举 |
| `internal/identity/` | Ed25519 身份、设备 ID、公钥指纹、自签 X.509 证书、TLS 1.3 配置 |
| `internal/secure/` | 证书固定校验、配对 SAS 验证码派生、nonce/ID 生成 |
| `internal/trust/` | `peers.json` 信任列表，原子写入，权限 0600 |
| `internal/discovery/` | `grandcat/zeroconf` 封装，注册与浏览 `_laninput._tcp.local.` |
| `internal/logging/` | 线程安全滚动日志（5 MiB 轮转）与 UI 行回调 |
| `internal/receiver/` | TLS 监听、单活动会话、配对状态机、心跳与输入顺序投递 |
| `internal/sender/` | 发起配对、带固定指纹的拨号、心跳、RTT、输入发送与读循环 |
| `internal/capture/` | macOS cgo：CGEventTap、权限检测/申请、光标锁定与隐藏 |
| `internal/wininject/` | Windows 注入器：锁定注入线程、切换输入桌面、`SendInput`、键位映射与 `ReleaseAll` |
| `internal/service/` | Windows 服务安装/卸载、会话监督、助手启动、命名管道 IPC（管理控制 + 按用户 ACL 的本地配对通道）、`ctl`/`pair` 客户端、前台交互模式 |

## 环境要求

- 通用：Go 1.27+（本机验证版本 1.27.5）；同网段的 macOS 与 Windows 电脑；允许局域网多播（mDNS）或手动填写地址
- macOS 构建还需要：
  - Xcode Command Line Tools（cgo 调用 CoreGraphics/ApplicationServices 系统框架）
  - Bun 1.5+（本机验证版本 1.5.0）
  - MyGo CLI v1.0.0-beta.17：
    ```bash
    go install github.com/egoist/mygo/cmd/mygo@v1.0.0-beta.17
    export PATH="$(go env GOPATH)/bin:$PATH"
    mygo doctor
    ```
  - 注意：MyGo CLI 默认 `CGO_ENABLED=0`。本项目的 macOS 真实捕获依赖 cgo，执行 `mygo build` 与 `go test` 时必须显式设置 `CGO_ENABLED=1`，否则 `internal/capture` 会编译为 stub，应用无法监听键鼠；`mygo generate` 建议同样带上 `CGO_ENABLED=1`。
- Windows 端只需要 Go 1.27+ 交叉编译或本机编译，不依赖 cgo、Bun 或 Node。
- 网络端口：TCP `42051`（配对、控制、输入），UDP `5353`（mDNS，可选）。

## 双端快速流程

1. 在 Windows 上启动接收端（前台交互模式或安装服务）。
2. 在 macOS 上启动 LanInput，授予「辅助功能」和「输入监控」权限。
3. macOS 设备名册中会出现自动发现的接收端，也可以手动输入 `IP` 或 `IP:42051` 添加。
4. 在 macOS 点击「配对」，两端显示同一个 6 位验证码：
   - macOS 端点击「一致，确认配对」；
   - Windows 交互模式在控制台输入 `y`；服务模式下由当前登录的桌面用户直接执行 `lan-input-service.exe pair list` 查看验证码并 `pair approve <request-id>`（无需管理员），也可由管理员用 `ctl pairings` / `ctl approve <request-id>`；
   - 120 秒内双方都确认才会写入信任列表并自动连接。
5. 连接后点击「开始远程控制」（或按 `Ctrl+Option+Space`），macOS 光标被锁定/隐藏，键鼠输入转发到 Windows。
6. 再次按 `Ctrl+Option+Space`、在界面点击停止，或按 `Ctrl+Option+Esc` 紧急释放。

## macOS 发送端

### 安装依赖与构建

```bash
cd LanInput
export PATH="/opt/homebrew/bin:$(go env GOPATH)/bin:$PATH"

bun install
# 修改 controller.go 中暴露给前端的方法或类型后，需要重新生成 src/mygo.ts
CGO_ENABLED=1 mygo generate
bun run typecheck
CGO_ENABLED=1 mygo build
```

构建产物：

- `build/darwin-arm64/LanInput.app`（Apple Silicon；Intel 机器为对应平台目录）
- `build/darwin-arm64/laninput-0.1.0-arm64.dmg`

`mygo build` 会自动执行 `bun run build:web`（即 `tsc --noEmit && vite build`）并把 `dist/` 嵌入应用。单独验证前端：

```bash
bun run typecheck
bun run build:web
```

### 运行

```bash
open build/darwin-arm64/LanInput.app
# 或直接运行二进制，并把数据目录改到临时目录（方便测试，不污染真实配置）
LANINPUT_DATA_DIR=/tmp/laninput-dev build/darwin-arm64/LanInput.app/Contents/MacOS/LanInput
```

开发模式（热重载，由 MyGo 提供）：

```bash
CGO_ENABLED=1 mygo dev
```

说明：`mygo dev` 生成的是 `LanInput Dev`，bundle id 为 `app.laninput.sender.dev`，macOS 权限需要单独授予；正式构建的 bundle id 是 `app.laninput.sender`。

### 数据目录

默认：`~/Library/Application Support/LanInput`（即 `os.UserConfigDir()/LanInput`），目录权限 `0700`、文件权限 `0600`；可用环境变量 `LANINPUT_DATA_DIR` 覆盖。

| 文件 | 内容 |
|---|---|
| `identity.json` | 身份公开元数据（设备 ID、名称、密钥存储方式）；Ed25519 私钥保存在 macOS 钥匙串 / Windows DPAPI |
| `peers.json` | 已信任接收端（公钥指纹、设备 ID、名称、端点、配对时间） |
| `manual.json` | 手动添加的接收端地址 |
| `sender.log` | 滚动日志（同时显示在界面「活动记录」中） |

Ed25519 身份私钥种子保存在 macOS 登录钥匙串（service `app.laninput.identity`），`identity.json` 只保存公开元数据。旧版含明文 `privateKey` 的 `identity.json` 会在首次加载时自动迁移，设备 ID 与指纹保持不变。Windows 端用 DPAPI 将种子加密后写入 `identity.json` 的 `protectedKey`。系统安全存储不可用或加密入库失败（例如钥匙串锁定）时，加载/保存直接报错返回，绝不回退写入明文私钥；只有显式设置 `LANINPUT_IDENTITY_KEY_STORE=file` 才使用 0600 明文文件格式。

### macOS 权限授权

应用通过 CGEventTap 拦截键鼠事件并锁定/隐藏光标，需要两项 TCC 权限：

1. **辅助功能（Accessibility）**：点击应用内「去授权」，或打开「系统设置 → 隐私与安全性 → 辅助功能」，打开 LanInput 开关。
2. **输入监控（Input Monitoring）**：点击应用内「去授权」，或打开「系统设置 → 隐私与安全性 → 输入监控」，打开 LanInput 开关；部分系统需要重启应用后生效。
3. 两项都授权后，顶栏权限指示变为 `granted`，权限横幅消失。窗口重新获得焦点时应用会自动重新检测权限。
4. 首次访问局域网时，macOS 可能弹出「本地网络」权限请求，请允许；若拒绝，mDNS 自动发现会失败，但手动填写 `IP:42051` 仍可使用。

开发构建使用临时签名（ad hoc 或本机开发证书）。如果重建后权限看起来已勾选但仍不生效，重置对应条目后重新授权：

```bash
tccutil reset Accessibility app.laninput.sender
tccutil reset ListenEvent app.laninput.sender
# 如果使用 mygo dev：
tccutil reset Accessibility app.laninput.sender.dev
tccutil reset ListenEvent app.laninput.sender.dev
```

### 使用说明

- **关闭窗口**：隐藏到菜单栏托盘，不退出应用；从托盘菜单选择「退出 LanInput」彻底退出并释放捕获。
- **全局热键**：默认 `Ctrl+Option+Space` 切换远程控制，`Ctrl+Option+Esc` 在控制中紧急释放（也可在捕获事件流中识别并释放；按住不放的自动重复只触发一次）。任意前台 App 下以及窗口关闭隐藏到托盘后都能触发：发送端运行会话级 `CGEventTap` 监听（`internal/hotkey`），只匹配配置的组合键并仅吞掉匹配到的按下事件，同时保留 Carbon `RegisterEventHotKey` 作为第二条免权限路径。该监听需要辅助功能权限（无辅助功能时退化为仅监听模式，需要输入监控权限），使默认组合键即使与 macOS「选择上一个输入法」的 `Ctrl+Option+Space` 冲突也能生效；`sender.log` 会记录 `global hotkey watcher active (CGEventTap active|listen-only)`。当其他 App 开启 macOS 安全键盘输入（终端「安全键盘输入」、密码输入框、部分密码管理器）时，macOS 会拦截所有按键，热键与捕获都会暂停；`sender.log` 会在该状态开启和关闭时记录日志。可在控制台快捷键栏点击「自定义」修改切换键与可选的全局释放键（释放键留空则禁用）；配置持久化在 `<数据目录>/shortcuts.json`，保存后立即重新注册，冲突时自动回滚。托盘与界面共用同一状态。
- **设备名册**：合并 mDNS 发现、手动地址和信任列表。已信任设备离线时仍保留；未配对设备显示「配对」；已连接设备显示「断开」；「移除」对已信任设备需要二次确认（3.2 秒内再点一次）并同时断开连接、删除信任。
- **键位映射**：可打印字符通过 Unicode 文本注入（`KEYEVENTF_UNICODE`）；`Command` 与 `Control` 都映射为 Windows `Ctrl`（修饰键引用计数），`Option` 映射 `Alt`，`Shift` 映射 `Shift`；非 ANSI 布局、输入法组合、死键、旋转手势不保证；触控板捏合缩放会映射为 Ctrl+滚轮。
- **断线重连**：会话中断后按 0.5s、1s、2s、4s、5s 封顶退避重连；重连成功不会自动恢复远程控制，需要再次点击开始，避免意外接管。
- **剪贴板同步**：连接建立后自动开启，无需任何操作——在任一端复制纯文本（`Cmd+C` / `Ctrl+C`），约 0.4 秒内同步到对端，直接粘贴即可，会话期间双向实时。仅同步纯文本（图片/文件不同步，单条上限 64 KiB）；控制中需要在 Mac 本地选中复制时，按切换热键 `Ctrl+Option+Space` 释放捕获（会话不断开，剪贴板照常同步），复制完再按一次恢复控制。
- **致命错误**：对端指纹不匹配或返回 `untrusted device` 时停止重连并显示错误，需要移除后重新配对。

## Windows 接收端

### 构建

用仓库内的构建脚本生成两个 Windows 可执行文件。脚本为各目标固定 PE 子系统：`lan-input-service.exe` 是控制台程序（子系统 3），`lan-input-tray.exe` 是 GUI 程序（子系统 2，`-ldflags "-s -w -H=windowsgui"`），因此双击托盘或开机自启都不会弹出黑色终端窗口。构建后脚本会读取每个产物的 PE `Subsystem` 字段校验，子系统不对就直接失败。

在 macOS 或 Linux 上交叉编译（无需 cgo）：

```bash
./scripts/build-windows.sh          # amd64 + arm64 -> build/windows/
./scripts/build-windows.sh amd64    # 只构建单一架构
```

在 Windows 本机使用 PowerShell（Go 1.27+）：

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\build-windows.ps1
# 只构建单一架构：
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\build-windows.ps1 -Arch amd64
```

两个脚本都会把 `lan-input-service-<arch>.exe` 与 `lan-input-tray-<arch>.exe`（`amd64`、`arm64`）输出到 `build/windows/`（shell 脚本第二个参数或 PowerShell 的 `-OutDir` 可修改输出目录）。不要用裸 `go build` 构建托盘：不加 `-H=windowsgui` 时 PE 子系统为 3（控制台），托盘启动时会弹出黑色终端窗口。

请把 `lan-input-service.exe` 与 `lan-input-tray.exe` 放在同一目录：`install` 会配置服务可执行文件旁边的托盘可执行文件。

二进制未做代码签名；从网络复制到 Windows 后可能触发 SmartScreen「已保护你的电脑」，选择「更多信息 → 仍要运行」即可。

### 方式 A：前台交互模式（开发测试）

在普通命令提示符或 PowerShell 中运行（接收普通桌面应用输入不需要管理员权限）：

```powershell
.\lan-input-service.exe interactive
```

可用参数：

| 参数 | 默认值 | 说明 |
|---|---|---|
| `-host` | `0.0.0.0` | 监听地址 |
| `-port` | `0` 表示默认 42051；`-1` 表示临时端口 | TCP 监听端口；实际端口用于 mDNS 注册 |
| `-allow-pairing` | `true` | 是否接受新的配对请求 |
| `-meta-as-ctrl` | `true` | 是否把 macOS Command 映射为 Windows Ctrl |
| `-data-dir` | `%LOCALAPPDATA%\LanInput\interactive` | 身份、信任列表与日志目录 |
| `-log` | `<data-dir>\interactive.log` | 日志文件路径 |

行为说明：

- 启动后打印设备名、指纹、监听地址、数据目录与日志路径，并按 Ctrl+C 退出。
- 收到配对请求时在控制台打印 6 位验证码，输入 `y` 或 `yes` 批准，其他输入或超时即拒绝。
- **限制**：交互模式以当前用户完整性运行，只能注入普通桌面窗口，无法向登录界面、锁屏或 UAC 安全桌面注入；需要登录前控制请安装服务模式。交互模式与服务的信任列表、身份密钥位于不同数据目录，互不通用。

### 方式 B：Windows 服务模式（SYSTEM，登录前可用）

先把 `lan-input-service.exe` 和 `lan-input-tray.exe` 放到稳定路径（例如 `C:\Program Files\LanInput\`），因为安装时登记的是当前 exe 的绝对路径。在**以管理员身份运行**的 PowerShell 或命令提示符中执行：

```powershell
cd "C:\Program Files\LanInput"

# 单一安装入口：注册/更新自动启动的 LocalSystem 服务，应用最小权限服务 DACL 与
# 失败恢复动作，修复托盘可执行文件 ACL（BUILTIN\Users RX），写入托盘登录自启
# Run 项，并启动服务
.\lan-input-service.exe install
.\lan-input-service.exe status

# 查看接收端、会话与助手状态
.\lan-input-service.exe ctl status
```

`install` 会逐步执行以下操作并逐行打印结果：

- 注册 `LanInputService`（自动启动、LocalSystem），或把已有登记更新为当前二进制路径、启动类型和运行账户。
- 将服务 DACL 设为 Windows 默认服务 DACL 之外只多授予一项权限：交互用户（`IU`）可以 `SERVICE_START` 启动服务；不能停止、删除、修改配置、暂停服务或修改其 ACL。
- 配置 SCM 失败恢复动作（5 秒、10 秒、30 秒后重启），即使无人登录，服务崩溃后也能恢复。
- 给 `lan-input-tray.exe` 应用受保护 ACL：`SYSTEM` 与 `Administrators` 完全控制，`BUILTIN\Users` 只读+执行（RX）。这能修复从 Temp 用 `Move-Item` 覆盖后丢失 Program Files 继承 ACL、普通用户运行报拒绝访问的问题。
- 写入 `HKCU\Software\Microsoft\Windows\CurrentVersion\Run\LanInputTray = "<安装目录>\lan-input-tray.exe"`，让安装者登录后自动启动托盘；若当前活动控制台用户与提权账户不同，还会把同一项写入该用户已加载的注册表配置单元（`HKU\<SID>`）。
- 清除 clean-stop 标记，并在服务未运行时启动服务。
- 在 `winsta0\Default` 交互桌面立即以登录用户的非提升令牌在当前控制台会话启动 `lan-input-tray.exe`，装完当下托盘图标即出现，无需注销重登或手动运行。令牌取自该控制台用户的非提升进程（优先 `explorer.exe`，跳过 elevated 进程）的 primary token；优先使用 `CreateProcessAsUser`（LocalSystem 可用），当管理员从另一会话提权安装而无法直接调用 `CreateProcessAsUser` 时（管理员令牌缺少 `SeAssignPrimaryTokenPrivilege`，且 `CreateProcessWithTokenW` 总是在调用者所在会话创建进程），回退为一次性「Interactive + RunLevel Limited」计划任务启动后删除。若该会话已有托盘在运行则输出 `tray companion already running (pid ...)` 并跳过；无人登录（登录界面）时不报错并跳过，由 Run 项在下次登录启动。

如果 `lan-input-tray.exe` 不在 `lan-input-service.exe` 旁边，可传 `-tray <path>`；`install` 会先把它复制到安装目录再应用 ACL（覆盖正在运行的托盘前请先退出托盘）。重复执行 `install` 是安全的：会修复 DACL 与自启项并更新服务登记，但不会重启正在运行的服务（加载新二进制请执行 `stop` 再 `start`）。

服务会启动 TLS 监听，注册 mDNS `_laninput._tcp.local.`，并每 2 秒检查活动控制台会话，通过复制该会话 `winlogon.exe` 的 SYSTEM 令牌启动助手进程（优先桌面 `winsta0\Winlogon`，失败回退 `winsta0\Default`）。

**服务模式配对**：服务没有图形界面，配对必须由本机用户在同一台 Windows 上批准，且要在 120 秒内完成。**当前登录的桌面用户无需管理员权限**即可执行 `pair` 命令（推荐）：

```powershell
# 在 macOS 上点击「配对」后立即执行（普通 PowerShell / 命令提示符即可）：
.\lan-input-service.exe pair list
# 核对 macOS 界面显示的 6 位验证码与输出中的 code 是否一致
.\lan-input-service.exe pair approve <request-id>
# 或拒绝：
.\lan-input-service.exe pair reject <request-id>
```

也可以由管理员在提权终端执行等价命令：

```powershell
.\lan-input-service.exe ctl pairings
.\lan-input-service.exe ctl approve <request-id>
.\lan-input-service.exe ctl reject <request-id>
```

**运行控制**（仅管理员）：

```powershell
.\lan-input-service.exe ctl pause                 # 暂停注入并释放所有已按住的键/鼠标键
.\lan-input-service.exe ctl resume                # 恢复；发送端需要重新点击开始控制
.\lan-input-service.exe ctl allow-pairing off     # 运行时关闭新配对（重启服务后恢复为 config.json 的值）
.\lan-input-service.exe ctl allow-pairing on
```

`ctl` 命令要求管理员权限（控制命名管道 `\\.\pipe\laninput-control` 的 ACL 仅允许 `SYSTEM` 与 `Administrators`）。`pair` 命令走独立的本地配对管道 `\\.\pipe\laninput-pairing`：DACL 只授予 `SYSTEM` 和**当前活动控制台会话用户**的 SID（该用户仅读写权限，不能改 ACL），并拒绝远程客户端；该通道只支持查看待配对请求与 approve/reject，不能暂停/恢复注入或修改 `allow-pairing`。切换控制台用户时服务会重建管道，旧用户立即失去访问权限。6 位 SAS 验证码与信任模型不变：仍需双方确认同一请求后才会写入信任列表。

**托盘伴侣与配对审批界面**（普通用户权限，无需管理员）：

```powershell
# 在桌面会话中启动托盘伴侣
.\lan-input-tray.exe
```

托盘图标提示与右键菜单显示接收端连接状态（未连接 / 已连接 / 正在被控制 / 已暂停输入），可打开配对审批窗口、切换「暂停输入 / 恢复输入」、开关「允许新配对」以及退出。暂停（窗口按钮、右键菜单或管理员 `ctl pause`）会立即释放所有已按住的键，并通过协议帧 `PauseState`（`0x0D`）同步到 Mac 端：Mac 立即停止捕获和发送输入，控制台状态变为「已暂停」并显示禁用的「恢复控制」按钮；Windows 端恢复输入（托盘「恢复输入」或 `ctl resume`）后，Mac 端按钮变为可点击的「继续控制」，只有用户点击确认（或按切换热键）后才会重新开始注入。配对审批窗口列出待配对请求、6 位 SAS 验证码、来源地址、设备指纹与剩余有效期，选中后点击「批准」或「拒绝」；6 位码仍需与 Mac 端显示的一致，批准后信任才生效。当受信任的发送端正在控制本机时，托盘伴侣还会在屏幕顶部居中显示置顶、点击穿透且不抢焦点的「正在被远程控制」悬浮横幅（显示控制端名称与暂停提示），并在控制开始时弹出一次托盘气泡；暂停输入、发送端释放控制、会话断开或服务失联后横幅在 1 秒内消失。该提示不安装钩子、不改变前台窗口或输入焦点，因此不干扰会话助手的 `SendInput` 注入。托盘伴侣通过本地伴随控制管道 `\\.\pipe\laninput-companion` 与服务通信：DACL 与配对管道相同，只授予 `SYSTEM` 与当前活动控制台会话用户的读写权限并拒绝远程客户端，控制台用户切换时重建。`\\.\pipe\laninput-control` 仍仅允许管理员，`ctl` 命令、输入注入链路、会话助手管道与信任模型均未改变。

**登录自启与服务守护**：执行 `install` 后，托盘伴侣通过每用户 Run 项 `LanInputTray` 在 Windows 登录时自动启动（普通用户令牌、交互桌面 `winsta0\Default`，不会以 SYSTEM 身份运行，也不在 Session 0 或 Winlogon 安全桌面）。当伴随管道不可用时，托盘每秒只用查询权限检查一次 SCM 服务状态；若服务处于 SCM `Stopped` 状态且不是被正常停止的，托盘以指数退避（2s、4s、8s、16s、30s）请求 SCM 启动服务（仅使用 `install` 授予的 `SERVICE_START` 权限），服务恢复后自动重连。服务崩溃或被强杀后可在数秒内恢复。暂停输入（托盘「暂停输入」或 `ctl pause`，即 `AcceptInput=false`）时服务仍为 `Running`，不会触发启动。显式停止（`lan-input-service.exe stop`、`sc stop` 或系统关机）会让服务写入 clean-stop 标记（`HKLM\SOFTWARE\LanInput\CleanStop`）；标记存在时托盘不会重启服务，而是显示「服务已被手动停止」。服务再次启动时（包括下次开机自动启动）会清除该标记。若托盘无权或无法启动服务，状态窗口会显示 SCM/权限错误，而不是盲目重试。

**停止、卸载与数据目录**：

```powershell
.\lan-input-service.exe stop       # 停止并标记为手动停止（托盘守护不会重启它）
.\lan-input-service.exe uninstall  # 停止/删除服务、清理托盘自启、结束托盘进程
```

- 服务数据目录：`C:\ProgramData\LanInput\`
  - `identity.json`（身份公开元数据；Ed25519 私钥以 DPAPI 加密存于 `protectedKey`，DPAPI 不可用时报错返回而非回退明文格式）
  - `peers.json`（已信任的发送端指纹）
  - `config.json`（可选配置，见下）
  - `service.log`、`agent.log`（服务与助手日志）
- `uninstall` 会删除服务登记，从当前用户及所有已加载用户配置单元中删除 `LanInputTray` Run 项，结束正在运行的 `lan-input-tray.exe` 进程，并删除 `HKLM\SOFTWARE\LanInput`（clean-stop 标记）；不会删除 `C:\ProgramData\LanInput`。需要彻底重置时先停止服务再手动删除该目录。
- 服务与交互模式数据目录彼此独立。切换模式后需要重新配对；不要把同一份 `identity.json` 复制给两种模式同时使用。

**`C:\ProgramData\LanInput\config.json` 示例**（不存在时使用默认值；各项在服务启动时读取）：

```json
{
  "host": "0.0.0.0",
  "port": 42051,
  "allowPairing": true,
  "metaAsCtrl": true,
  "acceptOnStart": true,
  "deviceName": ""
}
```

| 字段 | 默认值 | 说明 |
|---|---|---|
| `host` | `0.0.0.0` | 监听地址；只允许特定网卡时可改为对应 IP |
| `port` | `42051` | 监听端口，范围 1..65535 |
| `allowPairing` | `true` | 是否接受新配对请求；完成配对后建议设为 `false` 重启服务 |
| `metaAsCtrl` | `true` | macOS Command 映射为 Windows Ctrl |
| `acceptOnStart` | `true` | `false` 时服务启动后处于暂停注入状态，直到执行 `ctl resume` |
| `deviceName` | 空（取主机名） | mDNS 与客户端显示的设备名 |

`config.json` 中另有 `heartbeatMs` 字段（默认 `2000`，范围 500..30000）：决定接收端在 `SessionAccept` 中下发给发送端的会话心跳间隔，发送端按该间隔发送 Ping；发送端读超时为 `max(8 秒, 3× 心跳间隔)`，接收端读超时为 `max(12 秒, 3× 心跳间隔)`，因此心跳间隔调到 4 秒以上仍可正常工作。

## 安全机制

- **长期身份**：每端首次启动生成 Ed25519 密钥，公钥 SHA-256 十六进制即设备指纹（界面中四位分组展示）；设备 ID 为指纹前 16 位。
- **传输加密**：仅 TLS 1.3，ALPN `laninput/1`，双方都出示自签证书；发送端在 `VerifyConnection` 中固定校验接收端公钥指纹，接收端只接受信任列表中的客户端指纹。
- **双方确认配对**：6 位验证码由 TLS exporter 密钥材料绑定双方证书指纹、双方 nonce 与请求 ID 派生，中间人分别握手会得到不同验证码；任一方拒绝或 120 秒超时都不写入信任列表。
- **防未授权控制**：未配对设备不能建立会话；同一时刻只允许一个活动会话；只有发送端先发 `Control{active:true}` 才注入；断开、暂停、异常退出时注入器释放所有按下的键和鼠标按钮；mDNS 中的 `fp` 只作展示，授权以 TLS 证书指纹为准。
- **Windows 最小暴露面**：服务与控制面不开放本地 TCP 端口，控制/助手 IPC 使用仅 `SYSTEM` 和 `Administrators` 可访问的命名管道，助手首帧还要校验每次启动随机生成的 token。配对管道与伴随管道只允许 `SYSTEM` 与当前活动控制台用户访问（拒绝远程客户端）。`install` 只授予交互用户 `LanInputService` 的 `SERVICE_START` 权限，供托盘守护拉起已停止的服务；停止、删除、修改配置与管理控制管道仍仅限管理员。
- **使用建议**：仅在可信局域网使用，不要把 TCP 42051 暴露到公网；配对完成后把 `allowPairing` 设为 `false` 并重启服务；不需要服务时 `stop` 或 `uninstall`；macOS 端数据目录权限 0700、文件 0600。

## 防火墙与网络

**Windows（管理员 PowerShell）**：私有/域网络放行 TCP 42051 与 mDNS UDP 5353；如果 Windows 把当前网络识别为「公用」，请先把网络配置文件改为「专用」，而不是对公用网络开放端口。

```powershell
New-NetFirewallRule -DisplayName "LanInput TCP 42051" -Direction Inbound -Action Allow `
  -Protocol TCP -LocalPort 42051 -Profile Private,Domain -RemoteAddress LocalSubnet
New-NetFirewallRule -DisplayName "LanInput mDNS UDP 5353" -Direction Inbound -Action Allow `
  -Protocol UDP -LocalPort 5353 -Profile Private,Domain -RemoteAddress LocalSubnet
# 删除规则：
# Remove-NetFirewallRule -DisplayName "LanInput TCP 42051"
# Remove-NetFirewallRule -DisplayName "LanInput mDNS UDP 5353"
```

**macOS**：发送端主动向外发起 TCP 42051 连接，默认不需要入站放行；mDNS 浏览使用 UDP 5353。若开启了第三方防火墙，需允许 LanInput 的出站 TCP 42051 与 UDP 5353。首次运行时允许「本地网络」权限。

**路由器/无线网络**：自动发现依赖多播；如果网络开启了 AP 隔离/客户端隔离或禁用了多播，mDNS 不会工作，可在 macOS 手动添加 `接收端IP:42051`。Windows 也可以先固定局域网 IP，避免 DHCP 变化后手动地址失效。

## 测试与静态检查

macOS 本机（需要 cgo）：

```bash
export PATH="/opt/homebrew/bin:$(go env GOPATH)/bin:$PATH"
CGO_ENABLED=1 go test -race -count=1 ./...
CGO_ENABLED=1 go vet ./...
CGO_ENABLED=1 go build ./...
bun run typecheck
bun run build:web
CGO_ENABLED=1 mygo build
```

Windows 交叉编译与静态检查（无需 cgo）：

```bash
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./...
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet ./...
./scripts/build-windows.sh amd64
```

测试覆盖：

- `internal/protocol`：帧读写边界、控制消息与输入事件二进制编解码 roundtrip、非法输入拒绝。
- `internal/identity`、`internal/secure`、`internal/trust`：指纹/证书生成与固定校验、SAS 双方一致性与通道绑定、信任列表原子持久化与权限。
- `internal/discovery`、`internal/logging`：mDNS TXT 解析/自身过滤、日志文件写入与回调。
- `internal/receiver`、`internal/sender`、`internal/service`、`internal/wininject`：配对批准/拒绝/超时/禁用、会话互斥与顺序注入、心跳、暂停与释放、服务控制逻辑、Windows 键位映射（平台无关部分）。
- `controller_test.go`：使用进程内 `receiver.Server` 和记录型注入器验证手动添加、配对码一致、双方确认、自动连接、输入序号、断开、重连、移除信任的完整控制器链路。

注意：这些测试不会调用真实 macOS CGEventTap 或 Windows `SendInput`，也不能替代安全桌面的实机验证。

## 故障排查

| 现象 | 可能原因 | 处理 |
|---|---|---|
| macOS 构建报找不到 CGEventTap 符号或权限始终为 false | 未设置 `CGO_ENABLED=1`，链接到了 capture stub | 使用 `CGO_ENABLED=1 mygo build` / `CGO_ENABLED=1 go test ./...`；确认 `go env CGO_ENABLED` 被命令前缀覆盖 |
| 已勾选辅助功能/输入监控但应用仍显示未授权 | 重建应用后签名变化，TCC 条目失效；或只授权了其中一个 | 执行对应 `tccutil reset` 后重启应用重新授权；确认顶栏两个权限都为 `granted` |
| 开始控制失败，日志提示辅助功能或输入监控未授权 | 缺少任一权限 | 按「macOS 权限授权」完成两项授权并保持应用运行；控制前应用会再次检查 |
| 设备名册不出现 Windows 接收端 | 不在同一网段、AP 隔离、防火墙拦截 UDP 5353、macOS 本地网络权限被拒 | 在 macOS 手动加入 `WindowsIP:42051`；按上文添加防火墙规则；关闭路由器客户端隔离；确认 Windows 端 mDNS 已注册（查看日志） |
| 手动添加地址报格式错误 | 地址含协议前缀、路径或非法端口 | 输入 `IP`、`hostname` 或 `IP:端口`（IPv6 用 `[地址]:端口`），默认端口 42051 |
| 配对验证码不一致 | 局域网中间人、连到了别的设备、或屏幕被遮挡/看错 | 点击「不一致，拒绝」终止；确认对端指纹与设备名后重新发起配对 |
| 配对等待超时（约 120 秒） | 只有一方确认；Windows 服务模式未及时执行 `ctl approve` | 重新配对；Windows 服务模式在 macOS 点击配对后立即用管理员终端 `ctl pairings` 和 `ctl approve <id>` |
| macOS 点击确认后一直显示「等待接收端确认」 | Windows 端尚未批准；接收端 `AllowPairing` 已关闭 | 在 Windows 交互控制台输入 `y` 或服务模式执行 `ctl approve`；检查 `ctl status` 中 `allowPairing` |
| 连接被拒绝并提示 `busy` | 另一台发送端已建立活动会话 | 在发送端查看会话状态，或断开另一台发送端；接收端同一时刻只允许一个会话 |
| 连接失败并提示 `untrusted device` 或指纹不匹配 | 接收端信任列表里没有该发送端，或发送端固定指纹与接收端当前身份不符（例如删除过 `identity.json` 或切换了交互/服务数据目录） | 在 macOS「移除」该设备后重新配对；检查两端是否使用了预期的数据目录 |
| Windows 交互模式无法向登录界面、锁屏或 UAC 窗口注入 | 当前用户进程完整性不足；安全桌面只接受服务模式/SYSTEM 助手尝试 | 安装并启动服务模式；登录前配对需用 `ctl` 批准；`Ctrl+Alt+Delete` 始终不支持 |
| Windows 服务模式能连接但按键无效 | 服务已 `pause`；没有活动会话助手；或被安全桌面策略拒绝 | `ctl status` 检查 `acceptInput`、会话状态与 `agent` 日志；暂停后 Mac 端会显示「恢复控制」；`ctl resume` 或托盘「恢复输入」后需发送端点击「继续控制」确认；查看 `C:\ProgramData\LanInput\agent.log` |
| 服务启动失败或 `status` 显示 Stopped | 未以管理员安装、exe 被移动/删除、配置非法、端口被占用、被杀毒软件拦截 | 查看「事件查看器 → Windows 日志 → 系统」和 `service.log`；确认安装时登记的 exe 路径仍存在；检查 `config.json` 端口范围；重新 `install` 前先 `uninstall` |
| `ctl` 提示拒绝访问或找不到管道 | 不是管理员终端，或服务未启动 | 用「以管理员身份运行」的终端执行；先 `lan-input-service.exe status` 确认服务为 Running |
| 键卡住或无法停止远程控制 | 连接中断时依赖注入器释放；或需要立即停止捕获 | 在 macOS 按 `Ctrl+Option+Esc`，或点击停止、断开连接；在 Windows 服务模式执行 `ctl pause`；重新开始时发送端会重新同步修饰键状态 |
| 切到其他 App 后全局热键失效（只在 LanInput 窗口聚焦时有效） | 全局 `CGEventTap` 监听未运行（缺少辅助功能/输入监控权限，或旧版本），仅剩 Carbon 注册时被系统快捷键（如 `Ctrl+Option+Space` 的「选择下一个输入法」）拦截 | 授予辅助功能和输入监控权限，确认 `sender.log` 出现 `global hotkey watcher active (CGEventTap active)`；若只能以 listen-only 运行，请在「自定义」里改用不与系统冲突的组合键 |
| 切到终端或密码框后热键和捕获都无响应 | 前台 App 开启了 macOS 安全键盘输入（安全键盘输入、密码弹窗、部分密码管理器），系统会拦截所有事件监听与热键 | 关闭该终端的安全键盘输入或切换到普通 App；`sender.log` 会记录安全键盘输入开启与关闭 |
| 控制中光标被锁定/隐藏，无法操作本机 | 预期行为，远程控制激活时锁定光标 | 按 `Ctrl+Option+Space` 或 `Ctrl+Option+Esc` 释放；退出应用也会恢复光标 |
| 配对后仍无法发现设备（换网络/IP 变化） | mDNS 不跨网段；手动地址失效 | 使用手动地址并更新；或重置后重新配对 |
| 服务或交互模式日志位置 | 需要定位根因 | macOS：数据目录下 `sender.log`（默认 `~/Library/Application Support/LanInput`）；Windows 交互：`%LOCALAPPDATA%\LanInput\interactive\interactive.log`；Windows 服务：`C:\ProgramData\LanInput\service.log`、`agent.log` |

## 后续可扩展方向

- 富剪贴板同步（图片/文件；纯文本剪贴板同步已实现）
- 多屏坐标映射与跨屏边缘切换（发送端 `CGGetActiveDisplayList`、接收端 `EnumDisplayMonitors`，切换到绝对坐标 `MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK`）
- 屏幕画面回传（独立模块，评估 WebRTC 等宽松许可组件，注意规避 AGPL 传染）
- 更细粒度的第三方热键冲突预检（当前在系统注册阶段检测并回滚）
- 移动端控制端（复用 `internal/sender` 协议、配对和信任模型，提供触屏指针与软键盘文本）
- 驱动级安全桌面支持（评估 Interception 的商业授权或自研签名 HID/过滤驱动，封装在 `wininject` 接口后）

## 许可证

本项目采用 [MIT 许可证](LICENSE)。

核心代码为新建实现，未复制、链接或打包任何 GPL/AGPL 项目（Deskflow、Input Leap、Barrier、RustDesk 等）的代码或二进制；运行时依赖均为 MIT / BSD / Apache-2.0 等宽松许可，详细选型表与合规说明见 [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md) 第 2 节。
