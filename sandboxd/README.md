# sandboxd（独立 Go module）

- module 路径：`github.com/chenys101/pieqi/sandboxd`
- 包布局：
  - `contract/`：版本化契约（wire/stream/events/lease/write/selftest），仅依赖标准库，**不 import `pieqi/internal`**。
  - `version/`：sandboxd 制品版本与契约版本单一来源。
  - `config/`：M5-6 CLI/daemon 配置文件面（严格 JSON schema v1；`state_dir`/`pipe_name`/`user_sid`/`sandbox_sids`/`sandbox_accounts`、doctor/real_probes 显式门、lifecycle/consent 只读期望；CLI > config > 默认优先级、fail-closed 校验、脱敏摘要、无凭据字段；不创建目录/不执行探针）。示例见 `config.example.json`。
  - `lifecycle/`：M5-2a 每用户后台进程生命周期（状态机、显式同意门、登录自启抽象、单实例锁、原子状态存储、版本兼容与升级/回滚/卸载/repair）；仅可测骨架与 fake/内存/临时文件 provider，**不执行真实系统修改**。M5-2a Windows 自启适配器骨架（`WindowsScheduledTaskAutostart`/`CommandRunner`/`FakeCommandRunner`/`ExecCommandRunner` 默认 gate、任务/XML 定义、Startup 显式回退计划）见 `docs/notes/sandbox-m5-2a-windows-autostart.md`。
  - `daemon/`：M5-6 前台 daemon 宿主（显式同意/生命周期状态门、单实例锁/陈旧恢复、本地命名管道控制面、`SelfTestProvider`/doctor 适配接线、ctx/Stop 优雅关闭；不安装/不自启/不控制服务/不提权，默认不跑真实探针）。
  - `cmd/sandboxd/`：保留 `-version` / `-capabilities` 查询，新增 `run` 前台本地控制管道子命令（支持 `--config` / `--doctor-config` 与 CLI 覆盖；不安装服务、常驻由调用方/信号控制）与 `config validate --config FILE`（只读校验/打印脱敏摘要，exit 0/2）。
  - `controlpipe/`：M5-2b 命名管道控制面原型（每用户/session 唯一管道、DACL 显式拒绝沙箱 SID、对端令牌校验、服务端帧/超时/去重/并发约束、hello/LeasePlan revision/validate_write 与 `contract` 集成；不安装服务、不实现 M5-2a/M5-3）。Windows 为真实本地命名管道，非 Windows 为 stub。
  - `installer/`：M5-3 安装器前置（离线 bundle manifest/SHA-256 校验、`AuthenticodeVerifier` 接口/fake/真实只读 WinVerifyTrust（Windows 原生，非 Windows fail-closed stub）、发布者 pin/证书链/过期/撤销/降级 fail-closed、安装/升级 drain 超时 abort/显式回滚/repair/卸载幂等、ACL 计划、ACL-SID reaper、脱敏审计；`OSAdapter`/`ElevationChecker` 全程 fake/禁用占位，**不执行真实提权或系统修改**）。
  - `doctor/`：M5-4 健康 doctor 活探（`Probe` 接口/注册表 + 正反探针模型、TTL/版本/fingerprint 缓存与启动前 `EnsureFreshForStartup` 强制重验、坏缓存/时钟回拨 fail-closed、带 `checked_at`/doctor/contract/backend 版本与样本摘要的 M2-12 对齐审计记录、敏感端口/监听地址配置告警、可选真实 Windows srt-win 探针适配器）。不安装、不监听 sockets、不扫描外网、不伪造 OS 证据（ACL/网络拒绝统一 `tool_best_effort`）。
- 与主仓关系：主仓根 module `pieqi` 通过 `replace github.com/chenys101/pieqi/sandboxd => ./sandboxd` 消费本地 module；当前生产代码尚未 import 该契约（M5-2b 接线时再引入）。
- 版本 tag：`sandboxd/vX.Y.Z`（独立于主仓 tag；本票不打 tag、不 push）。
- 测试（nested module 不会被根 `go test ./...` 自动带入，需显式跑）：

```bash
cd sandboxd && go test ./... -count=1
```

- 范围：M5-1 只落地 module 骨架 + 版本化契约/能力协商/LeasePlan revision 握手；M5-2a 落地 `lifecycle/` 状态机与可测骨架（不安装真实组件）；M5-2b 增加 `controlpipe/` 控制面原型（见 `docs/notes/sandbox-m5-2b-control-pipe.md`）；M5-3 增加 `installer/` 核心模型与 dry-run（见 `docs/notes/sandbox-m5-3-installer.md`；真实只读 WinVerifyTrust 见 `docs/notes/sandbox-m5-3-authenticode.md`，M5-0A 真实证书签名正例与真实提权仍待后续票）。M5-4 增加 `doctor/`（见 `docs/notes/sandbox-m5-4-doctor.md`；真实 srt-win 探针需显式 `PIEQI_M5_4_RUN_REAL_PROBE=1`，默认单测不调用）。M5-6 增加前台 daemon 宿主与 CLI/config 配置面（见 `docs/notes/sandbox-m5-6-daemon-host.md`、`docs/notes/sandbox-m5-6-daemon-config.md`）。详见 `docs/notes/sandbox-m5-1-module.md`、`docs/notes/sandbox-m5-2a-lifecycle.md`、`docs/notes/sandbox-m5-2a-windows-autostart.md`、`docs/notes/sandbox-m5-2b-control-pipe.md`、`docs/notes/sandbox-m5-4-doctor.md`。
