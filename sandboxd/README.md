# sandboxd（独立 Go module）

- module 路径：`github.com/chenys101/pieqi/sandboxd`
- 包布局：
  - `contract/`：版本化契约（wire/stream/events/lease/write/selftest），仅依赖标准库，**不 import `pieqi/internal`**。
  - `version/`：sandboxd 制品版本与契约版本单一来源。
  - `cmd/sandboxd/`：M5-1 最小入口骨架（仅 `-version` / `-capabilities` 查询占位；不常驻、不监听、不建管道、不安装）。
- 与主仓关系：主仓根 module `pieqi` 通过 `replace github.com/chenys101/pieqi/sandboxd => ./sandboxd` 消费本地 module；当前生产代码尚未 import 该契约（M5-2b 接线时再引入）。
- 版本 tag：`sandboxd/vX.Y.Z`（独立于主仓 tag；本票不打 tag、不 push）。
- 测试（nested module 不会被根 `go test ./...` 自动带入，需显式跑）：

```bash
cd sandboxd && go test ./... -count=1
```

- 范围：M5-1 只落地 module 骨架 + 版本化契约/能力协商/LeasePlan revision 握手；daemon 生命周期、命名管道/DACL、安装器、ACL 物化与同句柄写归属留 M5-2a/M5-2b/M5-3 等后续票。详见 `docs/notes/sandbox-m5-1-module.md`。
