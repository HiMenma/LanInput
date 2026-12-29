# LanInput 架构设计与技术选型

> 文档日期：2026-12-28。目标平台：macOS（发送端，Apple Silicon / Intel）与 Windows 10/11（接收端，服务模式支持登录前运行）。

## 1. 问题定义与边界

LanInput 是一套运行在同一局域网内的键鼠共享工具：

- macOS 端捕获全局键盘、鼠标、触控板滚动事件，在用户显式开启「远程控制」后通过加密连接发送给 Windows 端。
- Windows 端可以作为普通桌面程序运行（便于开发测试），也可以作为 `LocalSystem` 的 Windows 服务运行；服务在系统启动后、用户登录前即开始监听，并通过会话内助手进程把输入注入当前活动桌面。
- 只有双方确认过 6 位配对验证码的设备才会进入信任列表；未配对设备无法投递输入事件。
- 纯文本剪贴板同步已实现（见 5.5）；多屏拼接、画面回传、移动端控制端不在 MVP 范围内，协议与模块边界已为其预留扩展位。

### 1.1 非目标与明确限制（先写在前面）

1. **不是远程桌面**：MVP 不传输屏幕画面；剪贴板只同步纯文本（单帧上限 64 KiB），不同步图片或文件。
2. **不是内核驱动方案**：Windows 端采用用户态 `SendInput`。`Ctrl+Alt+Delete`（SAS）无法用 `SendInput` 注入，需要签名驱动或系统专用接口，MVP 不支持。
3. **安全桌面（Winlogon / UAC）注入的可靠性边界**见第 6 节：MVP 实现了「SYSTEM 服务 + 会话内 SYSTEM 助手 + 动态切换输入桌面」这条纯用户态路径，但它不属于微软公开承诺支持的接口组合，具体边界与未验证项以第 6 节为准。
4. **键位映射**：字母、数字、常用符号使用 macOS 产生的 Unicode 文本注入；带 Ctrl/Alt/Meta 的快捷键按 ANSI 物理键位映射到 Windows 虚拟键。非 ANSI 布局、输入法组合、死键、触控板捏合/旋转手势不保证，属于后续扩展。

## 2. 竞品与可复用组件调研

调研基于 2026-12-28 的 GitHub 仓库元数据和许可证原文。

### 2.1 键鼠共享 / 远程控制项目

| 项目 | 许可证 | 现状与能力 | 复用结论 |
|---|---|---|---|
| **Deskflow**（`deskflow/deskflow`） | GPL-2.0 | Synergy 上游社区项目，活跃。C++/Qt，跨平台键鼠共享、剪贴板、屏幕布局，Windows 端安装为服务；其协议与密钥管理已较成熟。 | **不直接复用代码或二进制**。它是 GPL-2.0，链接或派生会触发 GPL 传染；且它的协议和 Windows 服务架构不满足本项目「显式配对验证码 + 应用层自定义输入流」要求。只借鉴「服务 + 会话助手」分层和显式控制开关的产品思路。 |
| **Input Leap**（`input-leap/input-leap`） | GPL-2.0（附 OpenSSL 链接豁免） | Barrier 的社区分支，仓库已归档。C++，键鼠共享。 | 同上，不复制代码。参考事件捕获/注入的平台差异清单。 |
| **Barrier**（`debauchee/barrier`） | GPL-2.0（附 OpenSSL 链接豁免） | Input Leap 的上游，2024 年后无更新。 | 同上，不复制代码。 |
| **Synergy**（Symless） | 当前 `symless/synergy` 是导向 Deskflow / Synergy Stream 的说明仓库；开源核心的历史项目基于 GPL-2.0，商业版闭源 | 商业化键鼠共享，最新开源血统来自 Deskflow。 | 不直接复用。仅参考其「跨屏切换 + 服务端/客户端」交互模型。 |
| **RustDesk**（`rustdesk/rustdesk`） | AGPL-3.0 | 活跃的远程桌面（画面 + 输入 + 文件），Rust/Flutter，自建中继。体量远超本项目。 | **不复用**。AGPL-3.0 的网络服务条款要求向网络用户提供对应源码，传染性强；如果日后需要屏幕回传，可作为独立可选模块评估，但必须隔离许可证边界或选择更宽松的组件。 |

**边界结论**：所有核心代码自行实现，不复制、不静态/动态链接上述 GPL/AGPL 项目的任何代码、图标或资源；仅在架构思路层面参考其公开文档、交互模型和已知平台坑。这样整个仓库可以采用宽松许可（本项目代码建议 MIT），不产生 GPL/AGPL 传染风险。如果未来要复用 Deskflow 代码，整个衍生作品需按 GPL-2.0 发布；复用 RustDesk 代码则需按 AGPL-3.0 发布并提供网络源码，本方案不采用。

### 2.2 Windows 输入注入与登录前控制

| 方案 | 许可证 / 来源 | 原理与限制 | 结论 |
|---|---|---|---|
| **SendInput + OpenInputDesktop / SetThreadDesktop** | Windows Win32 API（系统 API，无开源许可证） | 用户态注入。`SendInput` 要求调用线程位于当前输入桌面，受 UIPI 限制（低完整性进程无法向高完整性窗口注入，且失败不一定通过 `GetLastError` 暴露）。会话 0 的服务不能直接向交互桌面注入。 | **采用**。放在会话内助手进程中；助手以 SYSTEM 运行并随活动桌面切换 `SetThreadDesktop`。 |
| **ViGEmBus / ViGEmClient** | ViGEmBus BSD-3-Clause，ViGEmClient MIT；上游已归档 | 虚拟 USB **游戏控制器**驱动，不是标准键盘/鼠标 HID；无法直接当键盘鼠标用。需要额外驱动开发。 | 不采用。 |
| **Interception** | 非商业用途 LGPL-3.0；商业用途需单独商业授权（仓库 `licenses/`） | 已签名的键盘/鼠标过滤驱动 + 用户态库，在驱动栈注入，可绕过部分用户态限制。但需要装驱动、处理签名/授权，商业分发有额外许可成本。 | 不采用（作为后续「高可靠安全桌面」备选调研）。 |
| **自研签名 HID 驱动** | 自有代码 + Microsoft 驱动签名 | 最接近硬件键盘，可覆盖安全桌面，甚至 SAS。门槛：驱动签名、WHQL/ attestation、蓝屏风险、维护成本高。 | MVP 不采用。 |

**结论**：Mac 端没有「捕获端驱动」需求，CGEventTap 是苹果官方入口；Windows 端优先用系统 API 完成可验证的 MVP，把驱动方案留给确实需要覆盖所有安全桌面策略的后续版本。

### 2.3 macOS 捕获

| 组件 | 许可证 / 来源 | 用途 | 说明 |
|---|---|---|---|
| `CGEventTapCreate`（CoreGraphics，ApplicationServices 框架） | 系统框架 | 全局键鼠、滚动事件捕获，热键吞噬 | 采用。通过 cgo 调用系统框架，不引入第三方二进制。 |
| `AXIsProcessTrusted` / `AXIsProcessTrustedWithOptions` | 系统框架 | 辅助功能（Accessibility）权限检测与引导弹窗 | 采用。 |
| `CGPreflightListenEventAccess` / `CGRequestListenEventAccess` | 系统框架 | 输入监控（Input Monitoring）权限检测与请求（macOS 10.15+） | 采用。键鼠监听通常还需要该权限。 |
| `CGAssociateMouseAndMouseCursorPosition(false)` + `CGDisplayHideCursor` | 系统框架 | 远程控制激活时锁定并隐藏本机指针，把相对位移全部发给 Windows | 采用。退出远程模式/断线/热键时恢复。 |

需要说明：CGEventTap 的输入监听与事件拦截涉及 TCC 隐私权限。开发版 `.app` 每次重建如果签名身份变化，macOS 可能要求重新授权；正式分发需要稳定的 Developer ID 签名。

### 2.4 发现、传输与加密

| 组件 | 版本 | 许可证 | 用途 | 选择理由 |
|---|---|---|---|---|
| **Go 标准库 `crypto/tls`** | Go 1.27 | BSD-3-Clause | TLS 1.3 传输加密、双向证书认证 | 标准库、无 cgo、TLS 1.3、支持 Ed25519 证书和 `ExportKeyingMaterial`（RFC 5705），可用作配对验证码的通道绑定。 |
| **Go 标准库 `crypto/ed25519` / `crypto/x509`** | Go 1.27 | BSD-3-Clause | 长期设备身份密钥、自签证书、指纹 | 无额外依赖。 |
| **Noise（`flynn/noise` / `libsodium`）** | 备选 | `flynn/noise` BSD-3-Clause；libsodium ISC | 备选的加密握手 | 不采用。TLS 1.3 + Ed25519 证书固定已满足身份、前向保密和通道绑定，无需并行维护第二套加密状态机。libsodium 还要 cgo，违背跨平台交叉编译便利性。 |
| **`github.com/grandcat/zeroconf`** | v1.0.0 | MIT | mDNS / DNS-SD 广播与浏览 `_laninput._tcp.local.` | 纯 Go、跨平台，API 简单，满足设备自动发现；失败时 UI 仍支持手动输入 `IP:端口`。传递依赖主要为 `miekg/dns`（BSD-3-Clause）与 `golang.org/x/net`（BSD-3-Clause）。 |
| **`github.com/Microsoft/go-winio`** | v0.6.x | MIT | Windows 命名管道（会话助手 IPC、服务控制 IPC） | 微软维护，纯 Go，支持管道 ACL；避免本地开放 TCP 控制端口。 |
| **`golang.org/x/sys/windows`** | v0.50.0 | BSD-3-Clause | Windows 服务、令牌、进程、桌面 API 调用 | 官方扩展库。 |
| **MyGo** | v1.0.0-beta.17 | MIT | Go 核心 + 系统 WebView + 自动生成 TypeScript 客户端 + 托盘/窗口 | 用户指定框架。CLI 默认 `CGO_ENABLED=0`；因 macOS 捕获使用 cgo，macOS 构建显式设置 `CGO_ENABLED=1`。 |

### 2.5 许可证合规提示

- 本仓库不包含任何 GPL/AGPL 代码，因此可整体以 MIT 发布；`go.sum` 中的依赖均为 MIT / BSD / Apache-2.0 等宽松许可（以各模块 `LICENSE` 为准）。
- 如果后来引入 Deskflow 代码：必须整包 GPL-2.0 并附源码；引入 RustDesk 代码：必须 AGPL-3.0，且网络服务用户有权获取对应源码；引入 Interception 做商业发行：需购买商业授权。
- 发布二进制时需附带第三方许可证清单（可用 `go-licenses` 生成）。

## 3. 总体架构

```
┌────────────────────────── macOS (发送端, MyGo app) ──────────────────────────┐
│  MyGo WebView (TS/Vite)  ⇄  MyGo bindings (TS 自动生成)                      │
│        │                                                                    │
│  Controller (main package)                                                  │
│    ├─ capture (cgo: CGEventTap, 权限, 光标锁定/隐藏)                         │
│    ├─ discovery (mDNS 注册/浏览)                                             │
│    ├─ identity / trust (Ed25519 身份、指纹、信任列表)                        │
│    └─ sender (TLS 1.3 拨号、配对、会话、心跳、重连)                          │
└───────────────────────────────────┬─────────────────────────────────────────┘
                                    │ TCP 42051, TLS 1.3, 长度前缀二进制帧
                                    │ Ed25519 证书固定 + 6 位 SAS 配对
┌───────────────────────────────────▼─────────────────────────────────────────┐
│                        Windows (接收端)                                      │
│  [模式 A: 前台交互模式]  lan-input-service.exe interactive                     │
│    receiver.Server → wininject (SendInput，仅当前用户桌面)                     │
│                                                                             │
│  [模式 B: Windows 服务, LocalSystem, Session 0]                               │
│   lan-input-service.exe service                                             │
│     ├─ receiver.Server (TLS 监听、配对、信任列表、心跳)                      │
│     ├─ mDNS 注册                                                            │
│     ├─ 控制命名管道 \\.\pipe\laninput-control (管理员) → ctl 命令行          │
│     ├─ 配对命名管道 \\.\pipe\laninput-pairing (仅活动控制台用户) → pair CLI  │
│     ├─ 伴随控制管道 \\.\pipe\laninput-companion (仅活动控制台用户) → 托盘伴侣 │
│     └─ session supervisor                                                   │
│           └─ 在活动控制台会话创建 SYSTEM 助手进程                             │
│                lan-input-service.exe agent --pipe ... --token ...            │
│                   └─ 命名管道读取输入帧                                        │
│                   └─ locked OS thread: 轮询输入桌面并 SetThreadDesktop         │
│                   └─ SendInput 注入键盘/鼠标                                  │
└─────────────────────────────────────────────────────────────────────────────┘
```

### 3.1 为什么 Windows 端需要「服务 + 会话助手」

- 自 Windows Vista 起，服务运行在 Session 0，与交互式用户会话隔离。`LocalSystem` 服务直接调用 `SendInput` 无法作用于会话 1 的桌面，也拿不到用户桌面的窗口站。
- 因此服务只负责网络、认证、信任列表和会话调度；真正的注入由会话内助手完成。助手由服务复制活动会话中 `winlogon.exe` 的 SYSTEM 令牌，用 `CreateProcessAsUserW` 启动到 `winsta0\Winlogon` 桌面（失败则回退 `winsta0\Default`）。
- 助手的所有注入调用固定在同一个 `runtime.LockOSThread()` 线程上；该线程启动后周期调用 `OpenInputDesktop`，桌面名变化时 `SetThreadDesktop` 切换到新的输入桌面。这样普通桌面、锁屏/登录桌面（Winlogon）以及 UAC 安全桌面切换时可以跟随。

### 3.2 模块职责

| 路径 | 职责 |
|---|---|
| `internal/protocol` | 帧格式、控制消息 JSON 结构、输入事件紧凑编码/解码、Key/Mods/Button 枚举。无平台依赖，可单测。 |
| `internal/identity` | Ed25519 身份生成与加载、设备 ID、公钥指纹、自签 X.509 证书、客户端/服务端 `tls.Config`。 |
| `internal/secure` | 证书固定校验、配对 SAS 验证码计算、随机 nonce/ID 生成。 |
| `internal/trust` | `peers.json` 信任列表（按公钥指纹），原子写入，权限 0600。 |
| `internal/discovery` | 封装 `zeroconf` 的 `_laninput._tcp.local.` 注册与浏览，TXT 记录：`id`、`fp`、`name`、`role`、`ver=1`。 |
| `internal/logging` | 线程安全的滚动文件日志（5 MiB 轮转），可选行回调给 UI。 |
| `internal/receiver` | TLS 监听、单活动会话、配对状态机（pending/approve/reject/过期）、输入接收与顺序投递、连接状态。 |
| `internal/sender` | 发起配对、拨号（证书固定）、心跳、延迟统计、事件发送、读循环与断开通知。 |
| `internal/wininject` | Windows 注入器：独立锁定线程、桌面切换、`SendInput`、键位映射、修饰键引用计数、鼠标/滚轮累积、绝对坐标映射（`MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK`）、显示器枚举、释放全部按键。 |
| `internal/multiscreen` | 多屏坐标映射与跨屏边缘切换状态机：按双方显示器拓扑计算边界、进入/返回边缘与归一化绝对坐标；单屏配置保持禁用。 |
| `internal/service` | Windows 服务安装/卸载、会话监督、助手启动器、命名管道 IPC（管理控制通道 + 会话输入通道 + 按活动控制台用户 ACL 保护的本地配对通道与伴随控制通道）。 |
| 根目录 `main.go` / `controller.go` | MyGo 应用入口（含托盘菜单与全局热键）与绑定服务，仅构建 macOS 发送端（`//go:build darwin`）；`main_other.go` 为其他平台的占位入口。 |
| `cmd/lan-input-service` | Windows 服务、助手 agent、管理 CLI（`install`/`uninstall`/`start`/`stop`/`ctl`）、免管理员配对 CLI（`pair`）以及前台交互测试模式 `interactive`。 |
| `cmd/lan-input-tray` | Windows 托盘伴侣入口（普通用户权限 Win32 GUI）：托盘图标、连接状态、配对审批窗口、暂停/恢复与允许配对开关，以及被远程控制时的悬浮提示。 |
| `internal/companion` | 托盘伴侣状态控制器与格式化逻辑（平台无关、可单测）、本地伴随管道客户端与 Win32 托盘/窗口/受控悬浮提示实现（仅 Windows）。 |
| `src/` | Vite + TypeScript 前端，调用 `src/mygo.ts`（`mygo generate` 自动生成）。 |

## 4. 安全设计

### 4.1 设备身份与指纹

- 首次启动生成 32 字节 Ed25519 种子，私钥不落盘为明文：macOS 存入登录钥匙串（Keychain 通用密码项，service `app.laninput.identity`，account 由 `identity.json` 绝对路径的 SHA-256 派生）；Windows 用 DPAPI（当前用户范围，附加固定 entropy）加密后写入 `identity.json` 的 `protectedKey`。`identity.json`（0600）只保留公开元数据（设备 ID、名称、创建时间、`keyStore`）。公钥 SHA-256 十六进制即设备指纹（64 个十六进制字符）。
- 设备 ID = 公钥 SHA-256 的前 16 个十六进制字符；启动时用同一密钥在内存生成自签 X.509 证书（CN=设备 ID，KeyUsage 数字签名，EKU ServerAuth + ClientAuth，有效期 10 年）。
- 证书固定的是 **Ed25519 公钥指纹**，不是证书字节，因此重新生成的自签证书不会破坏已配对关系。
- 迁移与失败策略：旧版 `identity.json` 中的明文 `privateKey` 在首次加载时自动迁入 Keychain / DPAPI 并从文件中擦除，种子不变，因此设备 ID、指纹与 `internal/trust` 信任列表均不受影响。系统安全存储不可用或 `Seal` 失败（例如钥匙串锁定、DPAPI 报错、`CGO_ENABLED=0` 的 macOS 构建）时，保存或迁移直接返回错误，绝不回退写入 0600 明文私钥，也不会擦除原文件里的旧明文（解锁后可重试迁移，指纹不变）。只有显式设置 `LANINPUT_IDENTITY_KEY_STORE=file`（或 `"none"`/`"off"`）才允许明文文件后端；`go test` 二进制在未设置该变量时默认使用文件后端，以免触碰开发者真实的钥匙串 / DPAPI 数据。开发版 `.app` 为 ad-hoc 签名，重建后首次读取钥匙串时 macOS 可能弹出授权提示。

### 4.2 传输安全

- 仅 TLS 1.3，ALPN `laninput/1`；客户端与服务端互相出示自签证书。
- 客户端：`InsecureSkipVerify` + 自定义 `VerifyConnection`，强制 TLS 1.3、ALPN，并检查对端 Ed25519 指纹等于目标信任指纹。未指定指纹时只用于配对，由 SAS 验证码完成认证。
- 服务端：`RequireAnyClientCert` + `VerifyConnection`，握手阶段验证客户端持有证书对应私钥；应用层首帧决定路径：
  - `PairRequest` 只进入配对状态机，未获双方确认不会获得信任，也无法发送输入帧。
  - `ClientHello` 必须携带的客户端证书指纹已在信任列表中，否则返回 `SessionReject`。
- 防重放：TLS 1.3 本身保证记录层密钥与会话唯一；输入帧带会话内递增序号，服务端每个会话重置并校验单调递增。跨会话重放会因 TLS 会话不同且需要重新握手认证而不可行。

### 4.3 配对流程与验证码（SAS）

采用「双方确认 + 6 位验证码」的短认证串流程，避免自研 PAKE：

1. 发送端连接接收端（此时尚无固定指纹），TLS 握手后发送 `PairRequest{device, nonce_c}`。
2. 接收端创建请求 `requestID`、生成 `nonce_s`，在 UI/待处理列表中展示请求和 6 位码，回复 `PairChallenge{requestID, device, nonce_s}`。
3. 双方用 TLS 通道导出密钥材料（`ExportKeyingMaterial("EXPORTER-laninput-pairing-v1", nil, 32)`）作为密钥，对包含协议标签、双方证书指纹、两个 nonce、`requestID` 的转录做 HMAC-SHA256，取前 8 字节对 1,000,000 取模，格式化为 6 位数字。
4. 发送端 UI 展示验证码，用户核对后确认；接收端在其 UI（或服务管理 CLI）展示同一验证码并确认。
5. 发送端发送 `PairConfirm{approved}`。接收端在收到发送端确认且本机也确认后，才把发送端证书指纹写入信任列表，并回复 `PairResult{ok:true}`；发送端收到成功后保存接收端指纹。任何一方拒绝或 120 秒超时都不建立信任。
6. 配对连接关闭，后续用固定指纹建立正常会话。

为什么安全：中间人若分别与两端建立 TLS，连接两端的 TLS 导出密钥不同，双方看到的 6 位码不同，用户核对即可发现；验证码不离开加密通道。6 位码的在线猜测受「必须双方人工确认 + 单连接一次性 + 120 秒超时 + 待处理队列上限」限制。mDNS 中的 `fp` 只是展示提示，信任决定始终以 TLS 握手中实际证书的公钥指纹为准。

### 4.4 防未授权控制

- 未配对公钥无法获得会话（`SessionReject: untrusted`）。
- 同一时刻只允许一个活动控制会话；后来的连接收到 `busy`。
- 只有收到 `Control{active:true}` 后接收端才注入；断开、取消激活或停用接收时注入器自动释放所有已按下的键/鼠标按钮，避免「卡键」。
- 接收端有 `acceptInput` 本地开关：服务模式由托盘伴侣「暂停输入 / 恢复输入」（普通用户走伴随管道）或管理员 CLI `ctl pause`/`ctl resume` 控制（初始值由 `config.json` 的 `acceptOnStart` 决定），关闭后立即释放已按下的键、清除 `ControlActive` 并忽略控制请求，同时向当前会话发送 `PauseState{paused:true}`（见 5.1/5.3）通知 Mac 停止注入；交互式前台模式默认接受已信任设备的输入，停止进程即停用。
- mDNS 仅广播设备名、设备 ID、公钥指纹和角色，不广播任何输入内容。
- 配对需要接收端显式批准：交互式前台模式在控制台提示中输入 `y` 批准；Windows 服务模式由当前活动控制台会话用户通过 `pair list` + `pair approve <id>` 批准（见 4.5，无需管理员），或由管理员在提权终端通过 `ctl pairings` + `ctl approve <id>` 批准；普通局域网设备即使发起配对也无法自行获批。

### 4.5 本地配对通道（免管理员）

服务模式需要让当前登录的桌面用户查看待配对验证码并提交批准，但不应为此放宽管理控制管道或输入注入权限：

- 独立命名管道 `\\.\pipe\laninput-pairing`，由 LocalSystem 服务创建。DACL 为受保护 DACL：`D:P(A;;GA;;;SY)(A;;GRGW;;;<活动控制台用户 SID>)`——仅 `SYSTEM` 和活动控制台会话用户可连接，该用户只有读写权限（无 `WRITE_DAC`/`WRITE_OWNER`，不能改写管道 ACL），不授予 `Administrators`、`Everyone`、`Authenticated Users`、`Interactive Users` 等宽泛主体。服务通过 `WTSGetActiveConsoleSessionId` + `WTSQueryUserToken`（需要 `SeTcbPrivilege`）解析当前控制台用户 SID，并每 2 秒对齐一次：控制台用户切换或注销时关闭旧监听与在途连接，用新用户 SID 重建管道。
- go-winio 创建命名管道时固定带 `FILE_PIPE_REJECT_REMOTE_CLIENTS`，远程（SMB）客户端在内核层被拒绝；配对管道只接受本地连接。
- 配对管道只接受 `pairings`（列出待配对请求与 6 位 SAS 验证码）、`approve`、`reject` 三个操作，复用 `receiver.Server` 现有配对状态机、6 位 SAS 验证码与 `internal/trust` 信任列表：仍需发送端与接收端对同一请求都确认后才会写入信任列表。`pause`、`resume`、`allow-pairing`、`status` 等管理操作一律拒绝，仍只能通过管理员控制管道 `\\.\pipe\laninput-control`（`PipeSDDL` 仅 `SYSTEM`/`Administrators`）执行；输入注入权限、会话助手管道（`\\.\pipe\laninput-agent`）与信任模型均未放宽。
- 客户端入口：`service.SendPairingControl` 与 `lan-input-service pair list|approve|reject`（当前控制台用户直接运行，无需提权）。
- 托盘伴侣使用独立的本地伴随控制管道 `\\.\pipe\laninput-companion`：DACL 与配对管道完全相同（`SYSTEM` 全权 + 活动控制台用户 `GRGW`，受保护 DACL，拒绝远程客户端，控制台用户切换时重建）。它只接受 `status`、`pairings`、`approve`、`reject`、`pause`、`resume`、`allow-pairing`，复用 `HandleControl` 的语义，使当前桌面用户可以在普通权限的 GUI 中查看连接状态、批准/拒绝配对请求、暂停/恢复输入注入以及开关新配对。注意：`pause`/`resume`/`allow-pairing` 与管理员 `ctl` 一样是运行时状态（重启服务后恢复 `config.json`），其中 `resume` 会重新开启输入接收、`allow-pairing`（true）会重新允许新配对请求，属于放宽限制的开关；将该管道权限授予当前控制台用户即意味着信任该桌面用户本人及其会话内进程（DACL 只能隔离其他用户会话与远程机器，无法阻止同一用户会话内的其他进程）。管理员控制管道 `\\.\pipe\laninput-control` 的 `PipeSDDL`、`ctl` 命令、会话助手管道 `\\.\pipe\laninput-agent`、输入注入链路与信任模型均保持不变。

### 4.6 Windows 受控提示

- 托盘伴侣每秒轮询伴随管道 `status`。仅当 `running && acceptInput && session != nil && session.controlActive` 同时成立时，托盘伴侣在屏幕顶部居中显示置顶悬浮横幅「正在被远程控制」（副标题显示控制端设备名与「右键托盘图标可暂停输入」），并在进入控制状态时弹出一次托盘气泡；暂停输入（`acceptInput=false`）、发送端释放控制（`controlActive=false`）、会话断开、服务停止或伴随管道失联后，在下一次轮询（≤1 秒）隐藏横幅并清除气泡。托盘提示与窗口状态文本仍同步显示「正在被 <设备名> 控制」/「已暂停输入」。
- 悬浮横幅是 `WS_POPUP` 顶层窗口，扩展样式为 `WS_EX_TOPMOST | WS_EX_TOOLWINDOW | WS_EX_NOACTIVATE | WS_EX_LAYERED | WS_EX_TRANSPARENT`，通过 `SetWindowPos(HWND_TOPMOST, SWP_NOACTIVATE | SWP_SHOWWINDOW)` 显示，`WM_MOUSEACTIVATE` 返回 `MA_NOACTIVATE`、`WM_NCHITTEST` 返回 `HTTRANSPARENT`；不调用 `SetForegroundWindow`/`SetFocus`，不安装任何键盘/鼠标钩子，不修改光标或输入队列。横幅不会获得键盘焦点、不会进入前台、鼠标点击穿透到下层窗口，因此不干扰会话助手对当前输入桌面的 `SendInput` 注入。
- 限制：横幅属于当前用户的默认桌面；锁屏/UAC 安全桌面（Winlogon）显示期间横幅不会出现在安全桌面上，但也不会影响助手切换到该桌面继续注入。

## 5. 通信协议

默认 TCP 端口 `42051`。每个消息是一个帧：

```
+---------------------------+-----------+--------------------------+
| payload length (uint32 BE)| type (u8) | payload (length bytes)   |
+---------------------------+-----------+--------------------------+
```

- 单个 payload 最大 64 KiB；握手/控制消息为 JSON（UTF-8）；输入事件为固定头 + 变长文本的二进制格式。
- 写入使用单次 `Write`（帧头与 payload 拼在同一缓冲区），会话连接启用 `TCP_NODELAY` 与 KeepAlive。

### 5.1 帧类型

| 类型值 | 名称 | 载荷 | 方向 |
|---|---|---|---|
| `0x01` | PairRequest | JSON `{protocol, device, nonce}` | C→S |
| `0x02` | PairChallenge | JSON `{requestId, device, nonce, expiresInSec}` | S→C |
| `0x03` | PairConfirm | JSON `{requestId, approved}` | C→S |
| `0x04` | PairResult | JSON `{ok, reason}` | S→C |
| `0x05` | ClientHello | JSON `{protocol, device, nonce}` | C→S |
| `0x06` | SessionAccept | JSON `{sessionId, serverNonce, device, heartbeatMs}` | S→C |
| `0x07` | SessionReject | JSON `{reason}` | S→C |
| `0x08` | Control | JSON `{active}` | C→S |
| `0x09` | Ping | JSON `{id, ts}` | C→S |
| `0x0A` | Pong | JSON `{id, ts}` | S→C |
| `0x0B` | Clipboard | 二进制 Clipboard（文本 + SHA-256 哈希） | 双向 |
| `0x0C` | DisplayTopology | JSON `{displays: [{id, x, y, width, height, scale, primary}]}`（最多 16 块屏幕） | 双向 |
| `0x0D` | PauseState | JSON `{paused: true|false}` | S→C |
| `0x20` | Input | 二进制 InputEvent | C→S |
| `0x30` | IPCRelease（仅本地命名管道） | 空 | 服务→助手 |

`device` 结构：`{deviceId, name, fingerprint, role, appVersion}`。`fingerprint` 必须是发送方实际证书公钥指纹，否则配对/会话被拒绝。

### 5.2 InputEvent 二进制编码

```
offset size 字段
0      1    version = 1
1      1    kind: 1=KeyDown 2=KeyUp 3=MouseMove 4=MouseDown 5=MouseUp 6=Scroll 7=Zoom 8=MouseMoveAbs
2      2    flags (uint16 LE): bit0=precise scroll (触控板连续滚动)
4      2    code (uint16 LE): 键盘为 portable Key 枚举；鼠标按键 0=左 1=右 2=中 3=后退 4=前进
6      2    mods (uint16 LE): bit0 Shift, bit1 Ctrl, bit2 Alt, bit3 Meta(Cmd), bit4 CapsLock, bit5 Fn, bit6 NumPad
8      4    x (float32 LE): 鼠标相对 dx；Scroll 时为水平滚动（detents，可带小数）；MouseMoveAbs 时为接收端虚拟桌面归一化 X（0..1）
12     4    y (float32 LE): 鼠标相对 dy；Scroll 时为垂直滚动（detents，正值向上）；Zoom 时为缩放增量（正值放大，限幅 ±0.5）；MouseMoveAbs 时为归一化 Y（0..1）
16     8    seq (uint64 LE): 会话内严格递增，用于顺序与丢包/重放检测
24     8    timestampUs (int64 LE): 发送端 Unix 微秒时间戳，用于延迟诊断
32     1    textLen (0..32)
33     N    text (UTF-8): 按键产生的可打印文本（用于 KEYEVENTF_UNICODE）
```

编码总长 = `33 + textLen`。`kind` 非法、长度不符、文本非法 UTF-8 或超长都会被解码拒绝。

### 5.3 会话建立、心跳、重连与顺序

- 发送端 `Dial`：TCP 连接 → TLS 1.3 握手（固定指纹校验）→ `ClientHello` → 期待 `SessionAccept`（10 秒超时）。收到 `SessionReject` 立即报错。
- 会话建立后，发送端读循环为每次读取设置 8 秒超时；发送端每 2 秒发 `Ping`，接收端在原连接上立刻回 `Pong`，发送端据此计算 RTT。接收端读超时为 12 秒（任何帧都会刷新）。
- 任一方断开/超时：接收端调用注入器 `ReleaseAll`；发送端控制器立刻退出远程模式（恢复本机光标），关闭会话，按 0.5s、1s、2s、4s、5s 封顶的退避重连，直到用户断开或应用退出。重连成功不自动恢复远程控制，需要用户再次按下「开始控制」/热键，避免意外接管。
- 暂停同步与恢复确认：接收端在发送 `SessionAccept` 后立即发送当前 `PauseState`（建立会话时若已处于暂停也能立即获知），此后 `SetAcceptInput` 改变暂停状态时向当前活动会话推送新的 `PauseState`（`ses.pauseMu` 串行化读取与写入，保证帧顺序；断线重连会重新发送初始状态）。发送端 `Session.readLoop` 解析后更新 `Session.Paused()` 并触发 `SetPauseHandler` 回调：控制器 `onReceiverPause` 在 `paused=true` 时立即停止本地捕获（停止事件 tap、恢复光标、清空输入队列、将连接状态退回 `connected`），置 `ConnectionView.ReceiverPaused=true`、`ResumeRequired=true` 并广播状态，前端显示「已暂停」与禁用的「恢复控制」按钮，`StartControl` 也会拒绝执行；当 `paused=false`（接收端恢复输入）时，`ReceiverPaused` 清零但 `ResumeRequired` 保持为 `true`，主按钮变为可点击的「继续控制」（英文「Continue control」，恢复按钮文案为「恢复控制 / Resume control」），只有用户点击确认或按切换热键调用 `StartControl` 后才重新激活捕获并发送 `Control{active:true}`。连接断开时两个标记都会复位。
- 顺序保证：单一 TCP 连接 + 单写锁；发送端捕获回调进入有界队列，按序由单写协程发送；接收端单读循环按帧顺序调用注入器队列，注入器在锁定线程内 FIFO 执行。鼠标移动在队列满时允许丢弃以保护键盘/按键，不会重排按键顺序。序号由发送端 `Session.SendInput` 递增写入，接收端只用于校验与诊断。

### 5.4 坐标与滚动

- 会话建立后接收端立即发送 `DisplayTopology`（`0x0C`）报告本机显示器布局；发送端开始控制前也用同一帧发送本机布局。发送端用 `CGGetActiveDisplayList` + `CGDisplayBounds` 枚举 macOS 屏幕，接收端用 `EnumDisplayMonitors`（交互模式直接枚举；服务模式由会话内助手经命名管道上报）。
- 单屏行为保持不变：当双方都只有一块屏幕时（或未收到拓扑），继续使用相对位移 `KindMouseMove`、光标锁定/隐藏与 `MOUSEEVENTF_MOVE`，不启用边缘切换。
- 多屏配置（任一方超过一块屏幕）启用 `internal/multiscreen` 状态机：默认远程桌面位于本机右侧（`RemoteSide=Right`）。指针越过本机屏幕并集右边缘时切换到远程，按垂直相对位置映射到远程屏幕并集左边缘，发送归一化绝对坐标 `KindMouseMoveAbs`；远程指针越过远程左边缘时切回本机，恢复并显示光标、把本机光标放到右边缘对应高度，同时 `Control{active:false}` 释放远程按键。远程移动按双方屏幕并集尺寸比例缩放。本机状态时 CGEventTap 放行事件给 macOS 应用，远程状态时吞掉并转发。
- 光标锁定/隐藏覆盖所有活动显示器：`CGDisplayHideCursor` 按显示器计数，C 侧记录隐藏过的显示器列表并在恢复时逐个显示，避免多屏下只隐藏主屏。
- Windows 注入侧把归一化坐标换算为 0..65535 并用 `MOUSEEVENTF_MOVE | MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK` 注入，覆盖整个虚拟桌面（含负坐标显示器）；`KindMouseMove` 仍走相对路径。
- 触控板连续滚动使用 point delta 换算为 detents（约 24 px = 1 detent，带 `precise` 标志）；普通滚轮用 line delta。Windows 端按 120 units/notch 累积注入 `MOUSEEVENTF_WHEEL/HWHEEL`。
- 触控板捏合缩放从 CGEvent 手势事件（type 29，subtype 8，私有字段 113 为缩放增量）捕获为 `KindZoom`；Windows 端按 0.125 增量 = 1 notch 累积后注入 `Ctrl + MOUSEEVENTF_WHEEL`（用户已按住 Ctrl 时不重复合成）。

### 5.5 剪贴板同步

- 帧类型 `Clipboard`（`0x0B`）双向传输纯文本。载荷格式：`version(1)=1 | SHA-256(text)(32) | textLen(4, LE) | UTF-8 text`；文本上限 `protocol.MaxClipboardTextSize = MaxFrameSize - 37` 字节，保证编码后的单帧不超过 64 KiB。解码校验版本、长度、UTF-8 合法性与哈希。
- 会话建立后，两端各自轮询本地剪贴板（默认 400ms）并比对内容 SHA-256：本地变化发送 `Clipboard` 帧；收到远端文本后写入本地剪贴板并记录同一哈希，下一轮轮询不会把刚写入的文本再发回去，双向去重避免回环。空文本（清空剪贴板或非文本内容）不同步；会话启动时以当前剪贴板内容作为基线，不主动推送旧内容。
- macOS 端通过 cgo 调用 `NSPasteboard`（`internal/clipboard`）；Windows 交互模式直接使用 `OpenClipboard`/`GetClipboardData`/`SetClipboardData`（`CF_UNICODETEXT`），服务模式由会话内助手读写剪贴板并通过命名管道与服务转发，避免 Session 0 无法访问交互桌面剪贴板的问题。
- 剪贴板文本不写日志；发送失败或超出大小限制只记录错误/告警，不影响键鼠注入与心跳。

## 6. Winlogon 安全桌面注入：可行性与限制的诚实评估

### 6.1 已实现的路径

1. 服务以 `LocalSystem` 运行在 Session 0，不直接调用 `SendInput`。
2. 监督循环每 2 秒查询 `WTSGetActiveConsoleSessionId()`，找到该会话里的 `winlogon.exe` 进程，打开其令牌并 `DuplicateTokenEx(TokenPrimary)`，然后以 `CreateProcessAsUserW` 启动 `agent`，`STARTUPINFO.lpDesktop = "winsta0\\Winlogon"`；若失败则回退 `"winsta0\\Default"`。同时显式启用服务的 `SeDebugPrivilege`、`SeAssignPrimaryTokenPrivilege`、`SeIncreaseQuotaPrivilege`。
3. 助手通过受 ACL 保护的命名管道（仅 SYSTEM 和 Administrators）接收服务转发的输入帧；管道首条消息校验随机 token。
4. 助手注入线程 `LockOSThread`，每 250ms 用 `OpenInputDesktop` 获取当前输入桌面名称：
   - 登录界面/锁屏：输入桌面是 `Winlogon`；
   - 用户桌面：`Default`；
   - UAC 提升提示：切换到安全桌面（通常也是 `Winlogon` 或其变体）。
   名称变化时 `SetThreadDesktop` 切换到新桌面句柄；切换失败时记录错误并暂停注入，不把输入发到错误桌面。
5. 所有注入集中在该线程用 `SendInput` 发送。登录后用户桌面、普通应用、以及 SYSTEM 令牌下的高完整性窗口不受 UIPI 限制。

### 6.2 能做到什么（预期）

- 用户未登录时接收网络连接、完成 TLS 认证、配对审批（通过管理员 CLI）并等待输入。
- 在登录界面接收可信发送端的键鼠事件，理论上可填写密码/操作登录界面（前提是 Windows 允许 SYSTEM 助手在其 `Winlogon` 桌面句柄上成功 `SendInput`）。
- 登录后透明切换到 `Default` 桌面继续工作；UAC 安全桌面出现时尝试切换并注入。

### 6.3 不能保证或做不到什么

- **微软没有公开承诺第三方用户态程序可以向安全桌面注入输入**。不同 Windows 版本、安全策略（例如禁用安全桌面、Credential Guard、受保护进程、强化登录策略）下 `SendInput` 可能返回成功但实际被忽略，或 `OpenInputDesktop`/`SetThreadDesktop` 被拒绝。MVP 通过日志把这类情况暴露出来，而不是宣称一定成功。
- **`Ctrl+Alt+Delete`（SAS）无法通过 `SendInput` 注入**，因此无法远程触发「安全注意序列」或从某些锁屏界面调出登录框（若锁屏已显示密码框，普通按键/字符可尝试）。需要内核驱动或专用接口。
- **`SendInput` 受 UIPI 阻止时不一定返回清晰错误**：服务助手是 SYSTEM 令牌，通常不受一般 UIPI 影响，但受保护进程、安全桌面仍可能拒绝。
- **普通交互模式的 GUI 进程以当前用户完整性运行**：可以注入普通桌面应用，但无法向管理员窗口（除非自身提升）、UAC 安全桌面或登录界面注入。普通模式只用于开发测试，登录前控制必须使用服务模式。
- **快速用户切换 / 会话变化**：监督循环跟随活动控制台会话 ID；RDP 会话、远程桌面切换、多用户并发登录不是 MVP 目标。控制台会话 ID 变化时会重启助手。
- **Winlogon 界面下的配对确认**：服务没有 UI，配对必须由管理员在 Windows 上执行 `lan-input-service.exe ctl pairings` 查看 6 位码并用 `ctl approve <id>` 批准（或提前配对好）。登录前无法点击 GUI 确认。

### 6.4 验证声明

- 编译与静态检查、协议/加密单元测试、跨平台交叉编译、macOS 本机运行验证会在交付前尽量完成，并在 README「验证记录」中列出实际结果。
- Windows 服务路径涉及管理员权限安装、Session 0、登录界面与安全桌面，只有在真机（可选 `ssh win-ai`）上实际安装、登录/注销测试后才能宣称「已在安全桌面验证」。若交付时未能完成某一步，会在最终报告中明确写出「未实机验证」及原因，不写无法运行的假代码。

## 7. 扩展设计

| 方向 | 接入点 |
|---|---|
| 剪贴板同步 | 纯文本同步已实现（`FrameClipboard`，见 5.5）；图片/文件等富剪贴板格式可在同一帧类型下增加 MIME 类型扩展。 |
| 多屏坐标映射 / 跨屏边缘切换 | 已实现：`FrameDisplayTopology`（`0x0C`）双向携带布局；发送端 `CGGetActiveDisplayList` 枚举并在多屏时启用 `internal/multiscreen` 边缘状态机；接收端 `EnumDisplayMonitors` 枚举，Windows 注入使用 `KindMouseMoveAbs` 与 `MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK`。单屏配置保持原相对位移路径。 |
| 屏幕画面回传 | 独立模块（采集、编码、传输），可评估 RustDesk 的独立组件或 WebRTC；注意 AGPL 边界。 |
| 热键自定义 | 将热键从固定的 Ctrl+Option+Space 改为配置（键码 + 修饰键），Windows 端可选全局键释放。 |
| 移动端控制端 | 复用 `internal/sender` 协议包，实现触屏相对/绝对指针与软键盘文本注入；配对与信任模型不变。 |
| 免管理员配对与托盘伴侣 | 已实现：受限本地配对管道 `\\.\pipe\laninput-pairing`、`pair` CLI 与伴随控制管道 `\\.\pipe\laninput-companion`（见 4.5）；`cmd/lan-input-tray` 以普通用户权限提供托盘图标、配对审批窗口、连接状态与暂停/恢复、允许配对开关；控制激活时显示置顶、点击穿透、不激活的「正在被远程控制」悬浮横幅与托盘气泡（见 4.6）。 |
| 驱动级安全桌面 | 评估 Interception（商业授权）或自研 HID/过滤驱动，封装在 `wininject` 接口后面。 |

## 8. 参考链接

- MyGo 文档：https://mygo.run/zh/docs/getting-started 、https://mygo.run/zh/docs/bindings 、https://mygo.run/zh/docs/frontend 、https://mygo.run/zh/docs/menus
- SendInput：https://learn.microsoft.com/windows/win32/api/winuser/nf-winuser-sendinput
- OpenInputDesktop：https://learn.microsoft.com/windows/win32/api/winuser/nf-winuser-openinputdesktop
- SetThreadDesktop：https://learn.microsoft.com/windows/win32/api/winuser/nf-winuser-setthreaddesktop
- Session 0 隔离：https://learn.microsoft.com/windows/win32/services/interactive-services
- CreateProcessAsUser：https://learn.microsoft.com/windows/win32/api/processthreadsapi/nf-processthreadsapi-createprocessasuserw
- Deskflow：https://github.com/deskflow/deskflow ；Input Leap：https://github.com/input-leap/input-leap ；Barrier：https://github.com/debauchee/barrier ；RustDesk：https://github.com/rustdesk/rustdesk
- ViGEmBus：https://github.com/nefarius/ViGEmBus ；Interception：https://github.com/oblitum/Interception
- grandcat/zeroconf：https://github.com/grandcat/zeroconf ；go-winio：https://github.com/microsoft/go-winio
