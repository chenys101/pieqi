# sandboxd（独立 Go module）

- module 路径：`github.com/chenys101/pieqi/sandboxd`
- 包布局：
  - `contract/`：版本化契约（wire/stream/events/lease/write/selftest），仅依赖标准库，**不 import `pieqi/internal`**。
  - `version/`：sandboxd 制品版本与契约版本单一来源。
  - `lifecycle/`：M5-2a 每用户后台进程生命周期（状态机、显式同意门、登录自启抽象、单实例锁、原子状态存储、版本兼容与升级/回滚/卸载/repair）；仅可测骨架与 fake/内存/临时文件 provider，**不执行真实系统修改**。
  - `cmd/sandboxd/`：M5-1 最小入口骨架（仅 `-version` / `-capabilities` 查询占位；不常驻、不监听、不建管道、不安装）。
  - `controlpipe/`：M5-2b 命名管道控制面原型（每用户/session 唯一管道、DACL 显式拒绝沙箱 SID、对端令牌校验、服务端帧/超时/去重/并发约束、hello/LeasePlan revision/validate_write 与 `contract` 集成；不安装服务、不实现 M5-2a/M5-3）。Windows 为真实本地命名管道，非 Windows 为 stub。
- 与主仓关系：主仓根 module `pieqi` 通过 `replace github.com/chenys101/pieqi/sandboxd => ./sandboxd` 消费本地 module；当前生产代码尚未 import 该契约（M5-2b 接线时再引入）。
- 版本 tag：`sandboxd/vX.Y.Z`（独立于主仓 tag；本票不打 tag、不 push）。
- 测试（nested module 不会被根 `go test ./...` 自动带入，需显式跑）：

```bash
cd sandboxd && go test ./... -count=1
```

- 范围：M5-1 只落地 module 骨架 + 版本化契约/能力协商/LeasePlan revision 握手；M5-2a 落地 `lifecycle/` 状态机与可测骨架（不安装真实组件）；M5-2b 增加 `controlpipe/` 控制面原型（见 `docs/notes/sandbox-m5-2b-control-pipe.md`）；安装器、ACL 物化与同句柄写归属留 M5-3 等后续票。详见 `docs/notes/sandbox-m5-1-module.md`、`docs/notes/sandbox-m5-2a-lifecycle.md`。
