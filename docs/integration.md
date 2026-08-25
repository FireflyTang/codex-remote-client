# 真实 Host CLI 联调

该套件只经过已构建的 Linux CLI 和真实 Host 的公开 WebSocket 协议；不会导入 Host
代码、启动/重启 Host，或依赖 Fake Host。测试在本机 `127.0.0.1` 随机端口建立纯 TCP
forward 到 `CODEX_REMOTE_INTEGRATION_HOST`（默认 `codex-remote-linux:80`），因此 CLI
仍以 `--direct-url` 测试其 loopback 开发接缝。

```bash
make integration-smoke
```

Smoke 为只读：`GetHost`（协议 1.1、READY、capabilities）、目录与 Codex 列表。每次
执行均将 stdout/stderr 留在 `.work/integration/run-*`，不含认证资料。

```bash
CODEX_REMOTE_INTEGRATION_WORKSPACE_ROOT=/path/to/my-owned-empty-parent make integration-full
```

Full 必须明确指定一个已存在、归调用者所有且可由 Host 访问的 workspace parent。测试仅会
在该目录下创建两个唯一 `run-*` 子目录，绝不会把用户提供的目录本身作为 Codex cwd，也不
会触碰已有 Codex cwd；结束时只删除这些本机创建的子目录，并只 unmanage 它们对应的 Codex。
启动及结束时还会回收先前中断遗留的 managed test Codex，但筛选同时要求 cwd 是该 root 的
直接 `run-*` 子目录且 title 以 `CLI integration` 开头；root 外或 title 不匹配的任何 Codex
绝不会被该套件修改。
Full 先精确要求 `workspace` feature 和五项非零 workspace limits，再执行 `MANAGED →
UNMANAGED`、history，以及未管理 Codex 的 workspace 读写、revision/token、普通文件与 ZIP
上传下载，并创建第二个 Codex 验证隔离。每条 CLI 命令都是一个新进程，因此后续 history
也同时验证了客户端重连后的状态连续性。Host 未声明/实现所需
workspace 能力时，Full 会明确失败，而不是把它当作 smoke 成功。套件没有删除 RPC，因此不会尝试删除远端目录；只可由调用者
清理由其显式提供的自有工作目录。

隔离检查会要求两个 `GetWorkspace.workspaceRoot` 均非空且不同，并确认 isolated Codex
不会列出主 workspace 写入的 `integration.txt`。ZIP 检查不仅读取 Host 解压后的
`tree/nested/note.txt`，还会下载 `tree` 为本机 ZIP，并在本地核对该归档条目的精确字节。

Full 还会将主 Codex 重命名，并同时核对 response 与 `ListCodexes` 中的 ID、thread/session、
cwd 不变且 title 更新。isolated Codex 会在显式 Unmanage 后才 Forget；测试要求其 ID 从
`ListCodexes` 消失且后续 `GetWorkspace` 返回 Codex-not-found。协议要求 Host 为该 cwd 返回
native session candidate；Full 会将缺失视为 Host lifecycle violation，并要求 candidate 为
`RESUMABLE` 且 `managedCodexId` 为空。

默认 Full 验证 `MANAGED → UNMANAGED`，并确认 Unmanage 不妨碍 workspace。若 Host 的测试环境已将租约设为短
时长，可额外传入 `CODEX_REMOTE_INTEGRATION_EXPIRING_SOON_TIMEOUT=45s`，套件会轮询并
要求出现第三态 `EXPIRING_SOON` 后再继续；这避免日常联调无谓等待生产租约超时。

真实模型调用另需单独确认：

```bash
CODEX_REMOTE_INTEGRATION_WORKSPACE_ROOT=/path/to/my-owned-empty-parent \
CODEX_REMOTE_INTEGRATION_REAL_TURN=1 make integration-full
```

该调用的 prompt 极小、禁止工具和文件修改；它在原 `UNMANAGED` Codex ID 上运行，且 Full
会先确认 `StartTurn` 将同一 ID 恢复为 `MANAGED`，再在 turn 活动期确认 workspace 为 BUSY，
然后发送 interrupt 并读取 history。网络、Host 或 CLI 失败时请保留 run 目录，
从失败命令对应的 `.stdout`/`.stderr` 和 `.meta.json` 开始定位。后者记录稳定 request ID、
20 秒 deadline、握手是否完成和命令是否获得终态；request ID 含本次 evidence `run-*` ID，
不会与下一次 Full 运行冲突；握手完成后超时会明确标为
`RPC_NO_TERMINAL_AFTER_HANDSHAKE`。
