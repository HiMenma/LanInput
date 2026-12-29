# Mac ↔ Windows 真机端到端验证清单

本清单用于在真机（macOS 发送端 + Windows 接收端，例如 `win-ai` / `192.168.2.106`）上验证
**配对、心跳重连、输入注入** 三条链路。每一步都给出操作命令、预期现象和日志检查点。

> **验证状态约定**
> - **【需人工验证】**：必须在真机上由人操作并观察结果，当前开发环境无法替代。
> - **【自动化已验证】**：在本仓库环境通过 `go test` / `go vet` / 交叉编译验证。
> - 本文档不把未执行的真机步骤写成“已验证”。第 6 节只记录实际跑过的自动化命令。

---

## 0. 当前环境只读观察（2026-12-29，仅作背景，不作为验证结论）

通过 `ssh win-ai` 只读查看（未改动任何文件、未重启服务）：

- `LanInputService` 状态为 `Running`，可执行文件路径 `C:\Program Files\LanInput\lan-input-service.exe`。
- 服务进程存在两个：Session 0 的 supervisor 与 Session 1 的 agent（`lan-input-service.exe`）。
- `C:\ProgramData\LanInput` 存在：`identity.json`、`peers.json`、`config.json`（内容 `{"metaAsCtrl": false}`）、
  `service.log`、`agent.log`；`%LOCALAPPDATA%\LanInput\interactive` 不存在（当前未用过交互模式）。
- `service.log` 最近记录显示：服务重启后 agent 启动并认证成功，随后有一条来自 `192.168.2.103` 的会话记录。
- **本次代码改动尚未部署到 win-ai**，win-ai 上运行的是旧构建；部署步骤见第 1 节，需人工执行。

---

## 1. 环境与前置条件

| 项 | 值 |
|---|---|
| macOS 发送端 | 本机，数据目录 `~/Library/Application Support/LanInput`（可用 `LANINPUT_DATA_DIR` 覆盖） |
| Windows 接收端 | `win-ai`（`192.168.2.106`），登录用户名 `Menma`，可 `ssh win-ai` |
| 端口 | TCP `42051`（配对/控制/输入）、UDP `5353`（mDNS，可选） |
| macOS 权限 | 系统设置 → 隐私与安全性：**辅助功能** + **输入监控** 均授予 LanInput；首次局域网访问允许“本地网络” |
| Windows 网络 | 当前网络配置为 **专用/域**；防火墙放行 TCP 42051 与 UDP 5353（见下） |

### 1.1 Windows 防火墙（管理员 PowerShell，一次即可）

```powershell
New-NetFirewallRule -DisplayName "LanInput TCP 42051" -Direction Inbound -Action Allow `
  -Protocol TCP -LocalPort 42051 -Profile Private,Domain -RemoteAddress LocalSubnet
New-NetFirewallRule -DisplayName "LanInput mDNS UDP 5353" -Direction Inbound -Action Allow `
  -Protocol UDP -LocalPort 5353 -Profile Private,Domain -RemoteAddress LocalSubnet
```

### 1.2 构建并部署新版本（【需人工验证】）

```bash
# 在 macOS 仓库根目录
export PATH="/opt/homebrew/bin:$(go env GOPATH)/bin:$PATH"

# Windows 交叉编译（无 cgo）
mkdir -p build/windows
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" \
  -o build/windows/lan-input-service-amd64.exe ./cmd/lan-input-service

# 部署前先停服务（需要 win-ai 上的管理员权限）
ssh win-ai "powershell -NoProfile -Command \"Stop-Service LanInputService\""
scp build/windows/lan-input-service-amd64.exe win-ai:C:/ProgramData/lan-input-service-new.exe
ssh win-ai "powershell -NoProfile -Command \"Copy-Item C:\ProgramData\lan-input-service-new.exe 'C:\Program Files\LanInput\lan-input-service.exe' -Force; Start-Service LanInputService; (Get-Service LanInputService).Status\""

# macOS 构建发送端
CGO_ENABLED=1 mygo build
```

> 注意：`install` 记录的是当前 exe 的绝对路径；替换 `C:\Program Files\LanInput\lan-input-service.exe` 后不需要重装，
> 但服务重启后才会加载新二进制。也可以直接用管理员终端在 win-ai 本地执行 `go build`。

### 1.3 日志与状态位置

| 位置 | 路径 | 说明 |
|---|---|---|
| macOS 发送端日志 | `~/Library/Application Support/LanInput/sender.log` | 配对、会话、重连、输入发送 |
| Windows 交互模式 | `%LOCALAPPDATA%\LanInput\interactive\interactive.log` | 交互模式日志（控制台同步输出） |
| Windows 服务 | `C:\ProgramData\LanInput\service.log` | 服务、接收端、配对、会话、agent 监督 |
| Windows 服务 agent | `C:\ProgramData\LanInput\agent.log` | Session 1 helper 的注入与桌面切换日志 |
| Windows 服务状态 | `lan-input-service.exe ctl status`（管理员） | 监听、配对开关、暂停状态、当前会话、事件计数、序列缺口 |
| Windows 待配对 | `lan-input-service.exe ctl pairings`（管理员） | 待批准请求、6 位验证码、来源地址、过期时间 |

---

## 2. 关键注意点：win-ai 上服务模式与交互模式的切换

**两种模式的数据目录不同，身份密钥也不同：**

| 模式 | 数据目录 | 身份/信任文件 |
|---|---|---|
| Windows 服务（LocalSystem） | `C:\ProgramData\LanInput` | `identity.json`、`peers.json`、`config.json` |
| 交互模式（当前用户） | `%LOCALAPPDATA%\LanInput\interactive` | `identity.json`、`peers.json` |

必须遵守：

1. **切换模式后，macOS 端必须重新配对。**
   - 从服务切到交互（或反过来）后，Windows 端指纹/信任列表都变了：
     macOS 会报 `untrusted device` 或 `server fingerprint mismatch`，并进入 `error` 状态停止重连。
   - 正确操作：在 macOS 设备列表对该设备点 **移除**（两次确认），确认 Windows 端新进程已启动后，再点 **配对** 重新走 6 位码流程。
   - 不要把 `identity.json` / `peers.json` 在两种模式之间复制；同一时间只运行一种模式（都要占用 TCP 42051）。
2. **不能通过 ssh 启动交互模式。**
   - Windows OpenSSH 会话没有交互桌面会话，`SendInput` 注入不到用户桌面；且交互模式的配对批准依赖控制台 stdin 输入 `y`。
   - 正确做法：在 win-ai 本地控制台（或 RDP 登录后的桌面）打开 PowerShell 运行 `.\lan-input-service.exe interactive`。
   - `ssh win-ai` 只用于**查看日志、服务状态、复制文件**，不要用 `ssh win-ai "lan-input-service.exe interactive"` 做验证。
3. 切换前先停止当前模式：服务用 `lan-input-service.exe stop`；交互模式在控制台按 `Ctrl+C`。
4. 交互模式不能注入登录界面、锁屏、UAC 安全桌面（当前用户完整性级别限制）；这些场景必须用服务模式验证。

---

## 3. 场景 A：交互模式端到端（【需人工验证】）

在 win-ai 的**本地桌面会话**（不是 ssh）中打开 PowerShell：

```powershell
cd "C:\Program Files\LanInput"
.\lan-input-service.exe stop          # 若服务在运行，先停掉
.\lan-input-service.exe interactive   # 使用默认数据目录 %LOCALAPPDATA%\LanInput\interactive
```

启动横幅应显示 device、fingerprint、listening `0.0.0.0:42051`、data dir、log file，以及
“interactive data dir differs from the service … pair again” 的提示。

### A1. 配对（正常流程）

1. macOS 打开 LanInput，等待设备列表出现 win-ai（mDNS 不可用时手动添加 `192.168.2.106:42051`）。
2. macOS 点 **配对**；macOS 弹窗显示 6 位验证码，Windows 控制台打印 `=== PAIRING REQUEST ===` 与同一 6 位码。
3. 在 Windows 控制台输入 `y` 回车；macOS 点 **匹配，确认配对**（两侧都在 120 秒内）。
4. 预期：
   - macOS 提示配对完成并自动连接，状态变为已连接；
   - `sender.log` 出现 `pairing challenge from ...: code ...`、`pairing complete with ... in ...ms`、`session ... established with ... (heartbeat 2000ms)`、`connected to ... (session ...)`；
   - `interactive.log` 出现 `pairing request ... from ...: code ...; waiting for local approval`、`pairing ... approved: ... is now trusted`、`session ... started for ...`。
5. 在 `interactive.log` 中确认 `pairing request` 的来源地址是 macOS 的 IP。

### A2. 配对拒绝与超时

- 再次对已配对设备测试前，先在 macOS **移除** 该设备（会断开并删除信任）。
- 发送端拒绝：macOS 弹窗点 **不匹配，拒绝** → Windows 控制台不输入（或任意非 `y`）→ 双方日志出现拒绝原因，`peers.json` 不新增。
- 接收端拒绝：Windows 控制台输入 `n` → macOS 日志显示 `pairing was not approved: rejected on receiver`。
- 超时：macOS 点 **配对** 后双方都不确认 → 约 120 秒后 macOS 报“配对超时”；`interactive.log` 出现 `pairing ... rejected: pairing timed out`。
- 预期：以上场景均不写入信任列表；`Get-Content .\peers.json` 无新增指纹。

### A3. 输入注入

1. macOS 点 **开始远程控制**（或 `Ctrl+Option+Space`）。
2. 预期：macOS 光标锁定/隐藏；Windows 控制台/记事本中出现键盘输入。
3. 逐项验证：
   - 普通字母/数字/符号；中文或非 ASCII 文本（Unicode 注入）；
   - `Command`/`Control` → Windows `Ctrl`、`Option` → `Alt`、`Shift` → `Shift`；
   - 鼠标移动、左/右键单击、滚轮滚动、触控板捏合缩放（应为 Ctrl+滚轮）；
   - 记事本中按住某键时，在 macOS 点 **停止** 或按 `Ctrl+Option+Esc`，Windows 端不应出现卡键（注入器 `ReleaseAll`）。
4. 日志检查点：
   - `interactive.log`：`session ... control active=true`、`session ... control active=false`、`session ... ended after ... (N events injected, lastSeq=..., gaps=0)`；
   - `agent.log` 不适用（交互模式无 agent）；`service.log` 不适用。
5. 预期限制：`Ctrl+Alt+Delete` 不支持；交互模式在锁屏/UAC 安全桌面无效（属预期，不算失败）。

### A4. 交互模式下的心跳与断线

- 保持连接 30 秒以上：macOS UI 应持续显示延迟（心跳 RTT），`sender.log` 不应出现 `heartbeat timeout`。
- 在 Windows 控制台按 `Ctrl+C` 结束交互进程：
  - macOS 日志应出现 `session with ... ended: EOF; reconnecting`，随后出现 `reconnecting to ... in 500ms (attempt 1)`、`connect attempt N ... failed`（每次失败间隔按 0.5s→1s→2s→4s→5s 递增，5s 封顶）；
  - UI 状态显示“连接中断，正在重连”；
  - 重新启动 `interactive` 后，macOS 应自动重连成功，且**不会自动恢复远程控制**（需再次点开始）；
  - 重连后重新点开始，输入应恢复正常。

---

## 4. 场景 B：服务模式端到端（【需人工验证】）

在 win-ai 上先停止交互模式（控制台 `Ctrl+C`），再以**管理员** PowerShell 操作：

```powershell
cd "C:\Program Files\LanInput"
.\lan-input-service.exe install     # 首次需要；已安装可跳过
.\lan-input-service.exe start
.\lan-input-service.exe status
.\lan-input-service.exe ctl status
```

预期 `ctl status`：`receiver : running=true listen=[::]:42051 allowPairing=true acceptInput=true ...`；
`service.log` 新增 `config: allowPairing=true acceptOnStart=true heartbeat=2000ms metaAsCtrl=...`、
`device "..." ...`、`session agent launched`、`session agent connected`。

> 切换提示：从交互模式切到服务模式后，macOS 端必须 **移除设备并重新配对**（见第 2 节）。

### B1. 服务模式配对

1. macOS 点 **配对**，记下 6 位验证码。
2. 立即在 win-ai 管理员 PowerShell 执行：

```powershell
.\lan-input-service.exe ctl pairings
# 对比 code 字段与 macOS 显示的 6 位码
.\lan-input-service.exe ctl approve <request-id>
```

3. 预期：macOS 自动连接；`service.log` 出现 `pairing request ... code ...; waiting for local approval`、
   `local decision for pairing ...: true`、`pairing ... approved`；`ctl status` 的 `trustedPeers` 增加。
4. 也验证 `ctl reject <request-id>` 和 120 秒超时路径。

### B2. 服务模式输入注入与暂停

1. macOS 点 **开始远程控制**，验证键盘、鼠标、滚轮、缩放同 A3。
2. 按住一个键时，在 win-ai 管理员 PowerShell 执行：

```powershell
.\lan-input-service.exe ctl pause
```

3. 预期：`ctl status` 显示 `acceptInput=false`、`controlActive=false`；`service.log` 出现
   `input acceptance set to false`；Windows 端已按下的键/鼠标被释放；此后发送的输入不再注入。
4. 执行 `.\lan-input-service.exe ctl resume`：`acceptInput=true`，但发送端**必须再次点开始远程控制**才会注入
   （`session ... control active=true` 再次出现）；`service.log` 出现 `session ... requested control while input is paused; ignoring` 说明暂停期间请求被忽略。
5. `ctl status` 应显示 `events=... lastSeq=... gaps=0`（`gaps` 非 0 时 `service.log` 有 `sequence gap` 告警）。

### B3. 服务模式下的心跳与重连

1. **接收端重启**：管理员 PowerShell 执行 `.\lan-input-service.exe stop`，等 3 秒后 `start`。
   - macOS：先显示 `session with ... ended: EOF; reconnecting`，随后按退避重连；服务启动后自动连上（不自动恢复控制）。
   - `service.log`：`lan-input service ... starting`、`session agent launched/connected`、`session ... started for ...`。
2. **发送端休眠/断网**：让 macOS 睡眠 > 12 秒或断开 Wi-Fi 后恢复。
   - `service.log` 应出现 `session ... heartbeat timeout: no frames from "..." for 12s`，随后
     `session ... ended after ... (N events injected, lastSeq=..., gaps=...)`，并调用 `ReleaseAll`。
   - macOS 唤醒后自动重连（退避 0.5s→1s→2s→4s→5s 封顶）。
3. **致命错误**：在 macOS 移除信任（或替换 Windows 的 `identity.json` 后重启服务）→ macOS 日志
   `connect attempt N ... failed: ... fingerprint mismatch` 或 `untrusted device`，状态变为 `error` 且不再重试；
   移除设备后重新配对恢复。
4. **自定义心跳间隔 > 4 秒**（本次修复点）：在 `C:\ProgramData\LanInput\config.json` 加
   `"heartbeatMs": 5000`，重启服务后配对连接，保持会话 > 20 秒：
   - 预期会话不断开（发送端读超时 `max(8s, 3×5s)=15s`，接收端读超时 `max(12s, 3×5s)=15s`）；
   - `sender.log` 会话建立行显示 `(heartbeat 5000ms)`；
   - 旧版本在心跳间隔 > 8s 时会误判断线，本次应不再出现。

### B4. 服务模式安全桌面（【需人工验证】）

- 锁定 Windows（`Win+L`）后从 macOS 发起控制：服务模式 helper 应切换到 Winlogon 桌面并注入；
  观察 `agent.log` 的 `input desktop switched "Default" -> "Winlogon"`。
- 交互模式做同样操作应失败（属预期）。
- `Ctrl+Alt+Delete` 始终不支持（属预期）。

---

## 5. 本次代码改动的日志检查点速查

| 事件 | 端 | 日志关键字 |
|---|---|---|
| 配对请求到达 | 接收端 | `pairing request <id> from "<name>" (<addr>, <fp>): code <6位>; waiting for local approval` |
| 配对被拒绝（禁用/过多/指纹/无效/通道绑定） | 接收端 | `pairing request from ... rejected: ...` |
| 配对结果 | 接收端 | `pairing <id> approved: ...` 或 `pairing <id> rejected: <reason>` |
| 配对失败/取消（含耗时） | 发送端 | `pairing with "<name>" (<addr>) failed after <dur>: ...` / `pairing with ... cancelled after ...` |
| 配对成功（含耗时） | 发送端 | `pairing complete with "<name>" (<fp>) in <dur>` |
| 会话建立（含心跳间隔） | 发送端 | `session <id> established with "<name>" at <addr> (heartbeat <ms>ms)` |
| 会话开始/结束（含统计） | 接收端 | `session <id> started for ...` / `session <id> ended after <dur> (N events injected, lastSeq=..., gaps=...)` |
| 会话被 busy 拒绝 | 接收端 | `session rejected for "<name>" (<fp>): busy (active session <id>)` |
| 控制开关 | 接收端 | `session <id> control active=true/false` |
| 心跳超时（发送端） | 发送端 | `session with "<name>" ended: heartbeat timeout: no frames from receiver for <dur>; reconnecting` |
| 心跳超时（接收端） | 接收端 | `session <id> heartbeat timeout: no frames from "<name>" for <dur>` |
| 重连退避 | 发送端 | `reconnecting to "<name>" (<addr>) in <delay> (attempt <n>)` |
| 连接尝试失败 | 发送端 | `connect attempt <n> to "<name>" (<addr>) failed: ...` |
| 序列缺口 | 接收端 | `session <id> sequence gap: expected <seq>, got <seq> (<n> missing)` |
| 注入失败（3 秒节流） | 接收端 / agent | `session <id> inject failed: ...` / `agent: inject failed: ...` |
| 注入器激活失败（如 helper 未连接） | 接收端 | `session <id>: injector set active true: ...`（此时 `ctl status` 的 `controlActive` 保持 `false`，不会注入） |
| 服务配置 | 服务 | `config: allowPairing=... acceptOnStart=... heartbeat=<ms>ms metaAsCtrl=...` |
| 交互模式数据目录提示 | 交互模式 | `interactive data dir differs from the service (...)` |

---

## 6. 自动化验证记录（实际执行）

执行环境：macOS arm64，Go 1.27.5。

```bash
CGO_ENABLED=1 go test -race -count=1 ./...   # 通过
go test ./...                                 # 通过
go vet ./...                                  # 通过
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet ./... && \
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./...   # 通过
```

本次新增/补充的自动化覆盖：

- `internal/sender/sender_internal_test.go`：心跳读超时推导 `max(8s, 3×interval)`（含 9s/30s 间隔）。
- `internal/receiver/config_internal_test.go`：接收端读超时推导 `max(12s, 3×interval)`。
- `internal/receiver/server_test.go`：发送端静默后接收端按心跳超时断开会话、写日志并 `ReleaseAll`；握手卡住时 `Close` 能立即返回。
- `internal/sender/integration_test.go`：配对超时（接收端未批准）返回明确原因、不写信任、清理 pending；注入器激活失败时 `ControlActive` 保持 false 且不注入，helper 恢复后重新激活成功。
- `controller_test.go`：重连退避表（0.5s→1s→2s→4s→5s 封顶）、致命错误分类、断线后自动重连恢复（含重连日志）。

**未覆盖（必须真机人工验证）**：真实 macOS CGEventTap 捕获、真实 Windows `SendInput` 注入、
Windows 服务 Session 0/1 helper、锁屏/UAC 安全桌面、win-ai 服务/交互模式切换。

---

## 7. 真机验证记录（人工填写）

| 步骤 | 结果（通过/失败） | 证据（日志行/截图） | 日期 | 操作人 |
|---|---|---|---|---|
| A1 交互模式配对 | 未验证 | | | |
| A2 配对拒绝/超时 | 未验证 | | | |
| A3 交互模式输入注入 | 未验证 | | | |
| A4 交互模式心跳/断线重连 | 未验证 | | | |
| B1 服务模式配对 | 未验证 | | | |
| B2 服务模式输入注入/pause/resume | 未验证 | | | |
| B3 服务模式心跳/重连/自定义心跳 | 未验证 | | | |
| B4 服务模式安全桌面 | 未验证 | | | |
| 服务 ↔ 交互切换后重新配对 | 未验证 | | | |
