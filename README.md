# backup-retention-engine

祖父—父—子（GFS）式备份快照保留引擎。对一组带时间点、来源、标签和可选锁定
截止时间的备份快照，按策略给出**保留 / 删除**决定，并通过崩溃安全的删除日志
执行删除。

- 只依赖 Go 标准库，模块声明 `go 1.27`，无第三方依赖。
- 时区用**固定偏移**表示（如 UTC+8），不读取系统时区数据库，离线环境行为确定。
- `Plan` 是纯函数：输入当前时刻、快照列表和策略，输出每份快照的去留与原因，
  无副作用、不修改输入、同输入同输出。
- 时间通过注入的 `Clock` 获得，测试与演示使用冻结的假时钟，完全离线可复现。

## 目录结构

```
retention/                 引擎包（库代码）
  errors.go                哨兵错误
  types.go                 Snapshot / Policy / Decision / PlanResult 等类型
  clock.go                 Clock 接口、系统时钟与假时钟
  plan.go                  纯函数 Plan 与分桶规则
  store.go                 Store 接口与内存实现
  journal.go               崩溃恢复用的追加式删除日志（WAL）
  engine.go                Engine：Apply / SetLock / Delete
  *_test.go                离线单元测试（含题目全部固定样例）
cmd/retention-demo/        离线演示程序，打印两组策略与锁边界变体的决定
docs/DESIGN.md             规则规格、设计抉择与固定样例逐步推演
```

## 快速开始

```bash
go test ./...                 # 全部离线测试，带竞态检测可加 -race
go test ./... -cover          # 覆盖率
go run ./cmd/retention-demo   # 运行固定样例演示
go vet ./...
gofmt -l .
```

## 最小用法

```go
import (
    "context"
    "time"

    "backup-retention-engine/retention"
)

cfg := retention.Config{Offset: 8 * time.Hour}            // UTC+8 固定偏移
clock := retention.NewFakeClock(planTime)                  // 生产代码用 retention.SystemClock{}
journal, _ := retention.OpenJournal("/var/lib/backup/journal.log")
store := retention.NewMemoryStore(snapshots...)            // 也可实现 retention.Store 接真实后端

engine, _ := retention.NewEngine(store, journal, clock, cfg) // 打开时自动重放未完成的删除

// 1. 只做规划（纯函数，可独立使用）
plan, err := retention.Plan(clock.Now(), snapshots,
    retention.Policy{LastN: 2, Days: 3, Weeks: 2, Months: 2, Years: 1}, cfg)

// 2. 执行删除：执行时刻重新检查锁与标签，删除前先写日志
report, err := engine.Apply(context.Background(), policy, snapshots)
// report.Deleted / report.Skipped 分别给出已删除与因保护而跳过的快照

// 3. 锁只能延长；被锁快照直接删除返回 ErrLocked
_ = engine.SetLock(ctx, "s06", time.Now().Add(30*24*time.Hour))
err = engine.Delete(ctx, "s06") // retention.ErrLocked
```

## 对外入口

| 入口 | 说明 |
| --- | --- |
| `Plan(now, snapshots, policy, cfg)` | 纯函数，返回每份快照的 `Decision`（去留 + 原因）与 `Warning` |
| `Engine.Apply(ctx, policy, snapshots)` | 以执行时刻重新规划并重检锁/标签，日志先行地执行删除，报告删除与跳过 |
| `Engine.SetLock(ctx, id, until)` | 延长锁截止时间；缩短/解除返回 `ErrLockShortening` |
| `Engine.Delete(ctx, id)` | 删除单份快照；仍在锁定期返回 `ErrLocked`，截止时刻等于当前时刻视为已失效 |

哨兵错误：`ErrInvalidPolicy`、`ErrEmptyPolicy`、`ErrLockShortening`、
`ErrLocked`、`ErrNotFound`。

## 规则一览（完整规格见 [docs/DESIGN.md](docs/DESIGN.md)）

1. **受保护快照**：带 `keep` 标签，或当前时刻严格早于 `LockUntil`。一律保留，
   不参与任何规则、不占名额、不影响桶选择。
2. 其余快照按时间从新到旧排序；时间相同则 ID 字典序更大者更新。
3. 五条规则各自独立扫描，保留集合取并集，原因可叠加：
   - `LastN`：最新 N 份；
   - `Days/Weeks/Months/Years`：每个本地日 / ISO 周年桶 / 月 / 年只留最新一份，
     记满规定桶数为止；没有快照的时间段不占桶数。
4. 不同来源分别计算、名额互不占用；空字符串来源也是独立来源。
5. 周桶键是 **(ISO 年, ISO 周号)** 复合键，跨年周号不会混淆。
6. 五个计数全为 0 返回 `ErrEmptyPolicy`（防止误配置清空全部未保护快照）；
   任一计数为负返回 `ErrInvalidPolicy`。两种情况下 Plan 与 Apply 都不删除任何快照。

## 输出内容约束

`Plan` 结果、`ApplyReport` 与删除日志只包含快照 ID、来源和原因/操作码，
**不输出任何备份文件路径**。
