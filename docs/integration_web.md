# 真实 Host Web 联调

这是和 `tests/web_blackbox` 分开的真实 Host 浏览器联调。它只经过公开 WebSocket
协议：浏览器仍连 `ws://127.0.0.1:PORT/connect`，harness 再透明转发到真实 Host，
因此不需要在浏览器中运行 Tailnet 或修改 Host。

默认目标是 `codex-remote-linux:80`；可用环境变量覆盖：

```bash
CODEX_REMOTE_INTEGRATION_HOST=devbox.example.ts.net:80 \
scripts/integration-real-web.sh
```

`CODEX_REMOTE_INTEGRATION_CHROMIUM` 可指定 Chromium 可执行文件。脚本会构建 Web
产物、安装独立的 Playwright 依赖，然后运行测试。运行证据写到
`tests/web_integration/.work/`（已忽略）：每个 run 目录权限为 `0700`，`events.jsonl`
权限为 `0600`，包含代理/preview 生命周期、PASS/FAIL 和脱敏的断言摘要。目标地址及
preview 日志会被脱敏；这不是对任意外部工具输出的绝对无敏感信息保证，因此不要把密钥
放进环境变量、测试目录或 Host 日志。

默认 smoke 是只读的：确认 v1.1 Host 已就绪，经 loopback seam 连接，列出并选择至少
两个既有 Codex，并收到两者的 `ListHistory` 响应，再在页面 reload 后重新连接。Host
必须预先保留至少两个可列出的 managed Codex；它们可以没有历史 turn，但 `ListHistory`
必须可用。它不会创建 Codex、
导入 session、启动或停止 turn，也不会改 workspace。

需要验证项目文件协议时，必须显式开启 full，并且把可变的既有测试目标写清楚：

```bash
CODEX_REMOTE_INTEGRATION_FULL=1 \
CODEX_REMOTE_INTEGRATION_CODEX_ID='existing-codex-id' \
CODEX_REMOTE_INTEGRATION_TEST_WORKSPACE='/explicit/test/workspace' \
scripts/integration-real-web.sh
```

Full 不会创建 session 或 turn；它只在指定 Codex 的 workspace 内上传带时间戳的测试
文件，读取、保存后重读、下载，另上传 ZIP 并浏览解压目录。它还要求 Host 预先已有
一个活跃 managed Codex，用来确认 UI 变为只读；测试不会让该 agent 开始、停止或响应。
任何上传前，full 会同时检查 ServerHello 与 GetHost 都声明了 workspace，且文本、普通
上传、下载、ZIP 展开字节数和 ZIP entry 数五个限制均大于零。busy Codex 从真实
`ListCodexes` 响应选择，必须为 managed，随后确认其 `GetWorkspace` 为非可写且活跃
agent 数大于零。若缺少环境变量、capability 或预先安排的 busy session，测试会明确失败
而不是把该覆盖静默跳过。
