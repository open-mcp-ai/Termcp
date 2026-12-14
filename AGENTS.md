## Where to look first

`AGENTS.md`（本文）只写**必须一直生效的契约**：隐私边界、并发准则、发布与测试流程。可执行的流程细节与专题规范放在 `docs/agents/`，实现参考与设计放在 `docs/`。动手前先读与本次改动相关的那一份，而不是从本文反推全部细节——本文刻意不复制它们，复制会产生第二份会漂移的真相。

| 要做的事 | 先读 |
|---|---|
| 写或改 hint、help、错误信息、MCP instructions | `docs/agents/hints.md` |
| 改了 MCP 语法/词表/help/refusal/guide，或要发 rc | `docs/agents/interface-alignment.md`（狗粮门禁） |
| 写或改测试 | `docs/agents/testing.md` |
| 提交前（只在这时）跑全量测试 | `docs/agents/testing.md`、`make test` |
| 建 issue、打 triage 标签 | `docs/agents/issue-tracker.md`、`docs/agents/triage-labels.md` |
| 发版、打 tag | `docs/releasing.md` |
| 查传输层语义与指令细节 | 运行实例的 `help <directive>`、`/api.md` |
| 查设计取舍 | `docs/architecture.md`、`docs/design/` |

如果一件事在本文与专题文档里说法不一致，以专题文档为准，并修正本文——不一致本身就是缺陷。

## Privacy and repository boundaries

项目仓库是可共享、可审查的交付物；本机身份和访问凭据属于运行环境，不属于产品实现或测试数据。代码、测试、文档与提交说明都应使用虚构示例或测试生成值；凭据通过运行时配置传递，个人或机器信息不写入仓库。提交与推送会改变共享历史，必须先取得人工明确同意。

因此：
- 不把 hostname、本地用户名、真实密钥/API key/token/password、邮箱、手机号写入项目文件；不添加 `.env` 或私钥文件（PEM、SSH key 等）。
- 不添加 `Co-Authored-By: Claude Opus 4.7 <noreply@anthropic.com>`。
- 未经人工明确授权，不 commit、不 push；授权了其中一项，不代表授权另一项。

## 验证的时机：不要提前烧掉时间

**测试是提交前的动作，不是思考的替代品。** 全量测试 `go test ./... -race` 要几分钟到十几分钟，CDP/浏览器探测要起 Chrome、等渲染。在写代码的中途反复跑它们，换来的是「刚才那版大概没坏」这种既不完整也不可信的信号，而真正想知道的事（这个分支走到没有、这段 JS 有没有语法错）用一条更窄的命令就能回答。

**而且测试根本回答不了「用起来对不对」。** 测试断言的是状态：202、`status == "awaiting_auth"`、`shell_id` 非空。人看到的是界面：一屏 Go 错误原文、一个还能按的“应答”按钮、一个已经死掉却看起来还能填的表单。这两者之间没有推导关系——`internal/webui` 的测试全绿的时候，那个表单正好就是错的。所以：**测试能证明协议没被改坏，不能证明这个东西能用。能用与否由人看，这是分工，不是我做得不够好的地方。**

所以：

- **写完不跑全量。** 用 `go build ./...` 和 `gofmt` 证明能编译，用 `node -e "new Function(src)"` 证明 JS 能解析。这两条是一秒级的。
- **只在提交前跑一次 `make test`。** 那也是 CI 跑的东西，跑一次就够；中途的每一次重跑都在重复付同一笔钱。
- **不主动起 CDP / 无头浏览器。** 前端改动是否「真的对了」需要人看——渲染、间距、点击后的样子，这些是我判断不了而人一眼就知道的。我把它描述清楚，把截图或复现路径交给人，**由人验证**。只有人明确要求「你去点一遍」时才驱动浏览器。
- **单包测试也要有理由。** 「改了这个包所以跑这个包」是合理的；「跑一下看看」不是——那种时候真正该做的是把要验证的行为写成一条会响的测试，然后只在提交前跑它。
- **界面上的判断不靠测试下结论。** 想说「这个表单现在没问题了」，唯一诚实的依据是人看过；我没看过就不能这么说。测试绿只说明我改的东西没把别处打碎。

理由：这个项目的成本结构里，一次助手回合是 6–9 秒，一次 MCP 调用是 2–10 毫秒。时间该花在读懂问题和写对代码上；把回合花在重复的绿色输出上，是把最贵的资源用在了最便宜的信息上。

## 改了语法或词表，就要狗粮

**界面就是产品。** `help`、`term` 的 schema、空 `term()` 的 guide、每条 refusal，是 agent 能读到的关于 termcp 的全部说明——源码、`docs/` 和 CHANGELOG 是给我们看的。所以只要**动词、flag、节点名、节点种类、参数、help 页、refusal 文本、guide** 有任何增删改，就必须开一个子 agent 用**全新视角**只通过 MCP 入口去用，报告它能读懂什么、在哪里被文字骗了。

流程、报告格式、允许看什么、以及「读者是证人不是设计师」这条准则，全在 **[`docs/agents/interface-alignment.md`](docs/agents/interface-alignment.md)**——那份文档是权威，此处不重复。这里只保留两个判据，因为它们是这条规则存在的理由：

- **完成条件不是「跑过一次」，是「子 agent 不再犯错」。** 第一轮报告里的每一条「说错了」（引用了两边的原文）都要修；修完**重新跑一轮**，直到它在同样的用法上不再走错。一轮就收工等于没跑。
- **另一个完成条件：子 agent 能只从 MCP 入口了解到 termcp 的全部功能。** 覆盖表里不许有 `unknown`——某个模块它既没说会也没说不会，等于这个功能对 agent 不存在。

所以这条规则的代价是好几轮子 agent，不是一次字符串检查；省掉它的代价是一个术语或一句 refusal 在 rc 里变成习惯，然后被每个人继承。

## Writing hints, help, and error messages

产品内的 hint、help 文本、错误信息、MCP instructions 与本仓库的 agent 指导，统一遵循 **[`docs/agents/hints.md`](docs/agents/hints.md)**。那份文档是权威基准，改动 hint 前先读它；此处只保留一句理由，不重复它的条文。

理由：文字是操作界面的一部分。读者需要先知道**这是什么、信息如何流动**，才有可能选对动作；跳过原理直接给规则，读者不知道该做什么，只会换一种方式犯错。

## Concurrency and deadlock prevention

协调手段的目的是保护状态转换。互斥锁建立的契约是「持锁者很快会结束」；网络 I/O、SSH 握手、等待对端响应都不在这个契约内——对端可能在内核仍应答连接的情况下卡在用户态，使一次 `Write` 永不返回。于是问题不是「锁不安全」，而是**用错了协调原语**：把「保证一个字段/一组字段的瞬时一致」的工具，用来覆盖「等待一个不可控外部事件」。

本项目曾在互斥锁内部包裹跨网络等待，造成 10+ 次死锁与雪崩（#189、#206、#207、#212、#218–#222）。这类故障的传播方式是：一个卡住的持锁者不影响自己，而是把后续所有请求（包括跨会话的关闭请求）排成一队，最终整个实例挂起。

Go 标准库把并发能力做成了可直接使用的积木：`sync/atomic` 提供自包含的原子读改写；`sync.Map` 把并发 map 的加锁细节收进一次调用；channel 把同步表达为传递而不是共享字段。它们和 `sync.Mutex` 一样是原生原语，区别不在“更原子”，而在**正确性能否就地检查**：一次 `atomic.Add`、一次 `LoadOrStore` 的对错在那一行就能看出来；而 `Lock`/`Unlock` 的正确性分散在每条 return、每条 panic 路径、以及加锁顺序是否在别的文件里被改变。

记账最容易出错的地方，正是没有持久上下文时最容易遗漏的地方：错误路径忘了解锁、锁顺序在另一处被改写、把网络等待包进临界区、在锁内调用户回调、通知在有锁时发出。选择自包含的原语，就是把这些义务从“要记住的约定”变成“写在眼前的代码”。

这条推理有边界，不能当成万能替换：原语把义务换了个形式，并没有取消它。一槽 channel 能表达令牌，但它不记录持有者——令牌遗失或未被归还时没有任何机制会告诉你；`sync.Map` 是并发 map，不是所有权协议，`Load` 再 `Store` 不是一个事务；多次 atomic 操作也不构成事务。所以选原语的同一条作业里，仍然要回答两个问题：不变量是什么？哪一步可能无限阻塞？

先问两个问题：要保护的不变量是什么？哪一步可能无限阻塞？

**做法（按此顺序选择）：**

1. **临界区只放内存操作**：快速快照 / 复制字段 / 改状态标记，然后立刻释放，再去做网络 I/O、第三方调用、用户回调、排序与等待。
2. **独立的纯计数器与状态标记用 `sync/atomic`**（`atomic.Int64` / `atomic.Uint64` / `atomic.Bool`）。一个数字的累加不需要自建锁协议；多个字段若构成一个复合不变量，不要误把几次 atomic 操作当成事务，选择能清楚保护该不变量的 channel 或短锁。
3. **无跨 key 不变量的 map 查增删用 `sync.Map`**：`Load` / `Store` / `LoadOrStore` / `LoadAndDelete`，遍历快照用 `Range`。只有当不变量本身跨越多个 key、需要事务性时，才用受保护的普通 map。
4. **需要可取消的串行化用「一槽 channel 令牌」**：`tok := make(chan struct{}, 1)`，获取时 `select` 同时监听令牌、计时器与 `ctx.Done()`，超时明确报错或放弃。这样调用者随时能走，而不是无限期停在 `Lock()` 上。
5. **并发单飞用 channel 广播**：第一个请求负责拨号/握手，完成后 `close(done)`；并发请求 `select { case <-done: ... case <-ctx.Done(): ... }`，各自按自己的窗口退出。
6. **生命周期终止必须有界**：优雅关闭放到独立 goroutine，调用方等 `context.WithTimeout`；超时后调用底层 `net.Conn.Close()`，让内核中所有阻塞读写立即报错解开。

**边界（保留锁的两种情形）：**

- **多个字段必须一起改变、且没有更好的原子表达时，短锁是正确的工具**。写清它保护哪个不变量，并让临界区只含内存操作。`storage.Store`、`extension.Store` 的跨文件事务属于此类。
- **第三方库与用户回调不在你的控制下**：`charmbracelet/ssh`、`pkg/sftp` 内部如何加锁、是否阻塞、是否反向回调，你无法保证，也无法保证它们不会与你的锁形成 AB-BA。所以锁内只做本次快照，出锁后再调外部接口（参见 `connRegistry.list()` 与 `approval.Queue.notify()` 的做法）。

## Agent skills

### Issue tracker

Issues are tracked in GitHub Issues via `gh` CLI. See `docs/agents/issue-tracker.md`.

### Triage labels

Default vocabulary: `needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix`. See `docs/agents/triage-labels.md`.

### Domain docs

Project docs live under `docs/`. `AGENTS.md` carries the always-on contracts; `docs/agents/` carries the per-task procedures (`hints.md` for hint/help/instruction writing, `testing.md`, `issue-tracker.md`, `triage-labels.md`), and `docs/` itself carries reference and design (`api.md`, `architecture.md`, `design/`, `releasing.md`). Read the relevant one before starting that kind of work.

### Releases

`dev` is the rebased development line; `main` only receives release PRs. Use
the process in `docs/releasing.md` before tagging. Write the `## Unreleased`
notes **before** cutting the release — one short paragraph per user-visible
change since the last release, not a design note; `make prepare-release` only
moves them. Give the PR a `release/vX.Y.Z` head branch or `release: vX.Y.Z`
title, run `make prepare-release RELEASE_VERSION=vX.Y.Z`, and review the
generated changelog and `server.json` changes. CI checks both files before
merge.

A `vX.Y.Z-rc.N` tag is an internal test build: it adds a dated changelog
section, **leaves `server.json` alone** (no registry entry, no `:latest` move)
and is marked as a GitHub pre-release. Its branch and PR name the rc itself
(`release/v0.2.8-rc.1`), because CI requires the release signal to match the
files exactly — the final release is its own PR (`release/v0.2.8`).
`docs/releasing.md` has the details.

### Tests run in CI on three OSes

Whenever you write or modify a test, remember it must pass in
`.github/workflows/test.yml` — ubuntu, macos and windows, via
`go test ./... -count=1 -shuffle=on -race` (`make test` locally, with a tighter
`-timeout`: CI widens it because a shared runner is several times slower, and a
run killed by `-timeout` names no failing test). For races the detector cannot
see — filesystem and lifecycle
races — run `make test-stress` locally before pushing. Assume concurrency, a
fresh runner, and dirty state from other tests or processes. Never hardcode a
shared absolute path; `t.TempDir()` is the default. See
`docs/agents/testing.md`.

**WAITING IS A STATE, NOT A DURATION.** The recurring CI flakes in this repo are
not slow machines, they are tests that waited for a length of time and called it
a state: a `read` bounded at 2s asked to carry a subprocess's startup, and a poll
loop that treated `204 No Content` — which means "nothing yet", not "gone" — as
evidence about lifecycle. Both were green locally and red on a loaded runner.
Three rules follow, and they are what to check before writing any wait:

- A `timeout` bounds the call, not the event. Put the deadline in a poll loop and
  keep the per-call timeout small. That deadline is a HANG DETECTOR, not a budget:
  a poll returns on the first observation, so a slow machine costs extra iterations
  and nothing else, and the deadline only bounds how long a *failure* takes to
  report. Prove it by slowing the producer down — the test should still finish at
  its normal speed, not take the delay.
- Learn what every status means before polling on it. `204` is the absence of
  bytes and says nothing about whether the channel is open.
- Never raise a timeout to make a flake pass. If longer waiting is the only fix,
  the test asserts on timing instead of on state.

A flake is a defect in the test and is in scope: reproduce it (`-count`, `-cpu`),
fix the wrong assumption, and do not paper over it with a retry.


## Driving Termcp's MCP tools

Working in this repo usually means driving Termcp itself. The reference is the
running instance, not a file: `help` lists every directive, `help <directive>`
teaches one, and an empty `term()` call returns the guide. The REST entrance
`POST /api/term` speaks the same command language, and `GET /api.md` publishes
the transport-level reference. Three invariants are cheap to keep in mind without being told:

- **Turns are the scarce resource.** An MCP call costs 2–10 ms; an assistant
  turn costs 6–9 s — ~1000×. Minimise *turns*, not calls: whatever one turn can
  hold, keep it in one turn.
- **One command = one batch.** A whole command line rides in one `term` call, so
  typing, submitting and reading are ONE turn, not three:

  ```json
  {"cmd": "input s1:0 $1; key s1:0 Enter; read s1:0 --tail 20",
   "args": ["echo hi"], "timeout": 3}
  ```

  The tool's `timeout` is the only waiting there is — it is a budget for the whole
  call, and `read` has no wait flag of its own. `$1`/`$NAME` come from `args` and
  `vars`; the reply echoes what each statement expanded to, so a wrong substitution
  is visible rather than mysterious. The loop is input → submit → read → next
  input, with nothing in between.
- **A channel handle is the I/O target.** `<session>:<index>` (`s1:0`) names one
  shell inside one connection. `connect` makes the session, `open` adds a channel
  to it, and every I/O directive takes the handle — not the session id alone. One
  task gets one session (give it `--name`).

Split across turns only when a human must act first (credential prompt → read
it, then `notify --level warn "<what you need>"`), a destructive action needs
confirmation, or you must inspect intermediate state to decide the next step.
