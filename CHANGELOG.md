# Changelog

## Unreleased

- **工具的结果现在可以不过上下文就直接落盘：`call <peer> <tool> [args…] | write <session> file <path>`。** 第三个配对，也是唯一不是 copy 的那个：左边是一次工具调用，右边还是 `read … | write …` 的那个 sink，所以目录白名单、会话能力、人工审批都是同一套，没有第二份权限模型。回答里只有摘要（字节数、类型、目标路径）；图片块按 base64 解码后写字节而不是把 envelope 写进 .png；一次回答里有多个 content block 时不猜，指名报错（`--json` 则写整个 envelope）；写入被策略拒绝时这次调用不算失败，它自己的答案照旧返回，第一行点名原因。`--send` 被指名拒绝：发完就回，没有答案可写。

- **一份 manifest 的读和写在同一进程里抢 rename，写可能直接失败。** Windows 上 `MoveFileEx` 即使在读方授予了 share-delete 时也拒绝替换一个已打开的文件（实测：`FILE_SHARE_DELETE` 的句柄照样让它答 `Access is denied`），所以只要本进程的加载器正拿着某份 manifest，`SaveSession`/`SaveShell` 就无法发布它——两个 71ms 的重试预算原来是在赌两次调度的先后，全套 `-race` 压满时写方烧完预算就失败（`TestALoadDuringARewriteKeepsTheShell`，本轮之前就出现过两次）。现在每份 manifest 有一枚单槽 channel 令牌（`manifestIO`）：读拿一次、发布拿一次，本进程不再等自己；重试循环保留，因为别的进程（索引服务、第二个 termcp、编辑器）不在这张表里。

- **`ls ext` 给写成 `[[channel]] kind = "http"` 的扩展指了错路。** 这种扩展有自己的 shell——termcp 的中继就跑在它上面——于是一行里先取到了 shell 地址（`<session>:1`），下一行又跟着印出裸帧的提示「a pipe: handshake first」。拿那个地址 `call <地址> ping` 答的是 `the frame is not JSON`：地址指向中继的管道，而通道起来的那一刻挂上的是 MCP peer。现在 peer 地址优先（`<session> mcp:N`），这一行说的就是 `get ext:<名字> tools · call ext:<名字> <tool>`。

- **一个把 JSON 分多行写的 MCP 服务器，会让 `/ext/{名字}/stream` 的 `initialize` 挂死。** 泵按 `\n` 切帧，假定一行一条 JSON-RPC（qq-mcp 正是这样），而 tieba-mcp 0.2.0、bilibili-mcp 0.3.2 把一条回复 pretty-print 成十几行：切出来的碎片没有一个是能解析的 JSON，全部被当作 banner 丢掉，回复到了通道却到不了等它的那个人。现在扫描器跟踪字符串与转义、按括号深度取一个完整的顶层 JSON 值，噪音照旧跳过、未完成的值留给下一次读、超 8 MB 的值丢弃。

- **`initialize` 带着一个已经不存在的 `Mcp-Session-Id` 来，现在答一次新的握手。** 客户端不会清掉自己拿到的 id，于是一个重启过的实例对它永远答 404——每次 `initialize` 都被拒，它也就永远学不到新 id。`initialize` 是让会话诞生的那一帧，因此不论 header 写的是什么都发一个新 id；别的方法对死会话仍然是 404。

- **`/ext/{名字}/stream` 在三处文档里都不存在。** 现在 `docs/api.md`（传输表 + 一节）、`help ext`、空 `cmd` 的 guide 都写了这条路由：POST 一条 JSON-RPC、GET 是 SSE、`Mcp-Session-Id` 握手，以及形状要求——只有 `[[channel]] kind = "http"` 的扩展有通道进程可中转，顶层 `url` 的旧写法答 409，`call ext:<名字>` 才是它的入口（409 的正文现在按形状分别回答，不再叫人去加他已经写了的 url）。同一轮补上两处旧缺口：`help limits` 写了 `on_bytes_overflow` / `on_lines_overflow` 的取值与含义，`help reply` 解释了「a generated reply has no cursor to continue from」并给了一个把大于 8 KB 的 frame 按 `--at`/`--offset` 读完的例子。


## v0.2.11-rc.2 — 2026-12-27

- **写成 `[[channel]]` 的 MCP 端点不能被 `call ext:<名字>` 调，永远挂不上 peer。** “这个模板有没有端点”在五处（`call ext:`、`open ext`、`ls ext --tools`、`termcp_tool` 的保存期校验、`get ext` 的配方说明）都只读顶层 `url`，而通道列表里没有这个键：于是模板被当成 `command` 型，peer 从不挂载，`call ext:<名字> <tool>` 把一整帧 JSON-RPC 打进通道，答 `the frame is not JSON`。现在这个问题只问默认通道（`Extension.Endpoint()`），`url` 与 `[[channel]] kind = "http"` 两种写法是同一个答案。

- **`url` 模板的 `target` 是出口机器，但 peer 却从本机拨号。** 挂 peer 用的是扩展会话自己的拨号器，而 http 通道的会话是回环那条（跑的是 termcp 自己的中继），于是 `target = "far"` 的 `http://127.0.0.1:20605/mcp` 被拨向本机回环答 `connection refused`，只有内网能解的主机名答 `no such host`。现在拨号走 target 的 SSH 传输（与 `--via` 同一个池，peer 关闭时归还租约）：**远程 MCP 不需要隧道、不需要 `forward` 条目、不占本地端口**，把 URL 写成那台机器自己看到的样子即可。

- **`apply ext` 看不见 `[[channel]]` 的改动。** 指纹只覆盖顶层 command/url/mode，通道写法里这三个都是空的，所以把整个通道换掉之后仍答「nothing it can see had changed」。现在通道列表（名字、种类、target、命令、args、url、headers、default、rows/cols）也在指纹里。

- **`docker run ghcr.io/open-mcp-ai/termcp` 只起一个 shell 就退了，从外面看就是「服务器跑不起来」**：镜像刻意不设 ENTRYPOINT/CMD（“绑定地址由部署决定”），于是裸跑时继承 Alpine 的 `/bin/sh`、没有 TTY、立刻退出。现在镜像自带 `CMD ["termcp", "--host", "0.0.0.0", "--port", "18765"]` 与 `EXPOSE 18765`，裸跑就是一个监听中的服务器；绑定 `0.0.0.0` 需要凭据，所以 `TERMCP_AUTH_TOKEN` 成为默认启动方式的一部分（`server.json` 已把它声明为 required + secret）。**仍然没有 ENTRYPOINT**：镜像名后面写命令依旧完全接管，现有脚本与 `--entrypoint` 用法一行都不用改。
- **`server.json` 只说镜像在哪，不说怎么跑**：现在同时声明 npm/stdio 入口（`npx -y @open-mcp-ai/termcp daemon stdio`，不需要容器和 token）与 OCI 入口必需的环境变量，让读清单的目录不必靠猜。OCI 仍排在 `packages[0]`，发布脚本与测试依赖这个位置。

- **第三方代码的归属写在能被看到的地方，且不再随着二进制走**：Web UI 终端用的 xterm.js 是 npm 官方构建产物（`@xterm/xterm@6.0.0`，与发布包字节一致），但原先只有 `docs/xterm.md` 说过这件事，而打开目录看到的是 488KB 的单行 bundle——一份独立安全审计因此把它读成「代码混淆，1 个文件无法人工审阅」。现在产物搬到 `third_party/xterm/`，**由该目录里的 `embed.go` 按文件名逐一嵌入**（`//go:embed xterm.js xterm.css`）：于是 `README.md`（来源说明）与 `NOTICE`（MIT 全文）能和字节放在一起而**不进二进制**，网页的 `static/xterm/...` 路径由 `internal/webui/vendored.go` 原样接管，`index.html` 一字未改。许可证改由**分发形态**携带——GitHub release 每次附上 `THIRD_PARTY_NOTICES.md`，镜像拷到 `/usr/share/doc/termcp/`。仓库根新增 `THIRD_PARTY_NOTICES.md` 并从 README 链接，`.gitattributes` 把两个上游文件标为 vendored/generated；`internal/webui/xterm_provenance_test.go` 把三份说明里的哈希钉在实际提供的那份字节上，并断言 NOTICE/README **不在**被服务的那层里、`embed.go` 仍然只列那两个文件。

- **Windows 上一条通道的输出可能凭空消失。** 通道退出时的那次会话落盘拿一份旧快照去对账磁盘
  上的 shell 目录，把「快照里没有」的目录当遗留删掉——而新建通道的目录正是它自己第一次写入时
  建的，于是上一个通道退出所触发的落盘会删掉下一个通道的 `log.bin`。之后 `run` 的回答是 `204`
  配 `bytes */0`，而 `Exit-Code` 还是 `0`：命令跑了，输出没了。现在先列目录、再取快照。

- **上一次 `run` 的「还在吐字」证据现在会失效。** 复合行的 409 靠它拒绝，而它以前按调用者的
  写法存（`a1f3:1`）、按 `read` 归一化后的 shell id 清——两个键，于是那份证据永不失效，
  命令停下来之后下一条复合行依旧被拒。现在存取走同一个键。

- **`daemon stdio` 的桥随实例一起退出。** 以前桥在实例消失时会自己把实例拉回来（一个
  `Revive` 回调：重放客户端的 `initialize`、重建会话、重试失败的那条消息），于是桥进程
  一直活着，而它和它拉起的实例是同一个二进制文件——在 Windows 上运行中的映像无法替换，
  升级二进制只能等到 MCP 宿主结束会话。现在反过来：实例没了（`daemon stop`、倒计时到点、
  被杀）桥报出失败、非零退出，**不再自己拉实例**；宿主重启 `daemon stdio` 时用的就是盘上
  现在的二进制。任何端点失败都是终态：连接不上、404 unknown session（实例已经不认识这个
  会话）、监听流被关掉——包括客户端什么都不发、只有监听流结束这一种。还没有会话时桥
  没有监听流可看，唯一能看见实例没了的是那个 keep-alive 心跳：它的失败以前被忽略，现在
  同样是终态（HTTP 状态码仍不看——问题只是有没有东西在听）。这个心跳也不再以「倒计时
 关掉就不用打」为条件：`--idle-timeout 0` 或手动起的实例同样按默认间隔心跳，因为那时它是
 桥看见实例没了的唯一办法。

- **狗粮第十六轮：两处代码事故（另有四处代码侧小改）、十处页面文字。** 代码侧：`help <verb> --all`
  以前只返回 detail 页，per-flag 表与示例只在摘要页打印，所以 `help edit` 一边拿着 3158 字节（带 27 行
  旗标表）一边报价「the full page is 1988 bytes: `help edit --all`」——`--all` 是更小的那一页；现在
  表与示例跟随两页，报价按 `--all` 真正返回的那一页计。`ls ext --json --tools` 两个一起发以前被接受
  而只答 JSON（`--tools` 被丢掉），现在按名字拒；`ls ext --json --tools` 在 `dry_run` 里同样 `Verdict:
  invalid`。`notify --level <词>` 的词表以前只有 handler 检查，`dry_run` 对 `--level bogus` 答
  `valid-syntax` 而真调用答 400——现在预览也按四个词判，并写进 `help dry_run` 那六条规则里。「旗标属于
  另一个节点」的拒绝现在会给出节点名：通道地址答 `get the channel`（以前留空，读作 `` `get ` has no
  document ``，或一句「the session」）。页面侧：`help ls` 的 `--all` 条目不再说这些形状「parsed and
  changed nothing」（第十五轮已改成都 400），用法行改成 `ls <session> [--all]   |   ls <session>
  forward|cdp|mcp|jrpc[:N]`（以前 `[forward] [--all]` 读作可同时给）；`help reply` 引的「动词自己的
  拒绝」例子换成 `ls host --json`（以前写的 `help ls host --json` 其实是 `help` 的解析拒绝，带
  `Usage:`）；`help reply` 的 409 表写明死会话的**文件调用**也答 `session_not_running`；`help reply`
  写明工具级 `dry_run:true` 对 `rm --dead --dry-run` 只答 `Verdict`、没有 `Target`；`help get` 写明
  池记录（`use:<host>`）多打印 `shell_family_note` 及它的意思；`help help` 说明 `--all` 的致意
  按页而异（node 页说 answered this node's reference、无表动词说 changed nothing、主题页与 `help
  version`/`help limits` 什么都不加）；`use:<host>` 多条留存记录的 400 写明 `run use:<host> $1` 起的是
  **新**容器（不是列出的任一条）且没有东西标记哪条最新——比较 `created`。

- **狗粮第十五轮：四处代码事故、十处页面文字。** 代码侧：`get use:<host> file <dir>` 的目录 stat 现在
  带上 `use_host: true`（以前只有文件 stat 带，页面却写「stat 回复带 use_host」，于是拿它判断回答是否
  走池传输的调用者在目录上找不到这个标记）；空调用指南里内嵌的 `ls` 不再继承调用者的 `learn_mode`
  （以前 `learn_mode:true` 的空调用会把 `ls` 的教学用法行算进「还有 11 行没装下」，而真实 `ls` 只有两
  行）；`cmd: ""` 与顶层 `run` 同发不再被当成「两条命令行」（空 `cmd` 按文档是指南，不是命令行）；
  `ls host|alias|task|... forward --all` 现在按名字被拒——`--all` 是 `ls` 动词的旗标，只有 `ls`、
  `ls <session>`、`ls ext` 读它，其余形状此前接受却什么也不做（`--json`/`--tools` 早就被这样拒了）。
  页面侧：空调用指南不再说 `get` 在「任何状态」都打印 `name: use:<host>`（多条留存记录是点名 id 的
  400）；`help ls` 写明 host 行的 kind 列说 `local`/`ssh`、`get host` 说 `kind: internal/remote`，两套
  词各答各的问题；`help host` 写明 `port: 0` / `dial_timeout: 0` 是「没写下来，默认值生效」；`help
  best-practices --errors` 把 `command=` 那条拒绝标成加别名之前的测量；`help reply` 写明 `Count` 只出现
  在 `rm --dead --dry-run` 这种**被动词派发**的 dry run 上，工具级 `dry_run:true` 不到 dispatch 所以永
  远不出现；`help use` 写明多条留存记录只能靠 `created` 与列出的通道区分、`close use:<host>` 同样被
  400 拒；`help get` 补上 `get <session>`/`get <channel>` 输出的字段名，并写明 `--op urls` 对 host 目标
  被拒、目录 stat 只打印两行摘要；`help` 索引那句 `(help daemon | … | language answer too:` 改写，
  不再读成 `answer` 也是页词；`help file` 写明 `Path-Adapted:` 只在**适配过拼写**时出现，无盘符的
  Windows 路径按原样发送，其 404 没有这一行。

- **狗粮第十四轮：五处代码事故、七句说过头的页面文字。** 代码侧：`file` 形语句的解析拒绝一律不带
  `Example`（以前只有「值被截断」那一处这样，未知旗标的拒绝仍打印 `read a1f3:1 --grep …` 这条通道
  示例）；被黏住的引用拒绝（`write a1f3 file /tmp/$1`）的 `Path` 现在按**调用者的写法**打印
  （以前显示展开后的 `/tmp//tmp/x`，正是拒绝句说「不存在」的那个拼接），已通过的语句仍打印展开后的
  `Path`；`help file` / `help cdp` 这两个既是主题又是节点的词，现在页尾附上按用法行派生的动词表；
  `{}` 这样的非词不再得到 `did you mean ls?`（建议的编辑距离必须小于词长）；只有已结束会话时 `ls`
  会先说一句 `(no live session or channel)`，折叠计数不再独自承担「什么都没在跑」的意思。页面侧：
  `help dry_run` 照实写明它答**解析层拒绝 + 六个单凭行就能判定的规则**，其余依赖状态的拒绝（`close
  <handle> --all`、`rm --dead --force`、`help --errors` 无此页、`ls <session> <index>`）只有真调用才
  答，并写明无 `cmd` 时它也会校验顶层 `run` 简写；`help file` 说明 `path_adapted` 是文档回复里的
  key、`Path-Adapted:` 才是普通回复与拒绝的尾行；`help reply` 说明工具结果的错误标记覆盖所有插槽，
  客户端可能把 `Error:` 印在第一个插槽的 `200 OK` 前面；`help cmd` 写明 `command` 是 `cmd` 的别名
  （仅在 `cmd` 缺席时接受）；`help get` 写明 `ls <名字>` 只数该 profile 上开的会话、不含池记录；
  `help` 索引说明没有 `help api` 页，完整的 REST 路由表是 `GET /api.md`。

- **狗粮第十三轮：`use:<host>` 池会话的定位与三页说明恢复一致。** 关闭后的池容器会留下记录
  （`ls --all` 能看到、 `get <id>` 打印 `name: use:internal`），但 `ls use:internal` 与
  `get use:internal` 只查**活着的**容器，因此答 404 “还没有池会话”；现在两个定位词也能找到
  留存记录（多个留存记录与其它名字一样，答 400 并点名 id）。`ls internal`（不带前缀）曾把池
  容器当成调用者在该 profile 上开的会话列进 400 的 id 表，而 `help use` 说它不属于其中；现在
  列目录时跳过池容器，若该 host 只有池容器则在 404 里指向 `ls use:<host>`。页面侧：`help read`/
  `help run`/`help use`/`help ls` 与空调用指南都把池会话的 `ls` 行说成一直存在且第 3 列是 host——
  实际只有在**容器活着且通道全被折叠**时才会打印那一行（`ls --all` 打印的是通道行，第 3 列是
  mode）；`help version` 补上 `vX.Y.Z-rc.N+dirty` 的归类；`help get` 写明「名字是已存 profile
  但无会话」答 404、`ls <名字>` 才是点名该 profile 上会话的 400；`help` 索引说明空调用重新打印
  指南、`cmd: "{}"` 是指令。

- **工具参数里的 `$` 是数据，不再被当成替换语法。** `call <peer> <tool>` 带上 `args:`/`vars:` 时，
  参数值里出现的 `$TEXT`、`${A}` 以前会被 mcp 层当成「混进文字里的引用」拒掉（400，还叫一个
  已经在用 `args` 的调用者「改用 `args`」）。分层看错了地方：该拒的是**调用者自己那一行**里的
  拼接（`call h tool {"x":"$1"}`），那由指令层在代入之前就拒；到了 mcp 层的文本已经代入完，
  那里的 `$` 只可能是某个值携带的字节。现在参数按原样送到对端，行内拼接照旧被拒。

- **网关端口没人听，报的是端口，不是 ssh。** 会话内的 MCP 端点连不上时，回复带着 Go ssh 包的
  `ssh: rejected: connect failed ("dial tcp 127.0.0.1:18806: connection refused")`，把排查指向 ssh
  与隧道；实际只是那个端口没有进程在听。现在 `connect failed` 这一种被换成底层那句 dial 错误，
  地址仍在回复里；`administratively prohibited` 之类真正关于 ssh 的原因原样保留。

- **界面文字按新一轮狗粮修正。** `help cmd` 曾把 `&&`/`||` 说成「在一条 shell 行里，不是指令链」，
  实际两条指令相连就是两条语句（`help run` 和指南一直这么说）；现在它照实说。`$` 什么时候是引用
  一直没写在任何一页上——它只在**对应的那张表**被使用时才是引用（`$NAME` 看 `vars`/`secrets`/
  对象形 `args`，`$1` 看数组形 `args`），表是空的就原样交给 shell；`help args` 现在写明这条。
  `help channel` 少了 `read`/`reader`/`close`（它们的用法行把通道写成 `<session> <index>`，派生
  不出来），现在有了。无 `$` 时「整张表就是帧」这条简写在四个页面各说各话，现在统一，并且写明
  `args` 对象与 `vars` **按 key 合并**。引用被黏在文字里时，拒绝信息引用调用者写的那个词
  （`"$1a"`）而不是内部名字 `1`，也不再给它一条只适用于旗标顺序的建议。

- **狗粮第十二轮的界面与行为修正。** 这一轮里页面和回复对不上的地方按「哪一端是缺陷就改哪一端」
  处理：`help reply` 曾说 `Usage/Example` 只属于解析层拒绝，却又有一条插槽式拒绝（`ls host --json`）
  在邻居照跑的情况下带着 `Example:`——现在页面写明动词自己的拒绝把示例放在**正文最后一行**，头部那
  一对才是「整条 cmd 是唯一插槽」的解析层标记；`Target:` 被说成每个点名地址的回复都带，实际只有
  `dry_run` 带，现在不再谎报；`Count:` 这个会出现的头部没进普查表，现在和 `Batch` 一起列上。
  `help` 索引列了主题页却没列它同样应答的节点页（`help channel` 此前只能从 `help span` 的一句话里
  找到），现在有 `node pages` 一节并且名单由 directive 包派生，`ui` 页自己的别名也一并点名。
  指南尾部那句 `… N more line(s)` 一直没人解释，现在写清它是实例当前 `ls` 里没放下的行。
  「池里的 `use:<host>` 会话空闲就被回收」在三个页面里都是假的（代码里唯一的空闲计时器是 ssh 传输
  的 15 秒 linger，它关的是**连接**不是会话行），现在页面照实说会话留到你 `close`，`help limits`
  也给出 15s 这个数。实例地址 `<origin>` 从来没有哪一页或回复填过，而 `help ui` 唯一的 `/api.md`
  配方就是 `curl -s <origin>/api.md`——现在 `help version`（讲这个进程自己的那一页，也还有空间）
  打印本次请求到达实例用的地址，`help ui` 指向它。行为侧三处：DEAD 会话的通道一律 409
  `session_not_running`（`reader` 曾答 404 `session_not_found`，同一个会话的 `get … file` 却答
  409）；找不到的 peer 键改答 `peer_not_found` / `frame_not_found` / `tool_not_found`，不再是哪个
  集合都说不出的 `not_found`；`{"run": …}` 捷径的 `dry_run` 回复现在带上真实回复也有的 `Path:`；
  `close use:<host>` / `rm use:<host>` 不再对着 `ls use:<host>` 刚列出的会话答 404。

- **狗粮第十一轮的界面修正。** 页面与回复对不上的地方再对齐一批：`help run` 自己给的示例行
  `run a1f3:1 $1 make` 被解析器拒掉，而那拒绝还劝调用者「把旗标放到引用前面：`--until done $1`」——
  一个那行里从未出现的旗标；现在示例是能跑的形状，旗标重排引用的是**调用者自己那一行**（`notify $1
  --title hi` 得到 `notify --title hi $1`），引用旁边跟着普通词时则说明载荷是一个值。`help ls` 说
  句柄与 `<session> <index>` 写法是同一个节点，而 `ls <句柄>` 是 400 并让你用 `get`——页面现在照实说。
  `help mcp` 说工具调用里 `vars` 是空的，实际它照常合并进帧；同一页还把 `open … --argv` 列在
  「挂载 MCP peer」下面，与它自己写的「普通通道只走原始帧、没有握手」矛盾，现在写明 stdio 服务
  不是这么挂的。`Target:` 两个页面各说一套（「你写什么就回显什么」/「与写法不同才出现」），实际是
  **折叠后**的地址（`key a1f3 1 enter` → `a1f3:1`）且与写法无关地总在。`--cursor` 一页说 `end+1`、
  另一页说「范围结束处」，现在统一为 `end+1`；`help reply` 的 `Dry-Run: true` 不再承诺每个拒绝都带
  `Usage/Example`。补上几处漏写：`Hint` 还会给出最接近的动词和某个动词真正接受的旗标；`help channel`
  点名 `ls`/`get`/`call` 也折叠两种写法，`help key`/`resize`/`span` 也给出成对写法；208 跳过分支
  不是失败槽，因此**不带** `Idempotent`；`help dry_run` 写明它答应的是解析层的拒绝，处理层的拒绝
  （`close <handle> --all`、`rm --dead --force`）只有真调用才答复。

- **狗粮第十轮的界面修正。** 几个地方页面和实际行为不一致，现在两边对齐：
  旗标位置放错时（`call <peer> <tool> --json`）即使表里带了帧，也仍然得到那句
  「flags come before the payload」的拒绝，而不是引用「调用者从没写过的 `$1`」的拼接拒绝；
  空表里的 `$` 是文字（`notify "build $5 done"` 加上无关的 `vars` 不再被当成引用）；
  `help channel` 把通道的两种写法（句柄与 `<session> <index>`）写成对**每一个**动词成立，
  不再只点名三个；载荷不再带上分隔符前的空格（`run h:1 $1 &` 的 Expanded 是 `echo hi`）；
  「无 `$` 时整张表就是帧」的两种写法写明**不能混用**，`help vars` 也写明这个例外；
  `help reply` 不再承诺每个未知动词都带 `Hint`（只有接近某个真动词时才带）；dry-run 在参数层
  被拒时（同名两张表、数字 key、未引用的值）也带上 `Dry-Run: true` 与 `Verdict: invalid`。
  补上几处漏写的规则：跳过的分支答 208 / `Error-Code: short_circuited`（`help reply`）；
  `dry_run` 不解析也不求值任何地址与条件；未引用值的拒绝不再误称「args and vars」。

- **`&` 是指令自己的分隔符，不再落进载荷和 `--argv`。** 以前 `run h:1 $1 &` 的载荷末尾带着
  `&`（`--argv sleep 100 &` 的参数里也带），而 `help run` 说它是 termcp 的标点——两个读者都能
  看见同一个 `&`。现在它和 `;` 一样只是分隔符：载荷和 Path 里都没有它，想让 shell 后台执行就写
  进值里（`args: ["sleep 100 &"]`），`help cmd` 的语法段也把它和 `;`、换行列在一起。

- **引用出错时的几句话不再说错。** `$NAME` 没有值时不再说「`vars` 没定义它」——表只有一张、
  三个拼法（`vars`、`secrets`、对象形 `args`），回应看不出是哪张；没被引用的值也不再称
  「你传的 vars」。「引用只能单独成词」的拒绝不再把 `notify` 的正文叫 shell 行，也不再把只有
  `run` 适用的旗标建议印给别的动词；`$10` 不再被当成拼接引用，而是直说一位数字这条规则和
  `${10}`；`key` 的用法行写出 `<key|$NAME>`，`help connect` 提到 `--no-internal`，`help args`
  把「表在用才当引用」也用到旗标值上（`--grep $FOO` 在没传命名表时就是字面量）。**指南首页**也
  写上了这条规则，并给随状态变长的「running now」块限了长（有扩展时仍超 8192 字节的那段一起
  修了），默认窗口下不再把自己截断成 206。

## v0.2.11-rc.1 — 2026-12-23

### 新增

- **连一台会反问的主机，不用再等手速。** 堡垒机和开了二次验证的主机用的是 SSH 的
  `keyboard-interactive`：问题只存在于握手内部，连上的那一刻它就在问，而以前那条连接只有
  「连上」和「失败」两种结局，于是它只能超时。现在只要主机档案里写了 `keyboard_interactive = true`，
  `connect <host>` 就会把会话建出来、登记好，然后**停在问题前面**：`session_id` 是真的、能列出来、
  能关掉，状态是 `awaiting_auth`，回复里带着主机自己的话（第几轮、问题原文、哪几个要隐藏），
  并且明说此刻**没有通道**——读、跑、打字都还不存在。答案从 `auth <session> --answer $1` 交回去，
  或者同一次 `connect <host> --answer $1` 一次带全；同一个 id 就从「在等」变成「在跑」，不是销毁重建。
  答错不会被当成错误：sshd 会重问，所以第二轮的同一个问题仍然是 `202`，客户端照着再显示一次表单就是对的。
  一轮 120 秒没人答，这一轮放弃、连接释放，会话转成 `error` 并说明原因。答案是**凭据**，所以它只能是
  flag 的值（`secrets` 替换的就是这个位置），不写成位置词——那读起来像可以随手打在命令里。

  认证方式是**一份清单，不是一个选择**：`password`、`private_key`、`keyboard_interactive`
  可以任意组合，至少要有一种，客户端按这个顺序依次尝试（和 ssh(1) 一样，所以两种都能连的主机
  永远不会看见密码）。档案里声明了哪种，就是允许哪种；没有 per-call 的开关。
  堡垒机不会拿到这个回调——它只转发 TCP，所以 `keyboard_interactive` 写在跳板上会被拒。


- **`notify` 能把人带到那一屏，也能只带走窗口。** `--show` 让那条通知除了弹一下，还把它指的会话窗口
  从最小化/折叠/「全部隐藏」里翻出来（没有窗口就开一个）；`--quiet` 只要窗口、不要 toast，所以它没有值，
  也不能单独用。两者都**不抢键盘焦点**：翻上来是为了让人看见，替人切换正在打字的输入框是另一回事。

- **`connect prod | notify --show "web 起来了"`：起会话和叫人去看，一句话。** 以前这是两次调用，
  因为第二次需要第一次还没返回的 id，中间夹着一个读回复再拼命令的人。现在 `|` 多了一对
  （`connect … | notify …`，另一对仍是 `read … | write …`），左半边建的会话就是通知指的那一个，
  `--on` 由它填。它不是把 `|` 变成通用管道：右半边只能是这两个动词里的一个，其余照旧被拒，
  拒绝信息同时点名两对。`--argv` 写了的行仍然整个归远端 shell（`connect prod --argv "ls | wc -l"`）。
  握手停在问题前面（档案声明了 `keyboard_interactive`）时通知照样发：那一刻没有通道，但 id 已经有了，
  通知就指向它，回复里问题和送达数都在——而这正是最需要把人叫过来的场合。

- **浏览器的页面有了能直接问的词。** 以前只能自己发 CDP 帧、从 `result.result.value` 里剥答案；
  现在 `get <session> cdp:N@target` 后面多了 `url`（活地址/标题/readyState，也修了导航后仍报旧地址的缓存）、
  `text`、`html`（按 `--limit` 行截断并说明截了多少）、`links`、`table`、`shot`（截图作为媒体回传，
  不是 base64 文本）和 `health`（跳转链、耗时、控制台错误、失败请求；没开对应的域就直说，
  不拿空列表冒充答案）。

### 修复

- **挂着 MCP 客户端时，实例不再被 `--idle-timeout` 关掉；被关掉的实例，桥会重新拉起。** 空闲判定
  以前只数请求，连着的客户端不算在内；现在 `termcp daemon stdio` 的桥在实例消失后会重新启动它
  （带初始化重放，同一个请求不会丢），服务端断掉的流也会在下次调用时重开。

- **扩展所在的会话死了，下一次 `open`/`call` 自动重建，不用手改模板。** 会话丢失时实例会被标死，
  而不是抱着旧句柄继续用；失败的启动交不回句柄，缓存里的会话号会被清掉。

- **文件与会话不再在失败路径上丢数据。** 替换文件先写 part 文件再改名，失败保留原件；下载的
  part 文件带传输 id，提前 EOF 不再当作成功；SFTP 引擎池尊重取消、察觉死亡，不再泄漏通道；
  删除会话/关闭会话不再被一个不读的对方卡住，`close --later` 不会漏掉正在注册的通道，恢复只清理
  自己恢复的那些，读不出来的目录不再当空目录删掉；Windows 上替换清单文件的那一瞬间被读成
  「文件不存在」时，读端也会重试，而不是把一个还在的 shell 报成没了。

- **数值参数与能力拼写统一校验。** 每个数值参数走同一套范围检查（越界、小数、负数都以同一种话
  拒绝，不再静默截断）；同名能力的两种拼写在白名单里等价。

- **界面页与拒绝文案对齐、Web UI 在手机上可用。** 多轮 dogfood 修掉了说错话的 help 页、缺失的
  节点页和与实现不符的拒绝；Web UI 在窄屏上不再横向滚动，底部栏避开安全区，主题资源改为继承共享
  样式而不是携带过期副本；超大的 `X-Termcp-Text` 有了上限，不再把整段回显塞进头里。

## v0.2.10 — 2026-12-12

### 破坏性变更

- **`edit ext <name> --apply` 变成了 `apply ext [<name>]`。** 那面 flag 从来没编辑过任何东西：它和
  任何其它 flag 同时出现都会被拒，而这正是一个动词在说它想自己当词。旧写法没有被保留成一条迁移提示
  ——它和任何 `edit` 不收的 flag 一样被拒（`--restart` 同理）：读这一版页面的人不会写它，而一条
  讲解它去哪了的提示，恰好把已经退场的拼法留给了它本要退场的那批读者。

### 新增

- **新建扩展给的第一屏，没有一个能配错的地方。** 以前它预填一份包模板：`command = "{{command}}"`、
  `mode = "pipe"`、一段 `[params]` 和几个例子——那是「要发布一个包」的形状，交给一个只想要自己主机上一条
  隧道的人，既跑不起来也看不懂。那之后它是一行 `target = "internal"`，仍然是一个活键：不会读的人改它
  一下就得到一份加载不了的文档。现在框里**全是注释**——注释是惰性的，不可能让扩展起不来——而且这些注释
  就是菜单：跑程序、接 HTTP 端点、开文件窗口、要一个 shell，一功能一块，删掉开头的 `#` 就生效。人照着抄，
  模型读同一段就知道字段叫什么。**每块还写了自己的前提**，因为「能写什么」和「能不能跑起来」是两个问题：
  程序要装在主机上、`url` 是从那台主机发出去的（`127.0.0.1` 是它的回环）、路径要绝对、`command` 和 `url`
  互斥、写权限要自己列全 `allow`（它是整份白名单，不是追加）。这些前提都对着产品规则测过：哪条规则变了，
  测试就红。整段是**英文**——它不是界面文案，而是会被存盘、提交、被别的工具读的文件开头，非 ASCII 在那里
  只会在某个 locale 下变成乱码。菜单里有一块讲**主机**：每条形状都跑在某台机器上，那一行就写在这里，
  隧道用「添加转发」时由弹窗替你写。什么都声明不了的扩展仍在保存时被拒并说明缺什么，不会存进去。

- **端口转发面板能把正在跑的隧道存成扩展。** 面板上多了一个按钮：它把这一场会话的转发交给扩展编辑器，
  名字和模板都已经填好，改完保存就是一个扩展，下次跟着会话一起起来。文档由服务端写
  （`GET /api/sessions/{id}/forwards/ext`），因为那些地址本来绑到了哪里、内核替 `local_port = 0`
  挑了哪个端口，都是它知道而浏览器只能猜的事。它什么都不存——写模板仍然只有编辑器那一条路。
  一条隧道都没开的时候，这个按钮就是**从零开始配一个转发扩展**的入口：同一份文档只带
  `target`（这一场会话连的是哪台机器），隧道在编辑器的列表里加，不必先在会话里占端口。

- **扩展编辑器里能像转发面板那样加隧道。** 模板上面多了一张列表：这几条 `-L`/`-R`/`-D` 是什么、
  去的哪台机器；「添加转发」打开的就是**会话面板那个端口转发弹窗**，只是它这次交回一条**声明**
  而不是创建一条活转发（表单、方向规则、监听地址该写哪个键，都是同一份代码），删除按行。文档仍是
  唯一的数据：每次增删都发给服务端（`POST /api/extensions/template/forwards`），回来的是一份新
  文本，所以注释和别的键原样保留、保存路径没变——浏览器不自己切 TOML，那会变成第二个解析器。

  **隧道属于哪台机器，是在弹窗里选的。** 弹窗顶上多一行主机：选项就是这个模板**自己声明过**的
  主机——`[[targets]]` 列了哪几台就是哪几台，`target` 只写了一台就只有那一台；一份还没写主机的
  文档才把 `ssh_config` 里的主机（加 `internal`）列出来，因为那一次选择就是**把主机写进文件**的
  动作（`forward.host`，语义见 `docs/api.md`）。主机和隧道**一起追加在文件末尾**：一次「添加转发」
  只改一处，写出的 `target` 是它下面那张表的标题，而不是开头一行、结尾一张表——那两处编辑只有合在
  一起才讲得通，而人看的是他正在看的那一段。加完文本框会滚到新增的这段并选中它。之所以不给全部
  主机：选中一台文档里没有的机器，兑现它只能改写这份模板里的**每一条**隧道，而那已经不是「加一条
  转发」了。已声明主机的文档里选一台它没有的，会被拒并说明该用 `[[targets]]`；主机是洞
  （`target = "{{target}}"`）的模板不问这个问题——主机是包的使用者填的参数，没有可挑的东西。用
  `[[targets]]` 的模板，列表把每条隧道标上它属于哪台机器、也允许逐条删，同一份隧道写在两台机器下
  就是两条。

- **`apply ext` 让跑着的和磁盘上的一致。** 不带名字走一遍全部模板：文件说了别的就重建，新出现的
  带起来，目录没了的把会话和状态一并丢掉，停用或已 Stop 的只报 `parked`、不去碰。“和磁盘一致”
  不是一个针对某个扩展的请求，所以不会顺手把谁重启；带名字就是那一个——重读、需要时重建、重试
  target（会清掉 Stop，因为点名是最新的表态）。回复按名字分组（rebuilt / unchanged / parked /
  removed / broken），因为“它有没有接住我的修改”不能用一句 success 回答。

  **顺带补上一个没人能发现的洞**：目录被手工删掉的扩展，`Forget` 只在一个名字被走过时才可达，
  而 store 已经不再列出它——进程就一直跑着，没有任何东西还会提到它。现在这一趟会走过所有仍有
  状态的名字。

- **`apply ext` 会看见 `config.toml` 旁边的文件。** 一个进程握着它启动时那个脚本：`git pull` 换掉了
  `run.sh`，而命令行一个字没变，于是“文档没动”和“什么都没动”是同一句话，扩展继续跑旧代码，唯一
  能救它的 `apply ext` 也看不见。现在比较的是目录本身（每个条目的名字、大小、修改时间），所以换了
  脚本会重建、只是 `touch` 一下会重建一次（错在便宜的那一侧）。只看扩展自己的目录、只看一层：
  `command` 从 `/srv/app.py` 读的文件仍然不在其中，没有任何规则能覆盖它。`get ext` 的
  `pending_change` 仍只讲文档，因为那条路每帧每行都会被问一次。

- **stdio 桥成了可导入的包：`pkg/mcpbridge`。** 它原来整份在 `internal/` 下，只有 termcp 自己能用，
  别的程序想嵌一份只能照着重写，而重写的版本通常少掉 SSE、keep-alive 与失败报告。现在
  `mcpbridge.Run(ctx, Config{...})` 可以从任何模块导入，两种传输、探活、收尾都在里面；包只依赖
  标准库。`Config.ReadyTimeout` 让调用方在端点还没接受连接时先等一会儿再转发第一条消息——宿主
  同时拉起桥和实例时，那条 initialize 不会以 connection refused 收场。`Config.PresencePath` 让
  keep-alive 去调用方实例真正当作「有活动」的那条路由（默认仍是 `/api/version`）。

### 修复

- **纵向缩小的扩展编辑器看得见还有内容。** 那个对话框可以拉角，缩到最小高度时正文比窗口高一半，保存和
  取消落在窗口下面——而页面层是全站关掉原生滚动条的（一条系统灰槽在深色面板上像渲染错误），所以除了滚
  轮之外没有任何东西提示下面还有。现在只有这一个正文保留一条细滚动条，用面板自己的颜色；别的面板照旧
  没有，因为一个装得下自己内容的面板没什么要说的。

- **同一个关闭按钮不再有两种画法。** 那个 × 被内联复制了 19 份，其中 7 份（配置存储的 6 个、分享的 1 个）
  已经漂移掉了 `stroke-linecap="round"`，于是同一页里一半的 × 是圆头、一半是方头，没有任何东西会报错
  ——复制出来的图标没有编译器。现在它只定义一次（`index.html` 里的 `#i-x`），19 处引用它，测试会拒绝
  任何一处重新画上去。

- **拖动扩展编辑器不会把它关掉了。** 那个对话框有一个可以拉的角，而它同时还在监听「点到背景就关」——
  背景就是对话框自己铺满全屏的那一层，所以一次缩放拖到面板外面松手，落在背景上的那次点击被当成「点到
  外面」，编辑器连同刚写的文档一起消失。两个手势在那一刻无法区分，赢的是用户没想做的那个。现在这三个
  扩展对话框（编辑器、预览、hole 值编辑）都只从自己的控件关：标题栏的 ×、取消、Escape。浏览器里实测：
  拖出去松手仍然开着，缩放角照常工作，× 和 Escape 仍然关得掉。

- **并发写 manifest 时，“暂时打不开”不再被当成“这个 channel 不存在”。** Windows 上，发布 manifest
  的改名与读取撞在一起，失败的是**读**，报的是“文件正被另一个进程使用”——那不是“没有这个文件”。
  加载器把每个错误都读成第二种，于是丢掉了明明在磁盘上的 shell：实测并发重写时约 3% 的加载会丢一个，
  用户看到的是重启后会话回来了、channel 编号却从头开始，新开的 channel 和仍然应答的
  `termcp://#<sid>:3` 撞号。现在读这一侧的 sharing violation 与写那一侧同样重试（同一个预算），
  而“文件真的不在”“内容是坏的”仍然立刻放弃。

- **模板指向这台机器上没有的程序时，拒绝来自事实，不来自计时。** 启动一个 channel 要等它证明自己
  活着（700ms），可「程序不存在」的代价是外面那层 shell 的启动时间——机器忙的时候它比 700ms 长，
  于是扩展被报成 `available`，句柄指向一个已经死掉的进程（就是 #183 那条回复），在同时跑着浏览器、
  编辑器和游戏的机器上五次里错一次。现在先读「这个程序在不在这台机器上」：本地 channel、且命令是
  不含路径分隔符的名字（带分隔符的是路径，交给 shell 自己的规则；远端是那台机器的事）。读出来不在，
  就直接回 `no such program: …`，一个连接都不用拨。
- **`rm ext <name> --dry-run` 不再真的删。** 那面 flag 是 session 的（预览「删掉会损失什么」），
  而 host、模板、alias 三种根本不看它——于是要预览的人拿到了删除本身，`rm alias ll --dry-run` 把
  alias 也删了。现在这三种都按名拒绝，和 `rm <file>` 一样：会悄悄删的预览比没有预览更糟。
  `--force` 同理：它守的是「正在跑的会话里那份否则不会再被提到的记录」，三种都没有，所以加上它
  也被拒，而不是被静默吞掉。
- **等待输出不再每秒问五十次“到了吗”。** `--until` 和 `call`/`recv` 的等待都是在轮询：每
  20/25 毫秒看一眼这个 channel 的字节数涨了没有，没涨就再来一次。一份支持报告里，一个等 prompt 的
  `--until` 因此输出了三万三千次内层读取、六万六千行日志——字节数从 56578 到 56578 没动过，每次读回来
  的 774 字节完全一样，看上去像死循环。它不是：字节是从管道读进这个进程的，而 channel 的输出缓冲区
  **本来就会在每次写入时关闭一个 channel**（`read` 的游标早就在等它），所以“有没有新东西”从来不需要
  去问，是会被通知的。现在两处等待都等那个通知，到点（调用方自己的窗口）才结束；`--until` 还在 size
  没变时直接跳过读取——同样的字节不可能给出不同的答案。一个静默十六分钟的等待，代价从三万多次读变成
  零次读。

- **被杀掉的进程不再报成 `exit code 4294967295`。** SSH 的 exit-status 字段是 uint32，这一侧按
  int 读回来；对端撕裂通道、而不是进程自己结束时，那个字段里是 -1，于是作者唯一能看到的那行理由
  写着 `exit code 4294967295`——一个没有进程会以它退出的数字，读起来倒像是子进程自己那行 banner
  才是原因。现在同一处说的是进程被结束了、不是自己退出的，也就是实际发生的事。
- **Ctrl+C 不再等五秒。** `/sse` 与 `/stream` 是永不自己结束的响应体，`http.Server.Shutdown` 会等每个活跃
  请求结束，而唯一能让它们结束的 `mcp.Stop()` 原本排在排空之后——于是只要挂着 MCP 客户端，每次停止都要
  坐满 5 秒超时才轮得到它。现在传输先关、再排空 socket，停止回到毫秒级；`TestAnOpenSSEStreamDoesNotDelayShutdown`
  钉住这个顺序。
- **连接对话框的字段恢复了各自的尺寸。** 弹窗的默认字段规则写成
  `input:not([type="checkbox"]):not([type="radio"])`，两个属性选择器把它抬到 (0,3,1)，压过了每条
  组件自己的规则：密码框拿不回 `4px 28px 4px 8px` 的内边距，长密码跑到眼睛按钮底下，而那个按钮
  按输入框的高度撑开、比输入框低 12px，点下面那条空白也能把密码转成明文。把整条默认选择器包进
  `:where()` 后它不再贡献特异性，弹窗里每个字段回到各自的尺寸。
- **On Windows a refused SOCKS5 request now says why it was refused.** Both refusals — a command
  this proxy does not serve (0x07) and an address type it cannot read (0x08) — answered with the
  RFC 1928 code and then closed a socket that still held the rest of the caller's request; Windows
  turns that close into a reset, and a reset discards the answer. The caller read "an existing
  connection was forcibly closed by the remote host" instead of the code. The reply is now written,
  our side half-closed, and the remainder drained before the close.
- **An empty reply from a terminal now says why it is empty.** `run` on a pty answers `204` when
  the window ended and nothing in it could be shown as text. It used to say nothing at all, which
  is byte-identical to a channel that no longer exists. It now names what happened — a terminal
  echoes the line it is handed and repaints with escape sequences, so a window can be full of
  bytes and empty of text — and points at `read <channel> --raw`, which shows them.
- **一个刚 `exec` 完就发出的信号不再被丢掉。** 客户端可以在 exec 被接受的那一刻就发 TERM，而
  处理 exec 的是另一条 goroutine：转发器已经在跑，去取子进程却还是 nil，于是信号被丢在地上，
  `sleep 60` 一直跑到自己结束。sshd 没有这个窗口（它的会话循环先 fork 再读下一个请求），这里
  补上的是队列——早到的信号由转发器留着，子进程一出现就投递。
- **关掉服务时，一个正在刷新的页面不再把守护进程带走。** 加密的 keychain 在关闭时会被整体撤掉，而
  读主机列表的那条后台 goroutine 还在算每台主机的第二层：它先问了一次快照「有没有 keychain」，
  然后为每台主机**再问一次**——中间正好被关闭插进来，第二次拿到的快照里 keychain 已经是 nil，
  于是空指针把整个进程打挂（日志里的栈是 `(*Keyring).activationKey` ← `loadRefs`，来自一条
  WebSocket 会话循环）。两处都修了：一轮加载只取一次快照，keychain 由调用方传下去；
  `*Keyring` 的每个方法都先过 `loadState()`，nil 接收者（「本进程没有 keychain」）和已销毁
  （`Destroy` 之后）都返回各自形状的中性值——没有 key、没有计数、`ErrClosed`。此前十八个方法里
  有八个这么做，剩下十个从代码上看不出区别，而崩的那一个就藏在这十个里。现在有一条按源码判定的
  守卫：任何绕过 `loadState()` 直接读 `k.state` 的方法都会红。

## v0.2.10-rc.3 — 2026-12-08

### 破坏性变更

- **A frame is data. JSON written into the command line is now refused.** `call <peer> '{…}'`,
  `--data '{…}'` and every other spelling that puts a frame in `cmd` answer `400` with the three
  routes that parse: `cmd "call <peer>"` with `args: {"method":"Ping"}` (a call that names no
  reference takes its whole table AS the frame), `cmd "call <peer> <tool>"` with the object in
  `args` (an MCP tool's arguments are the object), or `@/tmp/frame.json` / `--file` for a frame
  too big to type. The permission comes from the line being split into words before anything
  reads it: a frame with a space or a quote in it arrives at the peer as something else, and the
  quoting that fixes that has to be got right twice, in the line and in the JSON. A frame in
  `args` is inserted as its JSON text, so nothing is ever escaped twice.

### 新增

- **`call ext:<name> <tool>` is the stable address of an extension's tools.** It resolves the
  extension afresh on every call, so a handle that has been recycled cannot address the wrong
  process, and `ls ext --tools` lists every extension's own tools with the one call each takes.
  An extension whose shape has no tools answers with that shape's own next step — a file window,
  a terminal, a tunnel — instead of "nothing to call", and `open ext` on a disabled one is a
  `409` rather than a `200` carrying no handle.

- **An extension is a document.** `get ext <name> --template` returns the bytes on disk exactly,
  `edit ext <name> --old-text … --new-text …` changes one place, `--apply` re-reads and answers
  what it did, and `ext:<name>/…` is an address for `read`, `write`, `ls` and `--op replace`. An
  edit therefore no longer rewrites the file it came from, so keys and comments this build does
  not model survive it — the fifteen field flags that carried structure through the command line
  are gone, and the document is the only write path.

- **Stop is the runtime half of off.** `POST /api/extensions/{name}/stop`, the panel's stop key
  and `close ext` pause a running extension without touching whether it is enabled, and an
  attempt a stop overtakes yields to it instead of coming up behind it.

- **A prompt is readable, and a frame the server sends is yours to answer.** `get <peer> prompts`,
  `get <peer> prompts <n>` (which `help prompts` now answers as a page), `read <channel> --frame`
  on a channel that is an MCP server, and `call <channel> --send <frame>` for the server's own
  requests.

- **`allow` has three spellings and three meanings.** Absent derives the narrow set the shape
  needs, `[]` means nothing at all, and a list means exactly those. `ls ext --json` answers the
  extension list as data for callers that would otherwise parse the rendered rows.

### 改进

- **A frame re-reads only the extensions that moved.** The Extensions panel rebuilt every row
  from disk on every sessions frame, and the socket sends one for any change anywhere: 161ms cold
  became 63ms, and a warm frame costs 9ms. Status is deliberately never cached — a cached row
  would hide a channel that died and a template that just arrived on disk.

- **A batch is one request.** Stop, start, disable and enable, the dock's close-all, the archive's
  erase key, importing a keychain backup, deleting a set of keys and writing their words down all
  send the whole selection at once and answer per member. With five panels open the workspace
  reads every open window's shell list in one request per frame instead of five.

- **The Extensions header fits a phone.** Stop, start, disable and enable were four wordless
  glyphs, two of which were the same dot at 14px; they are one "Actions" key whose menu spells
  every verb, and the bar no longer scrolls sideways down to 380px.

- **The help pages stopped teaching calls that get refused.** `help <misspelt word>` suggests the
  one meant, a word an MCP address does not have is refused by name on both doors, a rejected
  `--host` names the command that was meant, and the truncation notice names the axis it cut.

- **No hint teaches a frame written into the command line any more.** `call` refuses JSON typed
  into the line — the line is split into words first, so the quotes arrive at the peer as
  something else — and it refuses it by name, pointing at `args`. But six hints still taught
  the spelling it rejects: the bad-`--file` refusal ended with "pass the frame inline when it is
  short", the bad-`@<path>` refusal spelled `call <peer> '{"method":"…"}'`, the tool-argument
  refusal said "bare or in single quotes", `frameSpelling` taught the shell splice (and four
  refusals quote it), and the `jrpc`/`cdp` pages led with `call <peer> '{"method":"Page.enable"}'`
  on every example. A caller that followed one was refused by the other, with no way to tell
  which held the rule. All of them now name the routes that parse, shortest first: a `call` with
  no reference takes its whole argument table as the frame, a tool call takes the object as its
  arguments, `$F` names a value that is reused, and `@<path>` carries one too big to type. A
  source-and-page gate in `internal/mcp` fails if the refused spelling comes back.

- **Which verbs take their argument table as their payload is now a declaration on the verb.**
  Before, the route was inferred from `PayloadSpan == SpanVerbatim`, which was wrong in both
  directions — it opened the route to every verb that happened to declare a verbatim payload and
  hid it from a data verb that declared no span. `Op.TableIsPayload` says it explicitly and only
  a document verb may declare it (`call` does); for a shell-line verb "the arguments are the
  payload" would mean "the arguments are the command", so the default stays closed.

### 修复

- **`help run` taught a key spelling the parser refuses.** It said `key <channel> ctrl-c,
  ctrl-d`; `key` accepts `ctrl+c, ctrl+d` and answers `unknown key "ctrl-c"` for the other.
  The page a caller reads to unstick a foreground program was the page that sent it to a
  refusal — the same class as the frame spellings above, and the last one in the tree.

- **`ls --json` and `ls --tools` are refused where they change nothing.** Both belong to
  `ls ext`, and both were accepted and ignored on every other listing: `ls --json` answered
  prose to a caller waiting for JSON, which is exactly the "a flag that parses and does
  nothing" the same page says it refuses (`read --all` is `unknown flag for read`).

- **`help reply` says when `Completion` is absent, and lists `Status` and `Expanded`.**
  The header table defined `Completion` as "the shell printed its prompt: the line
  finished", which reads as a promise it is always there — a pty `run` never produces it,
  and its absence means the state is unknown. Two headers a caller sees in replies
  (`Status` / `Exit-Code` on a one-shot, `Expanded` on a `dry_run`) appeared in no table.

- **`edit ext <name> --apply` now really re-reads the file.** It answered "config.toml had
  changed … so it was re-read and what it holds was rebuilt from the new template" and then
  did neither: the call went to the retry path, which never reads the document, so the
  fingerprint kept describing the old template and `pending_change` stayed set forever — a
  second `--apply` said the same thing again. `write <session> file ext:<name>/config.toml`,
  an editor and a git pull all reach the reconciler through this one door, so the one door
  has to actually open it.

- **A zero channel index is told where the counting starts.** `<session>:0` reads as "the
  first channel" to anyone counting from zero, and a handle whose index is 0 names the
  session — so the lookup fell through to `Shell 'x:0' not found`, a 404 about a name the
  caller believes it copied correctly. The refusal now says the indexes start at 1 and
  names the channel that exists.

- **`help ls` names the columns a row actually has.** The legend said NAME, STATE, ADDRESS,
  NOTES; a row also carries MODE and AGE, and a session row has no mode.

- **`dry_run` is honoured by the one-call shortcut.** `{"run": "…", "dry_run": true}` executed:
  the shortcut branches off before the DSL's dry-run path, so the branch that returns without
  running was never reached. That made "check this dangerous command first" the act of running
  it — the header `help reply` defines as "validated and not executed" was simply absent.

- **An image the budget withheld now says so, and says what to raise.** Dropping it was silent,
  so "the budget took the picture" and "this client does not render image blocks" looked
  identical: one folded placeholder. A tool whose description promises a native image block
  could only ever return an icon at the default 32768. The reply now carries a `Media:` header
  naming the type, the base64 length, the limit it did not fit in, and the `total_bytes_limit`
  that would carry it.

- **A revived peer says it was revived.** `mcp:N` is a handle rather than a pointer into a live
  table: using one whose connection died rebuilds it under the same number. The caller could not
  see that happen — a process that was not running started answering, and nothing in the reply
  said "this is one I just started". For an extension that matters: the new process has none of
  the old one's memory, and a caller that does not know will trust state that is gone.

- **`read <dir>` reports the depth it used.** Listing walked five levels while every page said
  one, because the listing used the search depth and the listing depth had been dead code since
  it was written; the reply also promised a page limit that had been removed. `--bytes` was
  accepted and dropped outside one shape — `read <s> file <p> --offset 3 --bytes 5` answered
  twenty bytes. Both now agree with what the flags say.

- **A frame the peer sends while a `call` is in flight is published, not just stored.** Whoever
  reads a frame is the only one who sees it — reading moves the cursor — and the pump is not the
  only reader: a `call` waiting for its own id reads the same bytes, and so does `read --frame`.
  So a notification that arrived during a call reached exactly one caller and fell out of the
  event stream for every subscriber. Publication now happens where the frame leaves the stream.

- **A Stop that lands while an extension is still coming up no longer leaves its connection open.**
  The sweep that closes connections nothing names could only close what a group already held — and
  a group that is still dialling holds nothing — so it dropped the group instead, and the dial
  completed into a connection nothing named and nothing held. It stayed for the life of the
  process, holding a channel nobody had asked for. The group is marked now, and the attempt closes
  what it built. Caught by the test for the same race: three failures in six runs under
  `-race -cpu=1`.

- **A frame taken from `args` keeps the JSON types the caller wrote.** The route above rebuilt
  the frame from the substitution table, which holds every value as text — and text cannot tell
  the string `"2.0"` from the number `2.0`. So `args: {"jsonrpc":"2.0","id":1,"method":"tools/list"}`
  reached the peer as `{"jsonrpc":2.0,…}`: valid JSON, wrong type, answered with a parse error
  about a frame the caller never wrote. The values now travel as the JSON they arrived as.

- **`help --errors <topic>` works.** A valueless flag was still run through the rule that
  refuses a value cut short, so the topic after it was read as "a separate word after the value"
  and refused with a message describing a value flag `help` does not have. `help <topic> --errors`
  worked, which made the rule look positional when it was a false positive.

- **`run --force` and `close --later` are explained where they are listed.** Both verbs show
  their flags and neither flag had a line anywhere — `help force` and `help later` answer
  unknown directive — so the two that change what a command does were the two a caller could
  only learn by trying.

- **A session that dies while a channel is opening no longer races the flush.** Two steps on each
  side — the re-check and the `Add`, the `closing` store and the `Wait` — left an `Add` on the far
  side of a `Wait` that had already seen zero. One token orders both halves now, and a source gate
  reads the two functions rather than waiting for a runner to lose the lottery.

- **The switch and Stop are orthogonal.** Re-enabling a stopped extension no longer resumes it —
  the WebUI's own save path was doing that as a side effect — and a stopped extension whose switch
  is on reads `idle` rather than `disabled`.

- **A switch works on a template this build cannot read.** `enabled` lives in `state.toml` and is
  written and read without loading the template, so a package that declares no capability this
  version knows still has a working switch. A switch aimed at a name that is not there is a `404`
  rather than a new empty directory.

- **An extension whose process died stops being reported as `available`.** A `call` to a stdio
  extension waits as long as one to an HTTP peer, subscribing to an extension reads its channel
  and hears the whole lifecycle rather than only the ending, and the pool keeps one session per
  host even when two calls arrive together.

- **A change made behind the store's back is reported**, and a template nothing has read yet is
  reconciled by the first read of it instead of answering `probing` for the life of the daemon.

- **The extension list no longer moves under the hand that is using it**, and two menu bugs are
  gone: a menu's width no longer loses to a shared rule declared later, and Escape closes a menu on
  a column whose mode can never be left.

- **The reference no longer claims `idle_timeout` defaults to ten minutes.** It has no default, and
  the page now states the two rules a reader was left to infer: `resident = true` and
  `idle_timeout` are mutually exclusive, and a declared `forwards` entry suspends collection for
  that host alone.

- **A verb that declared half of its payload contract could store `$MISSING` as literal text.**
  `PayloadType: PayloadVar` says the payload is one reference; whether a shell reads the resolved
  text is a second declaration, and a verb that left it out inherited the shell's permissive
  reading from a zero value nobody wrote. `put daily $MISSING` with no `vars` then passed and the
  eight literal characters went into the database, answered `ok`. The undeclared value is now its
  own thing (`SpanUnset`), and it reads STRICT: an undefined name is refused and named. A shell
  line must say so — `run` and `input` declare `SpanCommandLine`, so `run h:1 $cmd` with no vars
  still passes through to the terminal. The positional half had the same hole: `$1` with no
  `args` at all was stored literally while `$2` in the same place was refused; both now follow
  the same rule.

## v0.2.10-rc.2 — 2026-11-30

- **`help ui` now teaches a person, in their words.** The page already mapped every panel
  for an agent; it did not give it the translation, so an agent asked to teach a human had
  to invent the click order, the panel names and what only a person can do — differently
  every time. It now carries a read-it-out script (Hosts → Add Host → Test → Save →
  Connect), the three facts a person needs before the first task (a saved host is not a
  working one; Review is their switch; the three things only they can do), the panels in
  the words on screen, and what 409/403 mean to a person rather than to a call. A test
  checks each label it tells the agent to say against the UI's own catalog, so the guide
  cannot name a button that does not exist. It also says what the agent must NOT do to
  check: no access to the person's browser, never ask for their debug port — the Web UI is
  going behind its own authentication, and a browser an agent can drive is a browser whose
  session it is. The words come from the page, checked at build time, not from the person's
  tab. `help cdp` says the same: a debug port is something an operator exposes on purpose,
  never a way into the UI.

- **The best-practice page is called what it is: `help best-practices`.** "practice" reads
  as rehearsal before it reads as "practices", so the page answered to the wrong first
  guess — it is now `best-practices`, with `practice`, `examples`, `usage`, `cookbook`,
  `recipes`, `patterns`, `tutorial` and `rules` as aliases, `--errors` following every one
  of them. The name describes the default page (the shapes that work, measured over 4625
  calls, plus three whole jobs); the failure catalogue stays behind `--errors`, which the
  page's own opening lines say, because a name that promised mistakes would be as wrong as
  one that promised only rules.

- **`help` now indexes capabilities, not words.** A caller that arrives with a job — move
  a file, read the page the person has open, talk to its own service — read a list of verbs
  and topic names and could not tell that its job was on it, so it concluded the capability
  was absent while the page sat one call away. The empty `term()` reply gained a task index
  (need → door → the page that answers it: transfer, several files, a browser, another MCP
  server, JSON-RPC, a port forward, an archived session, a person's decision, a long job,
  an alias), and the `help` index now prints one line per topic page saying what it is FOR
  instead of only its name. A test requires every name in that index to answer a page.

- **The interface now says what a person does, not only what a call does.** Five new
  pages, reachable by the words a caller already types: `help ui` (the browser, panel by
  panel, with the panels an agent must never turn), `help practice` (`--errors` adds the
  counted failures each shape replaces), `help reply` (codes and the headers that change
  the next move), `help review` (the gate that can hold a call) and `help events`
  (subscriptions, and that `term` cannot call them). `help keychain`, `help share`,
  `help daemon` and friends land on the ui page instead of answering "unknown directive"
  about a word the interface itself prints.

- **`--local-path` exists, because a download could not be spelled.** `read <session>
  file <path> --mode file` answered 500 "local_path required for file mode" and no flag
  named the destination, so the one operation a coding agent reaches for — move a file
  between machines — went back to `base64 | run cat`. The flag now lands the bytes on the
  machine running termcp, `write --local-path` is refused by name (bytes going in come
  from `--data` or a pipeline), and `help file` answers "copy this to that machine" as a
  choice: same session → `run`, two sessions → `read | write`, off the host →
  `--mode file --local-path`, into a session → `--data`.

- **`help cdp` says when to use this browser instead of your own** — the person's cookies,
  their logins, the tab they are looking at — and shows the frame as an object passed
  through `$F`, because the quoted-string form is the failure a third of the counted ones
  share.

- **`connect use:<host>` works, and a mistyped profile is not a server fault.** The
  locator `run use:<host>` teaches was rejected by `connect` (500, "invalid ssh config
  name" — a colon is not a legal name), and `open use:<host> cdp …` answered about a
  session literally called "use:internal". Both now resolve the host, and a name that is
  not a profile is `400 invalid_argument`.

- **`help run`, `help session`, and any word that is both a verb and an argument** now
  carry the argument's contract: `{"run": …, "session": …}` was the one shape a caller
  saw in the schema and could not look up.

- **`help capability` exists, generated from the table the gates consult** — 45 names,
  the gate each sits behind, and that `--allow` and `--paths` are AND, not OR. The
  vocabulary appeared in replies (`allow: [shell.input, …]`) and on no page.

- **A locked profile answers the same code whichever verb meets it.** `get host` said
  409 `host_locked` and `connect` said 500 for the same entry; both are 409 now, with the
  `notify` path in the body. `get ext` distinguishes "exists but does not load" from
  "not found", `get --op chmod` points at `write`, and `write --op` lists its vocabulary.

- **`vars` takes an object**, the same rule `args` follows, so a CDP or MCP frame does not
  have to be assembled as a string and escaped. `secrets` stays string-only.

- **A frame is data, so nothing is spliced into it any more.** `call <peer> '{"e":"$1"}'`
  used to be substituted on one path (raw, so a value containing a quote broke the JSON) and
  left as the literal text `$1` on another (so the peer received `$1` and the call reported
  success) — the same mistake with two different outcomes, and 53 of the counted failures in
  the audit were it. A reference-shaped `$` inside a frame, or inside a tool call's
  arguments, is now refused with the shape that replaces it: the table IS the frame
  (`vars:{…}`, `args:[{…}]`, or `$F` as one whole value). A `$` that belongs to the
  JavaScript itself (`$(`, `$el`) travels inside that object unchanged.

- **A `call` needs no name at all: its table IS the frame.** `{"cmd": "call s3 cdp:1@T",
  "vars": {"method": "Runtime.evaluate", "params": {"expression": "document.title"}}}` is the
  whole call — one object in `args` is taken as the frame, and `vars` is turned into it key
  by key. A DevTools call is JSON, and JSON written inside a shell line has to be escaped
  against a grammar that also owns `$` and `|`; naming it (`$F`) worked and still does, but
  the name was a step a caller could forget, and forgetting it answered "cmd never
  references $F". Every other verb keeps that refusal, because there an unreferenced value
  really would be dropped.

- **The instance's own MCP endpoint can subscribe to extension events.** A peer that
  speaks on its own (`notifications/<its own name>/<event>`) used to reach only a client
  attached to `/ext/{name}/stream`, so watching several extensions meant holding one MCP
  session per extension. `termcp/subscribe` (`{"ext":"name"}` or `{"ext":"*"}`) now
  delivers them on the main endpoint as `notifications/termcp/ext`, wrapped with the
  extension's name so a subscriber knows who spoke; `termcp/subscriptions` reads the set
  back with `delivered` / `dropped` counters, and a name that is not an extension is
  refused with the ones that are. Delivery is from-now-on: no replay, no queue — a client
  that was not attached missed it, and the reply says so. A subscription also counts as
  use: a watched extension is not idle-reaped (an event-only peer is never "asked"
  anything, so the window would otherwise remove exactly the peer somebody is listening
  to — a client holding an open `GET` stream on `/ext/{name}/stream` counts as watching
  too, not just a subscription), subscribing starts a lazy one, and the channel ending reaches subscribers as
  `notifications/termcp/ext_state` instead of as silence.

- **`--until` no longer matches a colourised echo of your own command.** A shell that
  highlights the typed line (PowerShell's PSReadLine, zsh syntax highlighting) puts SGR
  sequences *between* the words, so the echo never appeared as one contiguous substring:
  the byte search found nothing, the echo stayed in the window, and `--until` answered
  `Completion: matched` a fraction of a second after typing, before the command had run.
  The echo is now recognised line by line with the colour removed for the comparison
  only, which also covers ConPTY repainting the line on a later poll.

- **`args` also takes an object, so a frame does not have to be written into the command
  line.** The list form is unchanged (positional `$1`, `$2`, …); the object form is named
  (`$NAME`), inserted by the same rule in both: a string verbatim, every other JSON value
  as its compact JSON text — so `call s1:0 cdp:1 $FRAME` with
  `args: {"FRAME": {"method":"Page.navigate","params":{…}}}` carries the frame as the
  object it is, instead of as a quoted string inside `cmd`. A digit-only key is refused
  (`$1` is positional, so the entry would name something no reference reaches), and one
  name may appear in `args`, `vars` or `secrets` but never twice.

- **An extension's endpoint now ends its client's session when the extension does.**
  `/ext/{name}/stream` is the shape a subscriber waits on, and the peer behind it is a
  process: when it exits, when its channel is closed, or when the idle sweep reaps the
  extension, the publisher is gone and every attached client kept a `GET` stream that
  could never carry another frame. Nothing about that death reached the stream — the
  keep-alive kept it warm, so a quiet subscription and a dead one were the same bytes.
  A closed session now wakes its stream (and the pump recognises a peer whose pipe
  closed, which used to spin the reader and never conclude the channel had ended), so
  the client sees the stream end and its next request answered `404`: initialize again,
  which restarts the extension and re-subscribes.
- **The host menu speaks the page's language.** Four batch-menu entries (lock,
  unlock, activate, deactivate) are built by a module rather than authored in
  `index.html`, so they were inserted after the translation engine's first pass over
  the document and kept the English fallback written beside their keys — on a Chinese
  page. They were translated only when a theme's resource fetch happened to re-apply
  the catalog afterwards, which is a race: a cached theme resolved before the markup
  existed and left them English, a cold one resolved after and did not. The catalog
  is now applied once more when the document finishes parsing, so a string a module
  builds no longer depends on which fetch won.
- **Ticking a host now points at the batch key.** In select mode the key that acts on
  the selection sits at the right end of the toolbar while the eye is on the card
  just ticked, so nothing said where to go next. Every tick flashes that plate once
  — accent border and glyphs, a ring expanding out of it — and the flash is disabled
  under `prefers-reduced-motion`, where the lit card and the count already carry the
  same news.
- **One verb for taking a host out of here.** *Export Config* and *Share selected
  host* were two menu items for one intention: the same profile document leaves the
  machine either way, and only "who may open it" differs. The batch menu now carries
  one *Export or share*, and the dialog asks that question once — a plain TOML file,
  that file sealed with a passphrase, or one profile sealed to the other person's
  public key as text to paste into any chat. The passphrase answer was already
  implemented on the server (`X-Termcp-Password`) with no UI at all, and the import
  dialog could not supply one, so a sealed `.enc` file downloaded from the page could
  not be opened again from the page; both ends speak it now.

- **A key must have a name.** An empty label used to be legal and the list rendered
  it as the key's short hash — a row whose only distinguishing feature was a
  hexadecimal prefix, in a list whose whole job is telling keys apart. Create and
  rename now answer `400 key_label_invalid` for an empty or whitespace-only name, and
  a nameless key cannot be created by the panel, the REST route or an agent. The one
  key that is named without being asked is the one a store is born with, which is
  called `default` and renames like any other.
- **The instance serves before it finishes reading yesterday.** Restoring the session
  registry — one manifest read and one fsync per archived session — used to run while
  constructing the server, so a data dir with a few dozen sessions kept the port
  closed for seconds and an MCP client whose handshake times out in 8 s reported
  "0 tools" against an instance that was only still loading. The socket is now bound
  first and the history is restored behind it; `GET /api/daemon` publishes
  `"restoring": true` while that is in progress, so "not up yet" and "up, still
  loading" are distinguishable without watching a clock (#353).
- Restoring yesterday's sessions writes back only the records it corrected. It used
  to persist the whole list — every archived manifest and every shell under it, one
  fsync each — to change nothing: 2000 archived sessions cost 19 s of background I/O
  on every start, now 0.5 s. A record that still says "running" is the one thing a
  restart has to report to disk, and those are the only ones written.
- **Listing hosts no longer rescans the store per host.** Two helpers answered a
  per-host question by reading everything: the storage-mode lookup re-read the whole
  `ssh_configs/` directory to match a name's spelling, and loading a profile asked the
  catalog listing after the profile's own directory had already answered. On Windows,
  where one directory read costs ~150 µs and one file read ~100 µs, that turned a list
  of 1000 hosts into 2.4 s; it is 0.3 s now, and the storage mode arrives with the load
  instead of being re-derived afterwards. The exact-name lookup comes first and the
  case-insensitive scan only runs when there is no directory to look at.
- Opening a data dir no longer reads the host catalog, and listing hosts is no
  longer quadratic: one name is resolved by reading that name's directory instead of
  rescanning all of them. 245 encrypted hosts: 143 s → 0.6 s to start, 138 s → 0.6 s
  to list.
- Connections at rest now have **two independent switches**. A key can be *loaded*
  (its 24 words are unsealed into this machine's memory, so it can read what the key
  seals) or *released*; a host, separately, can be *activated* or not. Reading needs
  both, and neither half alone opens a body: loading a key unwraps the profile's
  data key, while activation derives the other half from the host's own passphrase
  salt. Loading a key no longer makes every host it seals readable.
- A key's passphrase is a property of the **key**, typed once per key and never
  written to disk, so one restart means one prompt per passphrase-bearing key rather
  than one per host. A batch activation covers the whole selection or nothing.
- **Each key has one root**: the 24 words. Its slots are several ways to unseal those
  words — this machine's credential store, a mounted KEK file, `TERMCP_CONFIG_KEK` —
  not several secrets, and the word/phrase wrapper is gone because a phrase sealing
  the key derived from that same phrase meant nothing. Words can be shown on demand
  and re-created anywhere.
- There is no store-wide lock and no key that is privileged (`default` is just the
  name a store's first key starts with) — and no index either. Each host
  is one directory under `ssh_configs/`, and *which key seals it* is the `keyID` in
  that host's own envelope header, so the list of hosts is the directory listing and
  any one inserted key can read it. An encrypted host's activation state lives in
  its own directory (`active`), next to the ciphertext it describes, so one key can
  no longer become the single point of failure for every other host. Encrypting a
  host names its key explicitly. Plugging in a key, activating a host and showing
  the words are human-only actions — an agent request is refused even with a valid
  token.
- **A wrong passphrase is refused, and it is said where it was asked.** Sealing a host
  to a key that carries a passphrase proved nothing, so a typo did not fail: it sealed
  that host to the typo, answered 200, and left the key's other hosts sealed to the
  real passphrase. The store now verifies the passphrase against a host the key already
  seals (each host's own salt is the verifier; a stored one would be an offline oracle)
  and answers `400 passphrase_incorrect` with nothing written. Setup is unchanged for
  the first host, which is the sealing that defines the passphrase.
- The dialogs that ask for a passphrase now answer in place. Loading a key keeps its box
  open when the passphrase is wrong, with the reason under the field and the input
  selected for the retype; activating does the same instead of closing and writing the
  reason into the keychain panel, which is not open when the action starts from a card.
  Any failure raised from a card while the panel is closed is reported as a toast —
  before, it went only into a panel that was not on screen.
- **Loading a key can activate its hosts in the same answer.** A key that carries a
  passphrase asks for it once and spends it on both layers: the words go into memory and
  every host that key seals becomes readable. A wrong passphrase rolls the load back, so
  a key is never left "loaded" with nothing it seals readable. Releasing a key never asks
  for anything — the words leave memory and the passphrase has no part in that direction.
- A host card carries two controls and they answer different questions: the **padlock** is
  storage mode (locked = ciphertext, unlocked = plaintext TOML), and the caption above is
  the second layer. Neither the lock nor deactivation asks for a passphrase; encrypting
  and restoring each confirm first, because they change the form the bytes are kept in.
- Loading a key from the keychain row asks for its passphrase there too, so the row's
  "load" button cannot leave a passphrase key loaded and every host it seals unreadable.
- Keys can be named, rotated (keeping or resetting their passphrase), backed up together, filtered by name, and deleted with a list of the hosts still in the way; encrypted hosts can be re-keyed directly onto another key in memory.
- Addresses and user names can be masked globally; `?reveal=true` prints them. It
  changes what is displayed, not what is stored, dialed or validated.
- Hosts can be shared between people as text. Pick a host, paste the other
  person's public key, and send them the block that comes out; on their side one
  paste adds it to their list. The profile is sealed to their key alone, so the
  chat server and the sender cannot read it.
- Reading a connection whose key was deleted says so instead of "Not Found", and
  one unreadable profile no longer fails the whole status call: the panel lists
  it as encrypted and the delete removes the leftover ciphertext. A keychain file
  that is gone while ciphertext remains is reported as `keyring_missing` rather than
  "never encrypted", which is what makes those two states distinguishable without an
  index — and a directory holding two `.enc` files is reported as damage instead of
  silently resolving to the newest one.
- Startup no longer reads the host catalog. It used to load every committed profile
  to prove they still parse, which made opening an instance cost one disk read per
  host — 143 s for 245 encrypted hosts — and let a single host whose key was not
  loaded, or whose file no longer parsed, refuse to start the whole process,
  including the panel that could repair it. Opening now costs one keychain file;
  each profile is read when it is used and reports its own state then.
- Listing hosts is no longer quadratic. Resolving one name rescanned every host
  directory, so painting a list of 245 hosts took over two minutes; it now reads
  that name's directory, with the whole-tree scan kept for the case it exists for
  (a name whose spelling differs in case). 245 hosts: 138 s → 0.6 s.
- A host card says whether it can be read, in three words on the right of its protocol
  row, and that caption is the door: an unloaded key, an inactive host and an active one
  are one slot, and a press moves the host to the other side of the state it is in.
  Activating a host no longer detours through the keychain panel, and a host that was
  reachable only from the batch selection — deactivate — has its own press. Single-host
  dialogs name the host instead of saying "the selected host", and the hint line above
  the passphrase field is gone (with the negative margin that made an empty one eat the
  block above it).
- The import-host button beside the sharing address is now the same glyph-only
  button as the copy button next to it; its word lives in the tooltip.
- Two dialog handlers that had been left dangling: opening the key-picker threw a
  `ReferenceError` (so the lock on a host card did nothing), and the passphrase
  dialog's Cancel button had no handler at all.
- A key's passphrase can be changed on its own, without changing the words: *Change
  passphrase* in the key's sheet asks for the old one and the new one, verifies the
  old against every host the key seals before writing anything, then re-seals each
  host with a fresh salt. The key keeps its id and its address. An empty new
  passphrase removes the second layer. Rotating the key is still the way to change
  the words.
- The detail sheet's verbs are icons: the words' show/copy/export and the address's
  copy are 15px glyphs with their word as a tooltip, and the receiving action is
  named *Import host ciphertext* and carries the glyph for what it does. The four
  paragraphs that explained restart behaviour and passphrase mechanics are gone —
  the sheet keeps one line of fact, how many hosts the key seals, because that is a
  property of THIS key rather than an explanation of the model.
- The key detail sheet holds its shape: the words fold to a blurred grid instead
  of disappearing (the dialog used to grow and shrink under the button), their
  verbs sit on the heading row, and a released key's address box says it has no
  address until it is loaded instead of showing an empty dashed box. Receiving a
  shared host moved onto the public-key heading, where the address it uses is.
- A key is **loaded** or **released**, not "inserted" or "removed": the words are
  unsealed into memory, and releasing them drops them again. The keychain's title
  line says how many are loaded, and the same word is used in `api.md`, in the
  server's error messages and in the design document.
- The keychain's tick and its four actions sit in the title bar beside the name they
  act on. The row they used to occupy was a header between the title and the list it
  names, and it was folded away by key count — which left an empty keychain, the
  state a fresh install opens in, with nothing to press at all. The panel is now a
  title bar, the list, and a filter row that appears once the list is long enough to
  need one.
- Importing keys takes a file as well as a paste: the dialog has a *Choose a backup
  file* button, and the file's text lands in the box so it can be read before it
  becomes keys. The warning banner above the host list that said some hosts' keys
  were not inserted is gone — each row already carries its own lock and tooltip, and
  the banner repeated them.
- The tick inside a checked box takes its colour from the theme canvas again: a
  dialog rule written for text fields was painting it in the body colour, so a light
  theme showed a dark tick and a dark theme a light one.

- **连接配置改为「两层阀门 + 助记词单根」**：钥匙有「插入 / 拔掉」，主机另有「激活 / 未激活」，两者是 AND。插上钥匙只解出该主机的数据密钥；激活密钥另由该主机自己的 salt 与钥匙口令派生，缺一层都解不开正文——插上钥匙不再等于名下所有主机都能读。
- **口令是钥匙级的**：一把钥匙一个口令，输入一次即可激活它名下选中的所有主机；口令不落盘，因此重启后带口令的钥匙需要重新输入一次。批量激活要么整批成功，要么一台都不变。
- **每把钥匙只有一条根：24 个助记词**。封装槽是「解出这 24 个词」的几种本机方式（系统凭据、挂载的 KEK 文件、`TERMCP_CONFIG_KEK`），不是几种并列秘密；用短语封装「由这些词派生的钥匙」没有意义，所以那条路径已删除。助记词可按需导出，也可在任何机器上重建这把钥匙。
- **没有上锁/解锁、没有默认钥匙，也没有索引**。每台主机就是 `ssh_configs/` 下的一个目录，「被封在哪把钥匙下」写在它自己 envelope 的公开头里，因此主机名单就是目录列表，插着任意一把钥匙都能列出来；无口令主机的激活状态也落在它自己目录里（`active`），一把钥匙不再成为其余所有主机列表与写入的单点。加密一台主机时必须指明用哪把钥匙。插入钥匙、激活主机、导出助记词只能由人发起，Agent 即使持有 token 也会被拒绝。
- **钥匙支持命名、轮换（可保留或重置口令）、一键备份全部已插入钥匙、按名字筛选**，删除被挡住时会列出挡路的主机名；已加密的主机可以直接在内存里校验后重封到另一把钥匙。
- **地址与用户名可以全局打码**，`?reveal=true` 打印原文；打码只改变显示，不改变存储、连通或校验。
- **连接可以以文本形式在两个人之间分享**：选一台主机、粘贴对方的公钥，把生成的一段文本发过去，对方粘贴即可加入自己的主机列表；内容只用对方的钥匙封装，聊天服务器和发送者都读不到。
- 读一台「钥匙已被删除」的主机不再报「未找到」；单个读不了的主机也不会再让整个状态接口失败：面板把它列为已加密，删除操作会清掉残留密文。
- **每把钥匙有自己的分享地址**。公钥由**那把钥匙**的主密钥派生，所以有三把钥匙就有三个地址；别人封给哪个地址，导入的主机就落在哪把钥匙下，不需要你再选一次。公钥在钥匙自己的视图里，主机分享对话框里不再显示「你的公钥」——那个值过去对每把钥匙都一样。
- **钥匙有了名字，也可以轮换**。名字明文保存在钥匙链里（所以在什么都没插入时也能分辨），不是秘密。轮换（钥匙详情左下角）用新词建一把同名钥匙、把主机逐台交过去、再删掉旧的；正文密文全程不动，任何一步崩溃都只是两把钥匙并存，每台主机仍恰好能被其中一把打开。
- **导入钥匙可以选文件**：除了粘贴，导入框多了「选择备份文件」，文件内容会先填进输入框，看清了再导入。**主机列表上方那条「有些主机的钥匙尚未插入」的提示去掉了**——每一行本来就带着自己的锁和说明，横幅只是把它们重复一遍。
- **启动不再读主机目录**：以前开机要把每台主机的密文读一遍证明还能解析——245 台加密主机要 143 秒——而且只要有一台钥匙没载入或文件坏了，整个进程就不启动，连能修它的那个面板一起拒之门外。现在开机只读一个钥匙链文件，每台主机在被用到时才读、并报告它自己的状态。
- **列主机不再是平方级**：解析一个名字会把所有主机目录扫一遍，于是列 245 台要两分多钟；现在只读这个名字自己的目录，全树扫描只留给它真正需要的场景（名字大小写不同）。245 台：138 秒 → 0.6 秒。
- **主机卡片的锁定状态改成右侧一行小字 + 钥匙图标**：以前是浏览器默认样式的按钮、居中两行，占满了卡片唯一的空位；现在是协议行右端的一句状态（「未激活」/「钥匙未载入」）。图标用钥匙而不是第二个锁（卡片右上角已经有一个锁）：钥匙已载入是钥匙本身，钥匙没载入是把钥匙划掉。点击仍会说明该怎么办，且不会同时把钥匙链弹出来。
- **导入主机密文只留图标**：与左边复制地址的按钮同款（`.cs-tool`、27×27、间距 6px），词义进 tooltip 与 aria-label。
- **两处悬空的弹框处理器**：打开钥匙选择框会抛 `ReferenceError`（主机卡片上的小锁因此什么都不做），口令弹框的「取消」则是没有绑定。新增守卫 `TestEveryHandlerNulledOnCloseIsBound`：关闭时置 null 的名字必须先声明、并且真的被绑定过（`node --check` 两者都看不见）。
- **可以只换口令、不换助记词**：钥匙详情里的「改口令」要求输入旧口令与新口令，先用旧口令验证它名下每一台主机（错了就一个字节都不写），再逐台用新 salt 重新封存；keyID 与分享地址不变。新口令留空 = 去掉第二层。换词仍然走「轮换」。
- **钥匙详情保持形状**：助记词「隐藏」是模糊，不是消失（此前会改变弹窗高度，按钮从指针底下移走），三个动词移到标题行；未载入的钥匙公钥框会说明「载入之后它才有分享地址」，不再只是一个空虚线框。「接收分享的主机」移到公钥标题行，与它用到的地址在一起。
- **钥匙改叫「载入 / 释放」**（不再用「插入 / 拔掉」）：载入是把 24 词解到内存，释放是从内存丢掉，钥匙本身与任何文件都不动。钥匙链标题行会显示已载入的把数，`api.md`、服务端错误信息与设计文档统一用同一套词。
- **标题栏就是控制行**：反选勾选框与四个钥匙操作都在标题右边。它们原来待的那一行会按钥匙数量收起，于是空钥匙链——新装第一次打开就是这个状态——没有任何可点的东西。现在面板只有标题栏、列表，以及列表足够长时才出现的筛选框。**勾选的颜色也回到主题画布色**：对话框里给文本框写的规则曾把勾画成正文颜色，于是浅色主题是深色勾、深色主题是浅色勾；四个主题实测勾色现在等于各自的 `--bg-canvas`。
### Added

- `help open` now answers with its summary instead of the whole page (#324): every
  declared flag has one line, `--all` still returns the page, and the published example
  is fixed — it named a channel (`open a1f3:1 …`) where the verb acts on a session, so
  copying it failed to parse.
- Exported the daemon lifecycle as reusable packages (#309): `pkg/detach` (`Detach`,
  `ProcessAlive`, `Terminate`, `Kill` — Unix `Setsid`/signals and Windows
  `DETACHED_PROCESS`/`OpenProcess`, zero business dependencies) and `pkg/daemon`
  (`Manager` with `Config{Name, DataDir, BuildArgs, BuildEnv, Probe, Stop}` for pidfile
  services, plus `Spawn`, `IdleWatcher`, `PortReachable`, `IsServing`, `HTTPProbe`, and
  `HTTPStop` for HTTP graceful shutdown on Windows). `internal/daemon` now delegates to
  both instead of carrying a second copy.
- A write can now prove itself and a file can be identified by content (#357 §1.4):
  `write … --verify` reads the bytes back and compares their SHA256 to the one it just
  computed (over the written range, so an `--offset` write verifies its own block),
  `--recursive --verify` checks every file, and `get <session> file <path> --op sha256
  [--offset N] [--length N]` hashes on the host without pulling the file into memory.
  A mismatch is a failure with both digests named, not a 200: the bytes are already
  there, so the reply says the contents are unknown rather than absent. The hash op
  needs `file.read` as well as the filesystem capability — a digest is content.
- Cross-file `grep`/`find` on `read … file` (#357 §1.1): `--grep RE` now filters a
  FILE (it parsed and was silently dropped — the whole file came back) and searches a
  DIRECTORY, answering `path:line:text` with `--glob`/`--context`/`--grep-limit` and a
  closing line that names what it walked; `--name GLOB` answers the other question
  (`find`: paths only). Matching happens in this process over the SFTP bytes, so a POSIX
  host and a Windows one answer identically and a host with `rg` behaves like one
  without. Every file the walk opens passes the same admission a single read passes
  (the #358 class), links inside the tree are not followed, and files skipped as too
  large, binary or refused are named rather than silently missing.
- `run`: one shell line, no DSL (#319). `{"run": "df -h", "session": "6a29"}` opens a
  one-shot pipe and answers with `exit_code` + stdout; `{"run": "cd /srv", "shell":
  "6a29:1"}` types into an existing interactive shell and keeps its state. The line is
  handed over verbatim — `;`, `|`, `&&`, quotes and `$()` belong to the shell — so the
  DSL's ambiguity classes cannot arise. `session`/`shell` are alternatives and `cmd`+`run`
  together is refused. The three arguments cost nothing extra: the schema's prose was
  tightened to stay inside the 2500 B budget (2476 B).

- `get ext` reports reconciliation fields beside the status word: `liveness` (a probe
  taken at reply time — `alive` read from the channel's own transport, `checked_at`,
  `session_status`, `exit_code` once it exits, and `pid_unknown` naming why no pid is
  claimed: the process runs on the target host and SSH carries none), `restarts` (how
  many times it came back up after going down, counted on the transition, not on every
  bring-up) and `last_active_at`. A status string is the reconciler's belief; these are
  measurements, and a closed channel now says it closed rather than reading as one that
  never had a process.
- Drive-prefixed Windows paths written with backslashes (`C:\tc\a.txt`,
  `/C:\tc\a.txt`) are rewritten to the POSIX wire form (`/C:/tc/a.txt`) before
  whitelist checks and file operations across `term`, file tools, `read … | write …`
  pipelines and Web UI remote routes, with `path_adapted` / `Path-Adapted` recording the
  adaptation. Unprefixed relative paths and `./C:\x` stay untouched so POSIX filenames
  containing backslashes remain reachable; `help read` / `help write` include `/C:/...`
  examples.
- An extension channel declared with a stdio MCP server now works as a peer in `call`
  and `get`: `get <channel> tools [<name>]` prints the live tool table or one schema,
  and `call <channel> <tool> [<json-args>]` performs the `initialize` /
  `notifications/initialized` handshake once per channel, invokes `tools/call`, and
  returns the tool's text (`--json` keeps the frame, `--send` writes without waiting).
  Plain `open` pipe channels still accept raw JSON-RPC frames only.
- A template can hold several channels: `[[channel]]` names each process or endpoint,
  with its own `kind` (http, stdio, pty), `name` and `target`, so one card can run an
  MCP endpoint here and a worker there — two connections, one lifecycle, one retry
  ladder, one place to edit when a host moves. A channel is opened once per session
  rather than once per caller, `open ext <name> --channel <ch>` names which one, `get
  ext` reports every channel with its handle, and `/ext/{name}/stream` talks to the
  http one. The old single-channel spelling (`command`/`url`/`mode`) keeps its meaning
  exactly; a file that uses both is refused rather than merged.
- `ext create --template @file` now reads the file. The help text has always shown
  that spelling, and it used to reach the TOML parser as the literal `@file`.
- A template's tunnel can be built on another host's connection: `[[forward]]` takes
  `via = "<ssh_config>"`, so ONE extension can mount an outbound MCP endpoint and open
  an inbound listener on a machine it does not run on (a VPS dialling back, a NAT
  traversal). The extension still has one target, so its handle and `open ext` are
  unchanged — a via host is a connection opened for the tunnel alone, sharing one SSH
  link per host. A tunnel that fails there is reported in `failures[]` with its `via`
  host and retried on its own: the endpoint keeps answering, and the status stays
  `available` because only the tunnel is down.
- `read <session> file <directory>` lists a bounded, structured directory table
  (type, path/name, size, mtime, mode) instead of failing with `is a directory`.
  `--depth` (1–5) and `--limit` (200–2000) bound the walk; withheld entries and
  unreadable entries are counted and named, and symbolic links are shown but never
  followed.
- `write <session> file <directory> --recursive` accepts a JSON object of
  path→content and writes the tree in one call, with `--dry-run`, one result line per
  file, and 100-file / 1 MiB caps. Absolute and parent-escaping keys are refused
  before anything is written. Without `--recursive`, a directory target is refused
  with both working spellings: one statement per file, or this batch form.
- `close` takes several targets: `close a1f3:1,b2c4:1`, `close a1f3 --index 1,2,3`,
  `close a1f3 --all`. One reply slot per target, in the order written, each carrying
  a `Batch:` header naming the address it answers; a target that fails does not stop
  or undo the ones beside it. `--all` on a channel handle is refused and names
  `close <session>` instead of closing the session behind the caller's back.
- `rm` takes several sessions (`rm a1f3,b2c4`) and clears the archive in one call
  (`rm --dead`, preview with `--dry-run`). Running sessions are refused per entry and
  never swept: `--dead` names its targets by state, so `--force` does not apply to it.

- An extension's own notifications now reach an attached client: `/ext/{name}/stream`
  keeps a reader on the channel per extension, so a frame the peer sends on its own
  (`notifications/<own name>/<event>` — a spec-legal custom method) is delivered to
  every open `GET` stream within the second, with no request in flight. That is what
  makes a custom agent driven by a self-written MCP server possible without teaching
  it termcp's directive language, and it is not `resources/subscribe`: the subscriber
  consumes the peer's own methods, so all this had to do was not swallow them. The
  reader also renews the extension's idle clock, so a subscriber keeps a lazily-started
  peer alive between events.

  peer alive between events. The version the endpoint reports is the peer's own
  (`Mcp-Protocol-Version` from its `initialize` answer), not this build's constant, and
  the answer window is five minutes: it is the backstop for a peer that never answers,
  not a tool timeout, so a `tools/call` that takes a minute still returns its result.
- A session can be named by its full id, by the `--name` it was connected with, or by
  any prefix of the id that only one session matches: `run web:1`, `ls web`, `get
  70ab`. A prefix shorter than four characters, or one that matches two sessions, is
  refused with the candidates named rather than resolving to whichever is closer.
  `ls` prints the shortest form that works, so the address in the reply is the one to
  paste back.
- The `term` tool takes `encoding`, the charset this call's reads assume (the same
  flag `read --encoding` sets per statement). Without it a terminal that speaks GBK or
  UTF-16 refuses the whole reply, because a byte that is not UTF-8 cannot be laid out
  as text — the one thing a caller could not work around from outside.
- Every verb's refusal now ends with one copyable example (`run h:1 $1`, `rm a1f3
  --dry-run`, …). A caller that misspelled a flag used to be told "unknown flag" and
  left to reconstruct the right line from a table; the example is the line, spelled
  for the verb that refused.
- A shell that reports its own completion is now heard on a plain `run`: when the
  remote shell emits OSC 133 (`\x1b]133;D;<status>`) — Starship, oh-my-posh, fish
  4.x, VS Code — the reply carries `Completion: exit` and `Exit-Code` without the
  caller asking with `--until exit`. The marker is read from the window's raw bytes
  only when the command actually printed something, so a still-running command is
  not credited with a neighbour's status; with no marker the reply says nothing, the
  same as before.
- `write <session> file --old-text … --new-text …` reports which line it changed:
  besides `bytes_written` the reply carries `line` and a one-line `diff` (`L2: -
  timeout = 5 | + timeout = 30`). Checking an edit no longer means reading the file
  back — the exact-replace primitive exists to avoid paying for the whole file.

### Fixed

- A resident extension whose process exits can be started again (#322): the exited
  channel kept its fixed label for output draining, so `open ext <name>` failed with
  "label already in use" and the resident was unrecoverable. Recovery archives the exited
  channel (transcript still readable by id) and a retry now probes instead of detaching —
  detaching killed the healthy process it was about to find.
- The `Channel` header now carries an address `read` accepts (#303): `run use:<host>` and
  the one-shot shortcut answered with the shell's internal id, so following the header
  read the session's first channel and returned nothing while the process it started kept
  running. A closed pipe also reports its exit code and points at `--stream e` for stderr.
- A Windows-path spelling failure now puts the working spelling on its FIRST line
  (#357 §1.5): the advice used to be appended after the server's error text, so a caller
  skimming the top of a log concluded the file name was bad. It is still only offered on
  a generic failure — a 404 or 403 is a verdict about a path the server could resolve.
- Background archive restore (#353): `core.New` no longer blocks port binding by
  loading every archived session manifest before `Listen`. `Start` launches the walk
  in the background — reading one session directory at a time instead of holding
  `store.mu.RLock` across the whole archive — and cancels cleanly on `Close`, while
  re-running `SweepRestored` when it finishes. While the walk is running, `ls` reports
  `Restoring: done/total` (and says so instead of a bare "(nothing is running)") and
  `GET /api/daemon` carries `restoring: true` and `restore_progress`.

- A reply no longer claims bytes it did not deliver (#269 #1): an empty window answered
  `200` with `Content-Range: bytes A-B/N` naming the pty's stripped echo, so a caller
  paging by that header skipped the window it was told it had seen. It is now `204` with
  `Content-Range: bytes */N` and `Input-At`, and the output that arrives later is still
  readable. A folded window (`Folded`) keeps its 206 and its range: it names the span it
  withheld and the flag that fetches it. A `--stream` filter that selected nothing stays
  `bytes */0` with `Omitted` — its own stream total is the only true range.
- Fixed a whitelist and review-gate bypass on `read … | write …` pipelines (#358):
  both ends now go through capability/path admission (`file_read` or `shell_output` on
  the source, `file_write` on the destination) before the copy starts. A copy into a
  review-gated session holds the operation as `copy <src> to <dst>` and runs the copy
  when approved.
- `/ext/{name}/stream` is served by the same streamable-HTTP transport as the
  instance's own `/stream`, instead of a second, hand-rolled copy of it. Three things
  the copy got wrong are gone with it: a request answered `202` (the spec forbids it,
  and the client then waits on a stream the copy refused to serve), `GET` answered
  `405` (that is exactly where the client waits), and no `Mcp-Session-Id` (so a later
  `GET` could not name itself). `GET` without a session is now a `400` naming the
  header, `DELETE` ends the session, a JSON-RPC batch is refused by name, and a frame
  and the `Enter` that ends it are written under the channel's line lock — two
  concurrent POSTs used to interleave into one unparseable line. Two clients on one
  extension are independent even when both say `id:1`: each request leaves with a
  termcp-minted id and comes back with the caller's id put back, and the frame's own
  bytes are otherwise untouched. `initialize` is forwarded once and replayed from the
  cache for later sessions (the peer's identity is the same for all of them), and
  `notifications/initialized` is delivered once. A request the peer starts is answered
  with an error rather than dropped, so a stdio server cannot deadlock waiting for a
  response this endpoint will never send.

- An MCP client that cancels a call now stops it. `notifications/cancelled` was read
  and discarded, so a cancelled 60-second read ran to completion with nobody
  listening; the reply also now says it was cancelled instead of reading like an
  ordinary empty window. Keyed by (session, request id), so one client cannot cancel
  another's call.
- A client that leaves without sending DELETE no longer keeps a session for the life
  of the process: the streamable transport records activity and reclaims a session
  after two keepalive intervals, exempting any session with an open GET stream.
- `MCP-Protocol-Version` is validated on POST: an unsupported version is a 400 that
  names the one this instance speaks, instead of two sides interpreting the same
  frames differently.
- The frame window for `call` / `read --frame` defaults to the transport's own 8 MiB
  limit instead of a 1 MiB floor. A larger `.call` frame used to answer 413 forever
  (MCP has no chunking to retry with); above the limit the 413 now names the ceiling
  and the flag that raises it.
- `tools/call` carrying `_meta.progressToken` is answered as an event stream:
  `notifications/progress` frames while the tool works, the ordinary result last.
  `completion/complete` completes directive names from the vocabulary this build owns
  (`cl` → `close`; an unknown prefix is an empty list, never an error), and the
  capability is advertised only when the handler is registered. `term` also carries a
  `title`, and the protocol layer can pass an `outputSchema` through for a tool whose
  structured projection has one fixed shape (`term` does not: its projection is a
  single slot or a `{"slots": [...]}` batch).
- `call <peer>` can carry a frame that the command line cannot spell: `--file <path>`
  and `@<path>` read the bytes on the host running termcp (8 MiB, JSON checked, the
  path named in every refusal), so a large frame or one full of quotes never passes
  through a quoting layer. `--file -` is refused with the reason: under a stdio
  transport fd 0 carries the protocol itself.
- A single-quoted frame can now hold an apostrophe: the POSIX splice `'\''` is
  reassembled into one `'` for a verbatim payload, which is how a shell user writes it.
  A `\'` inside single quotes — the spelling that used to produce invalid JSON three
  layers down — is refused WITH the three spellings that work.
- An extension's `--targets` / `[[targets]]` entry refuses keys nothing reads
  (`command`, `args`, `mode`, `resident`, `allow`, …) instead of dropping them on
  save: the stored template used to differ from the one the author wrote, and the
  experiment run afterwards tested a shape nobody asked for. The message names the
  keys an entry does take and where the extension-level ones belong; a wrong value
  type is reported separately, so "spelled differently" and "not supported" never
  read alike.
- `get <session> mcp tools` — the form the instructions, `help get`/`help call`/
  `help mcp` and `docs/agents/hints.md` all taught — answers 400, because the peer
  address parser accepted `protocol` and rejected every other word before the branch
  that implements `tools` could run. `tools` is now accepted in both positions
  (`mcp tools` and `mcp:1 tools`), and the docs spell the address the way it is
  printed: `mcp:<n>`, copied from `ls ext`.
- `get <session> mcp:<n>` (the address without `tools`) dereferenced the browser
  state a non-browser peer does not have. It now describes the peer and names the
  next call.
- `get <session> mcp:<n> <unknown word>` answered 200 with the generic description;
  it is a 400 that lists the words the peer does answer.
- `ls ext` prints a copyable next call under every row that carries a live address,
  and one at the end of the list. The address column answers "what is installed";
  nothing answered "what do I type".
- `|` is documented and refused as what it is: `read … | write …`, the only pairing
  this language has. A shell pipeline written in `cmd` (`grep x | head`) now gets the
  pipe rule and where a shell line belongs, instead of "unknown directive: grep" and
  a verb table. `Op.PipeEnd` declares the pair, so a vocabulary without one (an
  embedder like zero-memcp) says it has no `|` operator rather than teaching a
  construct it does not implement.
- `term` accepts `command` as an alias for `cmd`; both present and different is a
  400 naming both rather than a silent choice.
- `--until exit` could never see the completion report it waits for: the scan asked
  the output path for `raw`, a spelling the shared contract does not have, so it was
  accepted and ignored and the reply came back with the ANSI bytes stripped — the
  marker is an ANSI sequence. It now asks for `strip_ansi: false`, and a shell with
  integration enabled answers with `Completion: exit` and its status.
- A `403` names who can lift it and where: the capability that refused, the extension
  holding it, and the three edits that would allow the call (`get ext`, `edit ext`, or
  the Web UI). The old message named the restriction without saying it belonged to an
  extension, which sends a reader looking for a setting in the session.
- A `secrets` value is no longer echoed in the reply: `Path:` (and any refusal that
  quotes the statement) prints the reference `$NAME` instead of the value it expanded
  to. The command still runs with the real bytes and a written file still holds them —
  what changed is the record, which is where the credential used to end up.
  `vars` is echoed verbatim as before: it is part of the call's record.

### 修复

- **本地端口转发（-L）的监听地址不再被静默忽略**：Web UI 弹窗此前对所有方向都统一提交 `local_host`，而服务端 `-L` 实际只消费 `bind_host`，导致用户在界面填入任意非回环监听地址后，服务端均静默回落到 `127.0.0.1`；现弹窗根据方向自适应提交 `bind_host`（本地）与 `local_host`（远端），输入框标签按方向明确标示「本机」或「目标机」。
- **`open <session> forward` 与 REST 接口明确拒绝方向不匹配的监听地址参数**：`--local-host` 仅用于 `-R`（远端目标机监听），`--bind-host` 用于 `-L`（本机监听）；传错参数不再被静默丢弃，而是返回 400 与可照抄的示例；同时 `-D`（动态 SOCKS5）拒绝传入固定的 `remote_host` / `remote_port`。
- **`-R`（远端端口转发）支持 OpenSSH 通配符 `*` 绑定所有接口**：此前传 `*` 会被原样透传给底层 sshd 报 `tcpip-forward request denied by peer`，现与 `-L` 保持一致，通过 `ResolveBindHost` 规范化为 `0.0.0.0`；同样地，`-R` 与 `[[expose]]` 留空监听地址现在就是对端回环，而不是 Go 把 `:port` 读成的所有接口。
- **`-D` 拒绝非回环监听时返回 400 而不是 500**：无认证的 SOCKS5 代理只绑回环这条规则没变，但那个地址是调用方写的，回 500（`operation_failed`）会把 agent 送去翻日志，而不是去看自己传的 flag。

## v0.2.10-rc.1 — 2026-11-13

### 新功能

- **`read --screen`：读「屏幕现在是什么」，而不是字节流（#312 / #314）**：把 channel 的日志按终端宽度重放成行，返回显示出来的行，并给出 `Cursor`、`Alt-Screen`、`Cols`/`Rows`、`Screen-Top`/`Screen-Rows`。全屏程序（vim/htop/less）有独立的字符网格：`?1049` 进出、光标寻址、`EL`/`ED` 擦除、底部滚屏与 `DECSTBM` 滚动区域都算，所以 TUI 的画面能读。CJK 宽字符占两列，与主屏同一套规则；`--top N --rows M` 按模型行号翻页，能读回已滚出视口的输出；`Cursor-Visible`（`?25`）与 `Paste-Mode`（`?2004`）报告程序状态。模型与 WebUI 时间线共用一份（`internal/termview`，对 xterm.js 逐字节差分校验）。
- **`run` / `read` 的 `--until <RE|exit|prompt>`：等到观察到证据，而不是等到窗口用完（#313）**：接受任意 Go 正则，并有两个预设——`exit` 识别现代 shell 的 OSC 133 标记（`\x1b]133;D;<code>`）并给出 `Exit-Code`，`prompt` 匹配常见主题的提示符末尾（`$ # > % ❯ ➜ λ`、powerline 分隔符、box drawing，允许尾随颜色复位）。`read --until` 因此成为此前缺失的等待原语。
- **扩展可以把本实例的 HTTP 面经 `ssh -R` 发布出去（#321）**：`[[expose]]` 声明 `transport`/`remote_host`/`remote_port`/`paths`，隧道建立后对端可访问本实例的路由；`paths` 是精确匹配的白名单，未命中的路径回 404（403 等于确认路由存在）。发布出去的是已带鉴权中间件的那一个 handler，不是裸 mux。
- **会话报告对端是什么系统（#318）**：`api.Session.OS`/`OSSource`，由 `uname -s` 失败后回退 `ver` 探测，`ls` 里显示 `os: windows (local)`；未探测到就写 `unknown`，不猜。
- **会话与通道可以按名字寻址**：`connect --name`/`open --name` 建的名字能直接作为 target 使用，重名则明确拒绝而不是随便挑一个；session 元数据同时记录探测到的 shell 家族。

### 破坏性变更

- **`run` 的 `Completion` 头只在有证据时出现（#313）**：删除静默结束时返回的 `Completion: quiet`——安静只说明没有新字节，不说明命令结束，而调用方照它行动会把下一条命令打进仍占用终端的前台程序。现在它只有 `matched`（`--until` 命中）与 `exit`（远端 shell 上报）两个值；**没有这个头即表示完成状态未知**。（`read` 侧的 `Completion: quiet` 不在此列：它说的是「这次读停止监听了」，主语是读不是命令。）
- **pty 上的复合命令行需要完成证据（#311）**：含 `;`、`&&`、`||`、管道、重定向或换行的行，在两种**明确观测**下被拒绝（`409 conflict`，一个字节都不写入）：`Alt-Screen: yes`（全屏程序占着终端）与 `Still-Running`（上一条命令还在吐字）。其余未确认状态放行并附 `Warning`，说明此行没有完成证据。理由是「部分送达」对复合行不是变短，而是**换了一条命令**：`cd dir; rm -rf *` 丢了 `cd`，后半段会在别处静默执行。单命令永不拦截，`--force` 覆盖一切，`--until` 拿到证据后自然放行。

### 修复

- **`--until` 不再匹配调用方自己敲的那一行**：回显的渲染方式每个平台都不一样——Linux pty 画一次，Windows ConPTY 由驱动画一次、PSReadLine 再重绘一次，两次可能落在同一行，重绘甚至可能晚于命令真实输出。现在每个轮询周期都剥除窗口里所有属于「我们刚输入的那一行」的行，只对残差做匹配；因此 `--until` 不会再在命令还没跑之前就报 `matched`。
- **`read --screen` 的行不再重复、也不再叠影**：一个行 span 里装着每一次涂抹（提示符重绘十次就是十段字节），原样返回等于把命令行和它的历史版本拼在一起；现在按该行自己的 `CR`、`BS`、`EL`、`ED` 重建出「最后一次涂抹后活下来的字符」。换行长行与其续行共享 span 时，每个字节也只输出一次（此前页高 ≥20 就会把会话读两遍）。
- **`read` 空窗口随流静默提前返回 `204`，并把「排队」与「在跑」说清楚（#307 / #308）**：不再把 `--timeout` 死等满（那会撞上宿主客户端的 watchdog）；同时只有真的观测到字节在推进时才标记 `Still-Running`，零输出时给 `Hint` 说明命令可能排在占住终端的程序后面，并给出 `key <ch> ctrl+c` 这条出路。pty 的回显不再被当成命令输出。
- **`write --mode raw` 原样落盘，所有写入回显 SHA256（#302）**：`write --data` 过去默认按文本解码（`\n` 展开、`\\` 折叠），Dockerfile 或 C 源码里的反斜杠会被静默改写且肉眼无法比对。现在有原始模式（不解码、不嗅探 `hex:` 前缀），落盘后一律回显真实字节的 `sha256`，文本模式若展开过转义则标注 `decoded:` 摘要。
- **被拒绝的调用带一条可以照抄的行（#317）**：4xx 现在附 `Example` 头，给出这个动词在这一种拒绝下能用的正确写法；错误发生在副作用之前。
- **`dry_run` 与真实调用给同一个判决（#316 的旁证）**：键名是枚举，`dry_run` 也校验它，并且同样脱敏——一个在 dry-run 里绿、在真实调用里被拒的 `Verdict: valid-syntax` 是把通关文牒发给了一次注定失败的调用。
- **扩展现存 alias 不再丢，`Server` 上没有 alias 表时不再 panic**：保存的 alias 跨进程存活，扩展可以自带一份；空表返回「没有这个 alias」而不是解引用空指针。
- **`--size` / `--cols` / `--rows` 真的生效**：`connect`/`open` 接受它们却从未读取，只有 `--size` 起作用；`--rows` 现在还会夹到屏幕末尾，不再越界返回空页。
- **WebUI 的两处「看不出有没有反应」**：连接对话框的 Test 结论挪到按钮同一行并滚进视野（此前落在 `max-height:90vh` 弹窗的视野之外，1280×720 下 16px 里 15px 看不见），会话已经关掉窗口时对应的 tab 不再一直闪。

## v0.2.9 — 2026-11-08

### 新功能

- **`termcp/term` 与 `termcp/term/server` 可被外部 Go 程序直接引用**：写一个 `Handler`、声明自己的词表，就能得到一个 TERM/1 服务器——解析、`&&`/`||` 短路、`208`、slot 对齐、信封、空调用向导全部由协议层提供。`go list -deps ./term` 里没有任何 `internal/` 路径。
- **`termcp/config` 从结构体标签生成命令行与环境变量**：`config.Bind` 注册 flag，`config.ApplyEnv` 按"用户是否显式传入"填 env（`flag.Visit` 判定，`--port 0` 与 `--auth-token ""` 不再被环境变量覆盖）。顺带补上一直没有入口的 `--themes-dir` / `$TERMCP_THEMES_DIR` 与 `$TERMCP_MCP_MANAGE_SSH_CONFIGS`。
- **`termcp/core` 可作为库嵌入**：`core.New` 装配，`Start` 拉起全部服务面（含 MCP 文档提示），`Listen` 才绑定端口并阻塞。不绑定端口＝不调用 `Listen`，不再是一个布尔开关。

### 修复

- **跨节点文件管道对 `internal`/`use:<host>` 目标崩溃，且复制被 `bytes_limit` 静默截断**（#290）：管道复制原先假定 session 是普通 SSH，直接取 `sftpClient`，在借用/征用目标上为 nil 导致 panic；同时复制源直接复用了工具级 `bytes_limit`（默认 8KB）去限制复制长度，导致大文件被无提示切短。现已统一通过请求作用域租约读写 SFTP，复制长度严格遵循 `--bytes`/`--offset`；同时彻底消除了 `use:<host>` 在下层的平行实现与重复渲染，超时与错误码与普通 session 完全一致。
- **SFTP 文本读取将 Windows 常见的 UTF-16 误报为二进制拒读**（#291）：PowerShell 重定向默认生成带 BOM 的 UTF-16LE，因 ASCII 高位为 0x00 触发 NUL 检查报 `ErrBinaryFile`。现复用 BOM 表自动识别 UTF-16 并在读取时剥离 BOM，在无法识别的纯二进制错误提示中明确指引 `--encoding utf-16`。
- **`edit ext` 改掉 `url`/`headers` 之后，挂载的 peer 还是旧的**（#282）：peer 表按「会话 + 扩展名」索引，而 `edit ext` 重建的是实例、会话 id 不变，于是下一次 `open ext` 取回了用旧 header 拨号的 mount。而 `jrpc.Channel` 在拨号时就把 header 快照进了连接，活着的 channel 在原理上也看不到新值——凭据改了等于没改，修正模板指纹（`extensions.Fingerprint`，与 reconciler 判断「这是不是另一个模板」共用同一份定义），指纹不同就释放旧 mount 再拨。`edit ext` 的回复因此也不再自相矛盾：它说旧实例被换掉了，递回的就真是新地址（`mcp:2`），而不是刚被它宣判死亡的那个。
- **Windows 上每条本地 pipe 会话都弹出一个控制台窗口**（#278）：守护进程以 `DETACHED_PROCESS` 启动，没有控制台可继承，内核于是为每个 console 子进程新分配一个控制台；Windows 11 默认终端是 Windows Terminal，新控制台被转交成可见窗口，标题是子进程路径。pipe 分支现在用 `CREATE_NO_WINDOW`（只关控制台窗口，不影响 `--argv notepad` 这类 GUI 子进程的窗口）；PTY 分支不变，ConPTY 本来就没有真控制台窗口。
- **不监听端口的实例拿不到 MCP 文档提示**：`mcp.Start`（解析 baseURL、注册 `learn-api`）曾被放在绑定端口的分支里，所以"无端口、无 UI、进程内驱动"这种形态恰恰缺文档。
- **`Close` 从不关闭 HTTP server**：二进制靠进程退出掩盖了它，嵌入方 `Close` 之后端口仍被占用、无法重绑。
- **从未 `Listen` 的实例 `Close` 不释放任何资源**：reconciler 继续探测、store 不关闭。
- **每次关停白等 5 秒**：`SSEServer.Shutdown` 收集完会话就丢弃，然后无条件阻塞到 context 超时。改为关闭各会话的流并等待会话真正清空（有界）。正常关停从 5.0s 降到约 60ms，端口冲突启动失败从 6.5s 降到约 1.5s。
- **语法错误的 `Error-Code` 在不同入口不一致**：termcp 自己的 REST/MCP 面返回 `invalid_argument`，而基于 `termcp/term` 自建入口的项目会拿到 `syntax_error`——一个在项目与文档里都不再出现的名字。同一个协议里同一个情形有两个名字，调用方必须知道自己在跟哪个服务器说话。现在统一为 `invalid_argument`，并由 `term.SyntaxReply` 提供，两面对照有测试钉住。
- **`502`/`504` 的 reason phrase 缺失**：这两个码会被返回，但渲染表里没有，于是状态行印出 `TERM/1 502 Status`。

### 文档

- **帮助页面与提示词易读性修复**（#286, #287, #288, #289）：挂载并激活孤立的 54 行 `forwardDetail` 页面，使 `help forward` 可见；为 `key` 添加说明页并列齐 17 个可用键名；更正 `help jrpc` 示例中已废弃的语法；MCP Instructions 预算内压缩至 1707 B 并突出 CDP 浏览器驱动与 `ext` 扩展能力入口。
- 逐条机械核对全部文档的 flag、仓库路径、HTTP 路由、`TERMCP_*` 环境变量与状态码；修正 `208 Not Run`→`Already Reported`、`500 Internal Error`→`Internal Server Error`、`internal/locator`→`term/locator`、审批 scope 少列 4 个、`--headless`/`--themes-dir` 缺失、README 重复行，以及 `AGENTS.md` 里仍在教 `shell_input`/`shell_key`/`shell_output` 的整节（这些自单工具化起就不是 MCP 工具了）。
- 删除两份与仓库无关的文档：`docs/agents/domain.md`（指引的 `CONTEXT.md`/`docs/adr/` 在本仓库不存在）、`docs/webui-i18n-prompt.md`（已完成任务的交付提示词）。

## v0.2.9-rc.2 — 2026-11-06

### 新增

- **URL 扩展是一个真正的 MCP 对端，不再是一条哑管道**。`create ext --url` 以前把远端 MCP 服务器包成一条终端通道：要 `open`、要自己拼帧、要认 `TERM/1` 信封，等于让调用方重写一遍 MCP 客户端。现在它挂载成一个 peer，`ls ext` 第 4 列直接印出 peer 地址（`<session> mcp:1`），不必先 `open` 就能 `get <peer> tools`、`call <peer> <tool> {args}`；回复是工具的原始文本，没有信封、没有帧、没有 id 要管。`open ext` 的答复也从整份模板改成摘要（`--all` 仍给全文）。删除或关闭扩展时 peer 立刻 404。

- **`term` 可以只要 JSON，不要文本（#231）**。回复有两种投影：渲染文本和它的 JSON 双胞胎。`structured_content` 加上后者，新增的 `content:false` 去掉前者，程序化调用方（机器人、CI）于是只为真正解析的那半付费。两者都拒绝是 400：一条要求「一个字节都别回」的命令是打错的请求，不是请求。REST 的 body 本来就是 JSON，所以那边 `content:false` 只去掉可选的 `X-Termcp-Text` 头。

- **会话和通道可以按名字寻址**。`<session>:<index>` 之外现在也能用名字，重名会明确拒绝而不是猜一个。`get <session>` 会印出检测到的 shell 家族（bash / zsh / fish / PowerShell…），不再要调用方自己从提示符里认。

- **`term` 多了两个省时间的开关**。`dry_run` 在派发之前停下，用来确认一条命令拼出来的形状对不对，而不真的执行它；`--later` 把关闭推迟到会话回收，配合可观察的借用会话，跨会话借用不再需要调用方自己记账。


### 改进

- **Web UI 终端升级到 xterm.js 6.0.0（原 5.5.0）**。上游把原生滚动条换成了 VS Code 风格的自定义滚动条（`.xterm-scrollable-element` 包裹 `.xterm-screen`），termcp 的终端层随之适配：滚动位置改从 buffer（`viewportY`/`baseY`）读取而非 DOM（`scrollTop` 在 6.0 恒为 0），滚动事件改用官方 `onScroll`，列宽计算按官方 fit 公式预留滑块宽度，滚动条颜色接入主题 token。顺带清了三笔旧账：删除从未被加载的 `addon-fit.js`（fit 由 `fitShellTerminal` 自己做）、删除 6.0 已不存在的 `_core.viewport.syncScrollArea` 调用（×5）、删除失效的 `::-webkit-scrollbar` 规则。vendor 目录只留上游发行文件与 LICENSE，校验和与升级说明写进 `docs/xterm.md`；新增根级 `SECURITY.md` 逐条说明五个环境变量的读取时机、是否落盘与失效模式，补齐依赖审计需要的答案。

- **底栏的分屏策略改成一个和主题、语言一致的菜单**。它原来是一个原生 `<select>`，按下时弹出的是操作系统自己画的那张列表——白底、系统控件边框，落在一整条终端配色的底栏里，是页面里唯一一个不像页面的控件。现在它用和顶栏语言菜单同一套面板与行样式（`.lang-menu` / `.lang-opt`），两个菜单不会再长成两个样子；只有触发器按底栏的键来塑形（26px、方角、面板底），带一个下拉箭头和当前选中的排列。这顺带做到了 `<select>` 做不到的事：关着的时候也能显示当前用的是哪种排列，而不必让标签宽到能放下最长的那一个。面板向上弹出——底栏是页面的最后一行，向下会开出屏幕。

### 修复

- **编排控件在窄屏下隐藏**。手机上终端本来就是全屏层（`.win-fullscreen`），把 390px 的视口切成两栏后每栏不到 180px，字都排不下——平铺开关、分屏策略选择、显隐眼睛三个键在那里做不了任何有用的事。此前它们确实显示：`terminal.css` 的粗指针规则会把 `.sessdock` 隐藏，但 `workspace.css` 在更晚加载的样式表里写了 `.sessdock { display: flex }`，隐藏从未生效。现在整组在窄屏断点下隐藏（会话标签条保留，那是手机上切会话的唯一入口），同时两端带头：`setLayoutMode` 在窄屏拒绝 tile，视口变窄时若处于平铺会自动退回悬浮——否则按钮消失的网格就成了无出口的死胡同。

- **正在连接的标签页不再在连上时跳位置**。未连上的窗口没有会话 id，无法按 `created_at` 排序，此前被拼在标签栏**最左端**；一旦连上，它的条目获得创建时间，立刻落到排序后的**最右端**——实测在两个已有会话的页面上，连接中的标签索引为 0，连上的瞬间变成 2，就在读者盯着它的时候横跨整条栏。现在未连上的窗口追加在**末尾**：连接中的标签就在它将要成为的那个会话的位置上，连上时什么也不动。（排序自己的注释一直写着“它是最新的那一个”，只是 `concat` 的拼接方向与它相反。）

- **修复窗口编排的四个缺陷**。① 窄屏下带全屏类的窗口被平铺时未卸下 `win-fullscreen`，其全屏样式与网格布局打架：窗格无法缩进单元格、z-index 压过邻居，且被误计入全屏窗口导致平铺状态下顶栏被隐藏——现在进入网格前保存窄屏矩形并卸下该类，解除平铺时恢复几何并重估视口模式；② 零窗口时点击平铺按钮，空的 `pane-workspace` 遮罩会盖住整页拦截一切点击，且不会触发任何变更事件来自救——现在直接拒绝空平铺；③ 解除平铺时未清除 `_paneActiveWin`，留下指向已回到悬浮层的窗口的悬挂引用——现在在降级处即清；④ 平铺下非焦点窗格的输出被误判为“没人看”，标签页无休止闪烁（`pane-active` 标记的是键盘焦点而非肉眼可见，二者在平铺模式下是两回事）——现在平铺窗格只要占据屏幕像素即算“有人看”，仅最大化窗格覆盖的邻居例外。

- **底栏标签页不再在窗口重排时闪烁**。每次点击右下角平铺/悬浮切换或分屏策略，因关联观察者会在同步帧内连续触发六次 `refreshSessionTabbar`；此前该函数无条件对现有标签节点重新 `appendChild`，浏览器被迫对每个标签执行“先移除再插入”，即使终端没有任何新输出也会让整个标签条重绘闪烁。现在添加顺序差异比对守卫：只有当标签顺序或数量真实变化时才操作 DOM；对标签文本、提示、选中态与审批气泡一律先读后写，无实质改变的刷新彻底零 DOM 写入。

- **静态资源增加强 ETag 协商，减少刷新时重复传输（#264）**。嵌入式 UI 与脚本此前只带 `Cache-Control: no-cache` 且没有校验头，导致每次刷新都要重新拉取约 1.1 MB 资源。现在静态服务器根据文件内容计算 SHA-256 前 16 位十六进制作为强 ETag，通过内存缓存避免重复哈希；若请求头中的 `If-None-Match` 匹配，直接返回 `304 Not Modified`，不重复传输正文；外部 `--assets` 覆盖的文件独立计算 ETag，磁盘主题路径则继续保持 `no-store` 以便实时热重载。

- **语言切换现在会真正重绘会话窗口**。`applyI18n` 只重写带 `data-i18n*` 钩子的节点，而会话窗口里有一批文案是绘制时由 `t()` 写死的：标题栏的连接抽屉键、批量勾选键的 title 与 aria-label、DEAD 会话的“已结束”徽章、终端时间轴的可见名称，以及审阅面板里那一排由 `t()` 渲染出来的 Accept/Reject 行。它们此前停在窗口创建时的语言，切换语言后只有重建窗口才会更新。`reapplyWindowLanguage` 现在逐个补上这些重绘，打开的审阅队列会重新加载。

- **底部会话栏去掉空状态文案，右侧控件改由自身贴边**。那句 “No open windows”/“没有打开的窗口” 在窄屏占掉一整行，在宽屏又是一行无用的淡字。它此前是靠占据弹性空间把窗口控制键推到右边的，所以直接删掉会让控制键缩到批量键旁边。现在 `.sessdock-actions` 自带 `margin-left: auto`，无论中间是空的、滚动的还是不存在，控制键都在右边缘；文案节点仍保留在 DOM 里（空的 tablist 仍由它标记），但不再绘制。

- **连接者菜单移到底栏最右端，图标化并贴合内容**。它原来在顶栏，展开的面板是固定 340px 宽的一整块，很多时候只有一两行。现在它是底栏最右端的 26px 圆点键（不显示“连接者”文字，tooltip 与无障碍名保留），面板向上弹出（底栏贴着视口下沿，向下会出屏幕），宽度按内容撑开并带 150px 下限与 300px 上限。

- **归档列表的会话名恢复为纯标签**。它曾经是点击即重命名的按钮，于是整个归档的标识列变成一排隐藏触发器：想点行打开记录，点偏一点就弹出重命名框。重命名仍在名字被专门编辑的地方存在——运行中会话的窗口标题（带铅笔图标）与其 dock 标签的右键菜单。

- **扩展能同时带 MCP 与隧道，并且终于有人说了（#235）**。`forwards` 早已能和 `command`、`paths`、`--mode pty` 写进同一个模板，local/remote/dynamic 也能混在一张表里，但 `help ext create` 只给了半句，结果是想要「一台远端机器上的 MCP 服务 + 一个通往它背后 Web UI 的端口」的人认定得开两个互不知情的扩展。现在三件看不见的后果写进了 help 与 `docs/api.md`：声明 forward 会让扩展从按需变成常驻；数组的顺序就是身份（第 i 条按第 i 条追踪）；第 3 条失败不会回滚 1-2，也不会把会话带崩。`url` 仍是例外——中继跑在 termcp 本机，所以它要求 internal target。

- **禁令改成原理**。产品内的提示按 hints.md §2.4 重新核对：只有真实安全边界、协议约束或能力缺失才保留拒绝，其余「不要做 X」都补上机制与替代做法。pty 一段现在说清「终端里没有命令结束信号，所以读到的是采样，要退出码就用 pipe」；凭据一段不再只说「别写进 cmd」，而是写明 cmd/args/vars 会原样进服务器日志、secrets 只记名字、远端 shell 仍会回显；review 回复由「禁止轮询/重发」改成「决定由人在 Web UI 做出，状态只随其动作改变，重发只会多排一个请求」。MCP instructions 的人机审批与 review 两段也合并成一段审批通道描述，仍在 1800 B 预算内（1796 B）。

- **提示会教正确的做法，不只是说「不对」（#242）**。`--argv` 遇到 shell 语法时，报错不再只说「这是一条命令行」，而是给出能照抄的注入写法（`--argv sh -c $1` 加 args）。MCP instructions 补了两条选型事实：回复是类 HTTP 的信封（`TERM/1 <code>` + 状态头 + body），以及非交互任务该用 pipe（无回显、退出码可观察）、pty 只为 TUI 和交互提示存在（没有结束信号，读到的是采样）。

- **`bytes_limit` 是 `term` 的统一合同，不再因指令而异（#209）**。生成式回包原来只在调用方写了 `generatedSlot` 的地方才按窗口切：`help <node>`、`ls task`、`cdp protocol` 等裸 slot 返回了整段正文不管多小；现在一个统一的出口守卫对所有 2xx 内容做同样的裁剪并附同样的事实头（`Truncated`, `Content-Range`），而 202 回执、204/206 已有自述的 slot、4xx/5xx 诊断不被窗口切——它们被切了就不再是一个能照着做事的答复。同时还了三个债：删掉从未被消费的 `on_time_overflow`（公布、校验、写进结构体，没人读）；把 `mcp recv` 的 1 MiB 接收下限写进 `bytes_limit` 的说明；把 `bytes_limit: 0` 在“通道/生成式/帧”三条路上的真实含义分别写明，而不是一句「the channel only」。新测试从三个不调用任何 helper 的裸 slot 出发，把出口守卫拿掉就会变红。

- **SFTP 引擎按会话复用，不再每次文件操作重新握手（#244）**。文件操作原来每次 `sftp.NewClient` 一次、返回时关掉：SSH 开通道、请求 subsystem、SFTP INIT/VERSION，三个往返在发出第一个字节之前花掉。在 350ms RTT 的链路上量得引擎 526ms、894 字节上传 879ms——issue 报的 KB 级文件里，握手是墙钟时间的大头，且与传多少数据无关。现在一个会话一个引擎（`internal/sftpengine`），会话 DEAD 时随它回收；MCP 文件工具与 Web UI 文件面板共用同一个实例，所以一次预览和一次 `read … file` 不再各开一条 subsystem。借用主机的 transport 是请求级租约，仍然每次自开自关，否则下一个调用会拿到一条已释放的连接。交出去的是共享视图，`Close` 是空操作，所以十来个 handler 里现有的 `defer sftpCli.Close()` 不用改，也关不掉别人的引擎。**没修的部分**：写文件本身的五个请求（open/write/close/rename + 一次 stat）是一次原子写的价格；issue 怀疑的「按 chunk 一次往返」在 32 KiB 以下从未发生，894 字节一直就是一个 WRITE（已测）。大文件要算往返就得走上传 URL 或 scp，不是控制通道。

## v0.2.9-rc.1 — 2026-11-02

### 安全

- **收紧文件与变量边界**。移除会绕过 `--no-internal` 的 `write --local-path`；文件管道改为完整写入后原子替换，DSL 变量也会正确展开到管道右侧。

### 新增

- **扩展可打包、可按主机安装**。一个扩展模板可声明多台主机，也可用带类型的洞（`{{name}}`）留出安装值；本机值独立保存，升级模板或导出扩展都不会覆盖、带走这些值。面板支持按洞填写并预览拼装后的配置。
- **会话面板可拆分和合并**。拖动 shell 标签即可拆出或并回同一会话的窗口；窗口切换、关闭和归档状态按会话与通道分别处理。

### 改进

- **扩展按需启动**。未声明转发的扩展在首次使用时启动，空闲后回收；扩展状态会显示待填写项，卡片以主机和转发数量呈现概况。

### 修复

- **会话与协议操作更可靠**。限制关闭等待时间，避免卡住的 SSH 对端拖死其他请求；修正 MCP/JRPC 通知流、读取游标、流过滤和截断回执等边界行为。
- **归档清理与测试更稳**。归档按结束时间排序，Windows 删除遇到短暂文件占用时有界重试；CI 在三种操作系统上以 race、shuffle 和更宽松的超时运行测试。

## v0.2.8 — 2026-10-26

### 新增

- **扩展按需启动：`open ext <name>` 是要它，不是它自己起来（#183）**。以前每个 enabled 模板在启动时都会拨号、占一条通道、报一个状态，于是一个装了二十个模板的实例为没人要的能力拨二十个主机，还把失败的重试阶梯全部踩一遍。现在不声明 forward 的模板按需启动：在有人要之前不拨号、不建通道、不占连接。状态是 `idle`——「没在跑，因为没人要」，不是故障。每次 `open ext` 新开一条通道，从不把别人正在驱动的递过去（共用通道就是共用游标）；没人再碰的在 `idle_timeout`（默认 10m）之后关闭，`close ext` 当场交回。连接留着——重拨要几秒，而一条通道只是目标机上的一次 fork。声明了 forward 的模板不是按需的：监听器没有「谁来启动它」这件事。

  顺带把每五秒的巡检删了。它承诺了守不住的期限：「10 分钟空闲关闭」实际是 10 分到 10 分 5 秒之间，「1.5 秒后重试」是 1.5 到 6.5 秒。现在窗口和重试各归各自的定时器，退出/禁用/保存这类事件才让 reconciler 读一次 store，进程已死的通道由读它的那个人发现。少一个每五秒醒来的 goroutine，多的是每个期限都准。

### 改进

- **Dock 上的标签在有输出时闪一下，用哪种配色都看得见**。以前只在「窗口收到了帧」时才标记，于是 agent 开出来、而你没有给它开窗口的会话永远不闪——那恰恰是「没人在看」最响的一种情形。顺带把排序固定成按会话创建时间，因为按「有没有窗口」分组会让刚点过的标签跳到第一格，读者以为第一个不闪了。`prefers-reduced-motion` 的降级不再包含这次脉冲：它不是装饰动画，而是两种已有颜色之间的硬切，没有淡入、没有位移、没有尺寸变化。

- **matrix 主题换了一套说法**。铭牌、归档空态、inscription 都改成这个主题自己的词（武装、锡安、`[ LESS IS MORE ]`），不再是通用的「持久桥接 // 活动中」。回环节点在界面上原本写作 `nethub.internal`，现在是「本机」——那是这个仓库里唯一一处把 localhost 说成域名的地方。

### 修复

- **顶部栏的菜单一次只开一个**，切换会话时会收起。手机端扩展面板不再空白（`[hidden]` 对自带 `display` 的元素无效），归档栏的反选键移回它该在的位置，dock 的批处理行补上最小化/还原。

- **`--stream o|e` 的地址现在是它自己那条流的（#202）**。通道是一条交织的写入顺序，所以偏移会算上另一条流的字节：`--stream e` 的正文是 stderr，而 `Content-Range` / `Next-Offset` 是整条通道的，于是只写过 stdout 的通道回 `bytes */7`（七是别人的字节，和「stderr 已读完」分不出来），有 stderr 时按 `Next-Offset` 接着读会落进另一条流。现在 `--stream` 自成坐标系，`--offset`/`--cursor` 也按它解释；回包另给一组通道位置，因为游标走的是通道。

- **`call` 的回包按你要的窗口来，不再按一个神秘常量（#204）**。超过 4096 字节就换成回执，而 4096 写死在两处，于是 `call … bytes_limit: 32768` 拿到的还是 512 字节预览，且没有头部说明原因——在一个自己写着「a larger value is honoured」的工具上。现在阈值就是调用方的 `bytes_limit`，回执仍然存在，只是它的意思是「装不进你选的窗口」，并且会说出那个数字。

- **被截断的 toast 说自己被截断了（#204）**。2000 字符的上限本身合理——这是给人看的一闪而过的通知——但截断是静默的：调用方收到 `ok`，人看到一句话停在半截。现在尾部带一句还剩多少字。**`--grep` 同理**：一次搜索最多读 8 MiB transcript，这是保护，但部分扫描的命中数和全量扫描的读起来一样（40 MB 的通道报「3 个匹配」，调用方无从知道有 32 MB 没看过），现在这种情况带 `Scan-Window`。

- **过滤读取不再沉默（#203）**。`--stream o|e` 覆盖的区间按整条通道算（游标必须按区间前进，否则轮询会永远重读同一段），代价是那些字节走过去而不被显示，所以回包用 `Omitted:` 说明。但 live 游标分支里 `filterStream` 的返回值用 `:=` 接，在 if 块内新建了一个同名变量把外层遮住，于是不带 `--offset` 的过滤读取永远报 `stream_omitted_bytes: 0`：一条 200、一个覆盖全部字节的 `Content-Range`、一个空正文，没有任何解释。

- **拒绝一次读取，不该把那些字节吃掉（#200）**。读取是先提交后渲染的，而编码校验在那之后，于是一个「这些字节不是 UTF-8，请用 `--encoding gbk`」的 400 已经把那些字节扔了——调用方照着做，得到 204，而 `get` 上 `bytes:` 还写着它们存在。**在中文 Windows 上这是默认路径**：`powershell.exe` 写的是控制台代码页。现在拒绝会把游标放回原处，于是拒绝只是拒绝：同一个调用带上它自己建议的参数，就能拿到那些字节。

- **在用的通道不再被别人的空闲定时器收走（#183）**。续命是一条单循环：先按通道找、找不到再按连接找，命中就停。而同一根连接上的另一条通道的空闲到期会把整条连接摘掉。被收走的那个 id 现在也会解释自己：`closed_at`/`closed_reason` 说清是空闲到期、调用方交回、进程退出，还是它所在的连接断了。`open ext` 也不再把一个已经死掉的进程当成 `available` 递过来。

- **变量不能变成语法（#198、#199）**。`$1` 是在语句解析之后才填进去的，所以一个本该是 kind、flag 名或通道下标的词，在解析期还是占位符：它匹配不上任何词表，落进位置参数，而那个参数常常没人读。后果不是报错而是**改写了这条命令的意思**——`read $1 $2` 读的是默认通道（200），`close <session> $1` 关掉整个会话（204）。现在这三种位置一律按名拒绝并给出替代写法。同时没人读的位置词改为拒绝而不是忽略，「数据词」白名单写进声明而不是散在分支里，`call h $1` 这种「一个 payload 动词后面只跟一个引用」的写法明确保住。

- **`--encoding gb2312` 不再解出一团看似合理的乱码（#149）**。`gb2312` 过去映射到 HZGB2312——那是邮件用的 7 位转义编码；把一个 zh-CN 控制台的字节按它解，得到的不是错误而是**像样的汉字**，比乱码更难发现。现在它是 GBK（cp936 的超集），并且拒绝时列出的编码名不再是一句手写的、会过期的清单。

## v0.2.8-rc.6 — 2026-10-25

### 新增

- **`run` 也能收窄自己的输出窗口：`--tail N` / `--grep RE`（#187）**。两个 flag 与 `read` 同义，但范围是**这条命令**：`--grep` 数的是匹配行而不是原始行，也不会搜到上一条命令的字节；`--tail` 从本条命令的窗口里取尾部，裁了就说（`Trimmed: the last N of M lines`）。flag 写在 payload 之前，因为 payload 是行尾全部。`run` 的回包同时多一个 `Input-At`（#194）：本次输入落下的偏移，也就是 `read --offset` 取剩余部分要给的数——空回包（204）也带它，否则「还没输出」和「游标已经越过输出」是同一条回包。

- **通道有名字了：`open <session> --name web`（#188）**。`--name` 本来就在，缺的是让名字可靠的两件事：**重名被拒**（不加后缀——两个通道共用一个名字正好让标签失效，而 `ls` 会打出两行读起来一样的东西；拒绝时点名持有它的通道，检查发生在 SSH 通道建立之前），**空值被拒**（不给 flag 才是「不要标签」）。回包把标签印在地址旁边：`a1f3:2 pipe … [web]`。

- **`ls` 折叠已结束的通道，并报出折叠了几个（#193）**。`open --argv` 逐条命令是常规用法，每条都留下一条仍可读的通道，于是一个会话攒成一条活的和一墙死的。默认折叠、`--all` 展开，末行给出数量与命令。折叠是**视图不是回收**——字节还在、地址还能读，正因如此必须说出来，否则一份少掉 38 行的列表读起来就是「那些通道没了」。

- **`secrets`：一个不进日志的命名值表（#161 P0-1）**。凭据以前只要作为值传进来就会明文落进 `~/.termcp/termcp.log`。现在声明式解决，不做模式匹配：`vars` 与 `secrets` 是同一个替换机制，唯一差别是记录——`vars` 逐字进日志（这本来就是它的意义），`secrets` 只进名字。认得出 `-p` 却漏掉 `--password` 的脱敏器是在报告一种它并不具备的安全。顺带堵上 `vars` 以前完全不进日志、内部调用把展开后的整行写进 `text` 两处同源泄漏。

- **`read … | write …`：把字节从一个节点搬到另一个节点，不经过调用方上下文**。两端直接对接（`io.Pipe` + `io.Copy`），中间不落盘、不缓冲；回复是 202 + 任务回执，`get task` 报进度。拷贝是原始字节，与 `read` 默认渲染成终端画面相反。`|` 出现在其他任何组合上一律拒绝——在此之前右侧是静默丢弃的。

- **`edit ext <name> --restart` 重建扩展会话（#181）**。扩展是个进程，手里是它启动时读到的那个脚本；目标机上 `git pull` 换了文件内容，正在跑的扩展一无所知。reconciler 叫这个动作 `retry`，MCP 工具和 admin API 都够得到，**唯独 agent 唯一能走的 DSL 够不到**——于是 agent 更新完扩展之后没有任何办法说「重建它」。

### 改进

- **`cmd` 里不再有 shell 拼接：一个引用必须是它所在那个词的全部**。`$1`/`$NAME` 要么独占一个词，要么不出现在 `cmd` 里——`/tmp/$1`、`--data a$1`、`--data $(( $1 + 1 ))` 现在一律拒绝并给出替代写法，而不是静默拼出一个谁都没写的值。由两种语言拼成的词会被读两遍，每一遍含义都不同，而回复两种情况下都是 200。**能力没有减少，只换拼法**：整个值作为值传过去。`run`/`input` 的 payload 同样收窄为恰好一个变量引用，于是 `run h:1 ls | write …` 对远端 shell 与对 termcp 不再有两种读法。

- **`help <verb>` 先给一张表，整页退到 `--all` 后面（#178）**。`help read` 是 10683 字节，想查「`--grep` 收什么」也得买整篇，而页面最长的动词恰好是 flag 最多的那些。现在给一行模板、一张每个 flag 一行的表、一个能复制的例子，页尾写出整页的确切大小；`--all` 才给整页。表从声明走出来、不是手写的——手写列表的失败方式是沉默。被窗口切掉和被 `bytes_limit: 0` 抽空的生成式回包，现在都带 `Content-Range: bytes */N`。

- **`ls ext` 只列十个，并报出剩下的数量（#185）**。四十个扩展是一页行，而调用方要找的那个可能就在它没看到的部分；字节窗口对此的说法是一句关于字节的头，分不出一行还是三十行。现在列表自己封顶、说出扣下了多少、给出看全部的写法，没显示的扩展仍然按名字可寻址。每行最后一列是它 `notes` 的第一行——那句自述是指针，而 instructions 里早就写着去看它。

- **`read --at` 给的是文字，`--raw` 才给字节**。一帧超长时唯一的读法是分页，而分页恰好把对端写下的 `\uXXXX` 原样端出来——大回包比小回包更难读。现在两条路同一个渲染，`--raw` 回到原始字节（它以前在这条路上被接受却没人读）。同一帧的尺寸也统一了：`Bytes` 在两个门上同义，新加的 `Decoded-Bytes` 给作为文字的长度。

### 修复

- **`run --grep` 会等它刚打出去的那条命令（#187）**。`read --grep` 用零等待窗口是有意的（字节已经在 transcript 里），而 `run` 的字节还没到：同一个零窗口让它扫了零行，回一句 `no line matched … in the 0 lines scanned`——真实，且无用。现在等待是一个函数，普通读取和搜索读取都调它。**这是开着实例跑狗粮跑出来的，不是测试发现的。**

- **一个做不到的 flag 现在被拒，而不是被丢掉（#190）**。`write` 的 `--mode` 在 `--local-path` 路径上被静默忽略：同一个 `--mode 0755` 在 `--data` 路径回 500、在 `--local-path` 路径回 202 done，而文件落盘用的是默认权限。现在检查在值的层面做一次，两条路径对同一个非法值回同一句话（400）。顺带把「没给」和「给了 text」分开。

- **`--op stat` 报出权限（#191）**，`mode` 是四位八进制、服务端不报就省略（编一个 `0000` 是「完全没有权限」，与「这个服务端不说」是两回事）；退出码 126/127 的回包带一句 `Hint`（126 是程序在但执行不了，127 是 PATH 里没有）。**相对 `--local-path` 的错误会说出它到底看了哪里（#192）**：本地文件是守护进程读的，相对路径按守护进程的 cwd 解析，错误里现在出现的是真正尝试过的绝对路径。

- **一帧是「消息」，不是「能解析的 JSON」（#184）**。判帧标准是「这个值解得开吗」，而 PowerShell 的 `InputObject[0]: some text` 里 `[0]` 是合法 JSON——于是等回复的调用方拿到 200 和一个 `[0]`。现在判据是消息的形状（带 `id` 或 `method` 的对象，或这种对象的数组即 batch），只解析不解消息的值被跳过、扫描继续往后找。不检查 `jsonrpc` 字段：1.0 没有它，为一个缺失字段拒绝一个对端会把能用的通道变成读不出来的通道。

- **一条通道同时只有一个读者（#183）**。`mcp recv` / `read --frame` 的游标是「读到哪了」不是「谁在读」，两个并发读取都找到同一帧、都返回。后果不是丢字节而是**重复投递**，而 MCP 的 id 配对假定恰好一次。现在每个 handle 一把锁，锁跨越整个读取（含轮询），第二个读者从第一个留下的位置继续。按 handle 而不是全局锁：一次 recv 可能等完调用方的整个窗口。

- **拼错远程路径的代价从一句系统错误变成一条 hint（#186）**。SFTP 线上的路径是 POSIX 形式：Windows 绝对路径 `C:/tc/x` 在线上是 `/C:/tc/x`，写成前者会被服务端拼成双份路径，然后报一句关于文件名的话。现在这类失败（500 且路径长得像盘符路径）附上 hint，说出线上拼法并提醒扩展声明的 `paths` 也要用同一套拼法。只在 500 上给：404/403 是关于一个服务端解得开的路径的判决。

- **`-timeout` 是挂死探测器，不是预算（#189）**。最重的 `internal/mcp` 实测 190s、自身波动约 28s，贴着 240s 的上限跑会让一个正在正常工作的包在更慢的 runner 上被杀掉，而失败信息看起来像产品挂了。三处统一成 600s。同一 issue 下三条偶发测试是同一个错误——**把回执当状态**（window-change 的回复、`echo` 的回显两次），都在根因上修了。

- **Web UI 的终端在容器变小后不重新排版，于是「滚动条到底、内容没到底」（#165）**。`ResizeObserver` 只把新尺寸告诉远端 PTY，本地网格的行数停在旧值，xterm 元素比容器高，而滚动条属于内层 viewport——它能滚到自己的底，最后几行却落在可见区之外。现在观察者走 `fitShellTerminal`，并按终端而不是窗口合并到 `requestAnimationFrame`。

- **`get` 会说会话为什么结束，404 会说它到底是不是打错了（#176）**。传输死掉的会话以前在所有表面上都消失，原因只写在一行 `Debug` 里。现在原因记在会话上、随 manifest 落盘、重启后恢复，`get` 用 `exit_reason:` 打出来，那句里带着真正的错误。另外 404 不再是同一句话：磁盘上有这个 id 的 manifest 而本进程没加载它，回复会直说。

- **pty 上的 `run` 说出这次等待是怎么结束的**。等待只有两种结束方式：窗口到期，或流安静下来。后者才是常态而它什么都没说，于是一条闷头干活的命令和一条干完的命令在回复里完全一样。现在回 `Completion: quiet`，而不复用 `Still-Running`——那个的含义是「窗口到期时字节还在来」，那是证据；流安静不是任何结论的证据。

- **`timeout` 没有上限了，而且回复不再把正数说成负数（#168）**；**窗口在命令执行之前就被校验（#179）**——调用方把 `invalid_argument` 读作「什么都没发生」，重试，命令跑第二遍，在会改状态的命令上重试就是伤害。

- **对端的一行日志不再永久堵死一个通道（#182）**。帧扫描取缓冲区里第一个 `{` 或 `[` 并从那解码，而缓冲区里也有对端自己的日志：chrome-devtools-mcp 的 banner 以 `[chrome-devtools-mcp]` 开头，后面的完整回复永远到不了。现在按出现位置逐个尝试候选、取第一个能解出完整值的。

- **会话「为什么结束」不再被并发写盘覆盖**。`persistOne` 在顶部取快照、底部才写，中间夹着 shell manifest 的 fsync（每次约 7ms），所以两次并发 persist 是一次读-改-写竞态，**输的是更新的那份状态**：一条在会话死前开始的 persist 可以后结束，把旧 manifest 写回去，死因就没了——而这正是重启后 `get` 唯一的答案。CI 上表现为 `TestWhyASessionDiedIsRecordedAndSurvivesARestart` 每六十次红一次（内存里有、盘上是空），本地 `-cpu=1` 可复现。现在快照与写入是一次操作。

- **`jrpc` 通道不再有「答案比等待者先到」的窗口**。`wsCall` 先写帧、后注册等待者，而 dispatcher 是按 id 查 `wait[id]` 决定去向的：在这两步之间到达的答案找不到等待者，被放进 backlog，而调用一直等一个**已经来过**的帧。CI 上表现为 `TestChannelRecordsEveryFrameAtTheWire` 挂满 10 分钟（对端是进程内 websocket server，「比调用方注册得更快」是可达的，而调用方的 context 没有 deadline）。现在先注册、后写帧，窗口被消除而不是缩小。

- **`read --frame` 等的是调用方给的窗口（#174）**；**stdio 对端的 `call` 会等它自己那条回复（#175）**——以前写完帧就回 202，同一个动词按对端怎么被启动而行为不同，而调用方看不出自己拿的是哪种。

## v0.2.8-rc.5 — 2026-10-24

### 新增

- **`open <session> mcp <url>` 握手失败时不再假装打开成功**。以前回 200、交出 handle，只在正文里写一句「握手失败」，于是那次已经知道的事实被推给下一次调用：`call` 回 500 `connection_failed`——把「URL 写错了」报成「传输坏了」。现在 `open` 回 502 并说清这个 URL 不是 MCP 端点，同时释放通道、不交 handle。连不上与服务端拒绝仍是两件事：HTTP 通道第一帧才拨号，所以「端口还没起来」仍算打开成功。

- **`get task <id>` 可以等，文件传输变成一张回执（#158）**。`write … file <path> --local-path` 过去是同步的，而 SFTP 一次传输要多久取决于链路，所以超过调用方 watchdog 的调用**一定**会被掐断——实测 370 MB 传到 74% 被掐，远端留下 274 MB 半截文件，报错只有 `AbortSignal`。现在传输在毫秒内回 `202 Accepted` 加一个 `Task:` 回执、后台继续，`get task <id>` 在窗口内等（完成即回，窗口到期报进度而不是失败），`ls task` 列出、`close task <id>` 取消。**目标路径永远不会拿着半截文件**：先写同目录临时名，干净退出才 rename 盖过去，失败或取消删掉。

- **mcp peer 会自己补协议信封，并只把工具说的话交回来（#159）**。以前每次调工具都要手写整包 `{"jsonrpc":"2.0",…}`，写错一次就是一次往返。现在 `get internal mcp:1 tools <name>` 给一个工具的 inputSchema，`call internal mcp:1 devices {"action":"list"}` 直接调，回复只留 `content[].text`（多个按序拼接，非文本项写成 `[image: image/png, 44.2 KB base64]` 而不是默默丢掉）。工具报 `isError: true` 时回 500 且正文以 `ERROR: ` 开头——以前那是 200，只看状态的调用方会以为活干完了。手写帧的 `call` 一字未改。

- **Web UI 上传文件有进度、失败有提示、按钮在传输期间禁用（#157）**。原来的上传是一个 `fetch`，失败只调 `console.error`：大文件走 SFTP 要几十秒到几分钟，界面没有任何反应，失败和慢看起来完全一样；按钮在传输期间保持可用，连点会并发写同一个路径。现在改用 `XMLHttpRequest`（`fetch` 的 request body stream 无法跨浏览器拿进度），按钮上显示百分比并禁用，失败/断网/取消都会弹 toast 并把服务端的 `{"error":…}` 呈现在提示里。

### 改进

- **所有「花费上限」都从硬上限改成建议值**：`timeout`、`bytes_limit`、`lines_limit`、`total_bytes_limit`、`--grep-limit`、`--dial-timeout-seconds`。时间与空间都是**调用方付的账**，而只有调用方知道这次要做的事——它也是唯一看得见自己那条链路和传输的人。所以 60 秒 / 32 KiB / 2000 行 / 5000 条匹配 / 120 秒拨号现在是 schema 里写出来的「stay under」，超过**照做**，回复用事实头报告实际发生了什么（`Waited`、`Still-Running`、`Truncated`、`Content-Range`），而不是替调用方做一个它没有依据的决定。时间上确实存在一道真墙，但那不是本服务的：调用方前面的 MCP 传输可能先放弃（本服务 SSE 桥 30s、peer 调用 15s），过线会丢回复——把这条写进说明，比用一个本服务拍的数字去限制调用方的词汇更好。仍然拒绝的只剩两类：**负数**（是打字错误，不是愿望）和**窄到装不下一个字符的窗口**（那会让游标原地不动，是工具转不动，不是花费）。

- **窄到装不下一个字符的字节窗，改成拒绝而不是回空**。字符边界规则对「窗口比一个字符还小」没有答案：每次读都裁掉同样的字节、游标一动不动，回复是一条 `bytes */7` 的 204——和「没有数据」长得一模一样，按 `Content-Range` 翻页的调用方原地死循环。现在 `bytes_limit` 是 `0`（只要通道不要字节）或至少 4，越界报错并指出正确做法。

- **`--dial-timeout-seconds` 不再被静默改写**。拨号器以前把它钳到 [30,120]：写 600 秒的 profile 被原样存下、被 `get host` 原样回显、然后按 120 秒拨号——设的数和生效的数不是一个，而且没有一处说这件事。现在只有**负数**在写入时拒绝（那是打字错误），其余照用：30 是**默认值不是地板**（一个想「5 秒连不上就快速失败」的脚本必须能这么说），120 是**建议不是上限**（慢链路和跳板链是真实理由，只有调用方看得见自己的链路）。

- **`run` 说清了自己是在「往终端打字」，不是「提交作业」**（#162 的 S1/S3）。字节交给的是当前占用这条通道输入的那个进程——pty 上一个等输入的程序会把你的行当成它的**答案**，命令根本没执行；pipe 的 stdin 也一样是真 stdin。前台进程组在 SSH 的另一侧（Windows 终端没有这个概念），所以「409 channel busy」做不出来。`help run` 现在开篇就讲这件事，并指出证据就在回包里。

- **`help run` 先回答「这次调用会不会回来」**。第一个问题永远是「它会不会阻塞」，而答案原本在整页最后一段。同一页还补上 `Content-Range` 的含义：它数的是**通道的流**，不是这条回复。

- **pty 上的 `run` 不再把调用方的窗口睡完（#156）**。`awaitWindow` 是一句 `time.NewTimer(timeout)`：它不看输出，只等窗口，于是命令 1ms 结束、窗口 20s，回复就等 20s（实测 20012ms，而它后面的读是 0ms 拿到全部输出）。现在等待改为看输出：流**静止 500ms** 就算说完，只有「命令还没吐第一个字节」才退回到窗口。代价写在 `help run` 里：打印之后静思超过 500ms 的命令先返回已经说出的部分，剩下的字节仍在流里。

- **pty 打开后立刻写命令不再丢（#156）**。句柄在进程存在的那一刻就交出去了，而 shell 的行编辑器（PSReadLine / readline / zle）要晚一步才接管终端，这中间的输入是被**丢弃**而不是被缓冲的：`run` 回 200，命令从未发生。现在 pty 打开会等 shell **说完**再回答——不是等它的第一个字节，因为带主题的 PowerShell 横幅分五段跨 1.1 秒，编辑器是在横幅**结束**时才装好的；实测「等第一个字节」交出去的终端，第一条命令照样被丢弃。最多等 3 秒，预算用完照常交句柄。管道不等待——它的字节进的是进程自己的 stdin，由操作系统缓冲。

- **传了却没被引用的 `args` / `vars` 现在被拒绝**（跑任何东西之前）。镜像的情形早就是错误（`vars does not define $X`），而反方向是静默丢弃：`cmd: "run h:1 $1"` 配 `args: ["a","b","c"]` 会跑 `a`、扔掉两个值，回复里一个字都没有。代价是跨调用共享同一张表的调用方得按调用裁剪；这是更便宜的错误：被拒的调用会点名哪个值找不到用处，而且此时什么都还没跑。

- **`args` 与 `vars` 现在是同一个机制**。同一份值放在不同的表里，曾在唯一一种情况下产生不同结果：引用占满整片载荷时 `$1` 原样拼接、`$CMD` 被引成一个词——把值从一张表挪到另一张表（很自然的编辑）会静默改变跑的东西。现在插入规则只看位置，不看谁命名了它，而且什么都不改写。

- **shell 与 DSL 不混写**。`run h:1 echo $1` 现在被拒绝：shell 行是一个**值**，不是围着洞写的模板。作为数据插入，值会变成带引号的词、调用方的语句被悄悄改写；作为语法插入，调用方的**数据**变成命令。两种都是猜测，所以把形状说出来：整条命令放进变量，cmd 里只留引用。

- **替换占位符改为每次调用随机生成**。它以前是 `__termcp_<序号>__`：固定前缀加递增序号，于是**可预测**——而可预测的 token 就是调用方能打出来的字符串，结果「这是还没填回去的洞」和「这是调用方写的东西」变成同一个串（上一个 bug 里 `write h file $1` 建了一个名为 `__termcp_0__` 的文件）。现在前缀是每次调用重新生成的 18 位随机十六进制。

- **转义只看目的地，不看引号**。`write <session> file "$1" --local-path go.mod`——给路径加引号是很自然的习惯——会回 202 并创建一个**文件名里带转义序列**的文件，因为双引号里的引用被按 shell 规则转义了，而那个目的地根本没有 shell 会去读它。现在文件路径、目标、flag 值、JSON 帧保留调用方原字节，shell 载荷保留转义。

- **`$1` 写进文件路径时不再泄漏成占位符**。`write <session> file $1 --local-path go.mod` 会把文件写到字面名为 `__termcp_0__` 的路径并回 202，调用方是去它指定的位置找不到文件、再 `find /` 才发现的。**每个带子资源 key 的动词都有同一个洞**（file/forward/host/ext/alias/task/peer 地址），所以修在共享函数一行里。

- **`close` 会说自己关掉了什么**。它以前是整套接口里唯一什么都不说的回复：204 加空正文，于是「关掉了我点名的那个会话」和「关掉了某处的某个东西」看起来完全一样。确认改用 `Closed` 头，并按调用方认识它的方式命名：`<id>（名字）`——他写的是 `--name explore`，回复不该只回一串三次调用前抄下来的 uuid。

- **`close <session> --forward-id <id>` 只关隧道，不再把整个会话杀掉**。要关一条隧道，回的是 204（成功），而 `get <session>` 已经是 `exited`——调用方只想停一条隧道，整条连接没了。根因是派发层把 `--forward-id` 当成修饰符：它在 flag 表里被声明、解析器照常收下，然后容器关闭那条分支根本没读它。

- **`read <channel> --offset N` 不再被接受并忽略**。同一个拼法在 peer 的 `--at` 路径里是真在用的，于是通道读写上它会得到默认游标读——在已关闭的通道上就是空回复——而没有一句话说这个 flag 没生效。现在它是 `--cursor` 的同义词，同时写两个会被拒绝。

- **`open <session> mcp|cdp` 不再因为实例里存在任何受限会话而被全局拒绝（#159）**。门禁的逻辑写反了：它不校验本次 `open` 点名的那个会话，而是遍历当前命名空间下的**全部**会话，只要碰到**任何一个**没授权 `mcp.open` 的就把门关死。于是一个受限扩展就能让整个实例的 `open … mcp` / `open … cdp` 全部回 403，而且无论怎么给真正要用的会话加 `--allow` 都不生效——因为被拒的从来不是它。

- **关闭的通道也有读游标，不再每次把同一段历史重放一遍（#159）**。live 通道的位置存在环形缓冲区自己的 reader 里，已关闭的通道没有这个 reader，于是无参 `read` 退化成尾部回放：同一个调用永远回同一段字节，offset 永不推进。现在关闭的通道也有自己的游标，`--offset 0` 是显式全量重放，`--tail N` 依旧是尾部。

- **`ls ext` 给的是地址，不是裸通道 id（#159）**。它以前直接印 reconciler 报上来的 shell id（`9ff338e1-68b`），能标识通道，却不是这层表面其他命令接受的形式。调用方从 `ls ext` 复制一行后还得先 `get ext` 转一手才能用。

- **URL 形态的扩展不再带着 stdio 的使用说明（#159）**。`create ext x --kind mcp --url https://…` 从预设出发，而预设已经填好了 stdio 那份 notes，于是 URL 模板留着一份让人去跑一个它根本没有的程序的说明。现在创建与更新问同一个问题，作者亲手写的 notes 依旧原样保留。

- **`create ext` 刚建好时不再把下一步提示弄丢**。创建之后的回复带一句「reconciler 正在试，`get ext <name>` 报告结果」，而它在 reconciler 已经把模板接手的瞬间消失——恰好是**最常见**的那一刻，因为正是这次创建触发了那轮 walk。现在 `probing` 与「还没试过」给同一句提示。

- **`timeout` 只花一次，窗口用完了会说（#161）**。读之前的等待已经用掉了调用方的预算，而随后的读又传一遍完整的 `timeout`——于是 `timeout: 60` 可能阻塞 120 秒，且回复里对多出来的那一半只字不提。现在读拿到的是**剩余**预算。另外 pty 的 `run` 在窗口到期时会说 `Still-Running: true`：pty 没有完成信号，「窗口用尽时字节还在来」是服务端能诚实给出的最接近「还在跑」的答案。

- **第一屏不再让人猜（#161）**。让一个没用过 termcp 的 agent 从零跑一遍真实任务，它报的五处摩擦全部改了：`ls host` 从六个裸名字变成带列（`local`/`ssh` 加目标，本地条目连 shell 一起报）；空 `cmd` 的引导顶部新增 SHORTEST PATH 三行；`help file` 不再回 `unknown directive`（名词页从用法行推导）；`connect`/`open` 的回执把 `<session>:<channel>` 拆开写明；空的 `read` 带 `Hint` 头点名该传 `timeout`。

- **指南不再把「从这里开始」指向一个空页面**。`ls ext` 那一行写着 CAPABILITY HUB — start here，是整个 4 KB 首屏里最响的指示，而在一个没装扩展的实例上照着做得到的是「(no extensions installed)」。现在这一段按实例自己的扩展列表生成。

- **用法行写的是调用方实际会拿到的那种地址**。`run/input/key/resize/span` 的 usage 原先写 `run <session> <index> <line>`，像个双参数指令；而 `ls`、`open` 回执和其余命令收的都是 `<session>:<index>` 这一个词。两种拼法都仍然能用，但用法行现在把地址写法放在前面。

- **`get task` 的等待窗口写对了**：它是**调用参数** `timeout`（`cmd` 的兄弟），不是 `--timeout` flag。上一版的三处提示都在教一个会被 400 拒掉的拼法。

- **未知参数按名字拒绝，而不是忽略**。参数删掉之后，还在传它的调用方会得到 200 和一次「什么都没发生」——这正是 `pipe_to` 那个 bug 的镜像（发布了、解析了、没人读）。现在不认识的参数名会被拒绝，并列出工具真正接受的参数。

- **面向用户的文案统一用 `channel`**（17 处，含文档）。一个东西两个名字，代价是调用方第一次要多查一次「handle 和 channel 是一回事吗」。

- **会话改名回到窗口标题栏（#160）**。会话面板撤掉后，改名只剩「右键底栏标签 → 重命名」这一条路：手机上没有右键，而底栏在触屏设备上整个是隐藏的，所以那里根本没有改名入口。现在终端窗口标题上的会话名本身就是改名控件（带一支铅笔，常驻而不是 hover 才出现），归档会话的名字同样可点；标签右键菜单保留，用于没有窗口的会话。同批删掉卡片时代留下的 275 行死代码和它们专用的 14 个 i18n key。

- **`docs/api.md` 与 `docs/clients.md` 不再教一个已删除的 `ps`**。列举早就合并成 `ls` 了，但这三处文档没跟上，调用方照着发送只会得到 `unknown directive: ps`。

### 修复

- **`call` 的 peer 默认窗口重新生效（15 秒）**。`timeout` 有自己的默认值（2 秒，读窗口），所以 term 参数里的值**永远不是零**——于是「调用方点名要 2 秒」和「没人点名」看起来一样，peer 的 15 秒默认成了死代码，经过 term 门的每一次 `call` 都被 2 秒卡住。冷启动的隧道（走内建 SSH server）有时超过 2 秒，CI 上表现成一条普通 LSP 帧的 504。现在判断的是**调用方有没有开口**，不是它最终拿到什么值；显式给的 `timeout` 仍然优先，显式的 `0` 回落到 peer 默认（请求/响应调用用不了「不等」）。

- **过滤读会把掠过的字节说出来了（`Omitted` 头）**。`read --stream o/e` 按窗口跨度推进游标（否则轮询会永远重读同一批字节），于是另一个流的字节就这样离开游标、一次都没显示，而没有任何一行提到它们。最糟的一种不是正文缺一块：只写 stdout 的通道用 `--stream e` 读会回 200 + **空正文** + `Content-Range: bytes 0-7/8`——「这里有 8 个字节」然后一个都不给——紧接着的普通读是 204，8 个字节被一条什么都没显示的回复吃掉了。现在每个过滤读都带 `Omitted: N bytes … went past unseen; read --stream e (or --stream all) shows them`。

- **`edit host` 不再静默丢掉 bastion 的三个字段**。`--jump-port`、`--jump-user`、`--jump-private-key` 在 `edit` 上被无声丢弃：合并只在同时给了 `--jump-host` 时才跑。给已有 bastion 改一个端口，调用方必须先复述主机名，否则回 200 success、什么都没变。现在「已经有 bastion」也构成合并的前提；没有 bastion 时一个孤零零的 `--jump-user` 仍然不会凭空造出一台机器。

- **字符边界规则补到了位置读上——`run` 走的正是那条路**。上一轮把「字节窗不切半个字符」的规则加在了游标读上，而位置读（`--offset`、`--from-line`）直接从日志里切字节；`run` 每次都走位置读，所以 `bytes_limit` 切在一个三字节字形中间时，原始 bug 原样还在：回复被判成「这些字节不是合法 UTF-8」并建议 `--encoding shift_jis`（照做更糟）。

- **字节窗不再把一个字符切成两半**。切点落在计数处，于是半个多字节字符进入字节保真检查，被当成「这个会话写的不是 UTF-8」：一次正常的 UTF-8 会话换来 400 和一个 `shift_jis` 的建议。规则现在在 `encoding`（唯一同时知道字符集和字节的地方），被回退的字节**保持未读**，下一次读完整送出。声明了字符集的会话以前更糟：截断的序列解码成 U+FFFD 而检查通过，**不报错**地少一个字符。

- **`run` 把读游标一起推进了，所以「上次读之后的字节」这句话终于成立**。`read <channel>` 的默认值是「上次读之后的新字节」，而 `run` 是位置读、从不碰读游标——于是在最常用的流程 `run; run; run; read` 里那条默认值一次都不成立：第一次无参 read 会把整条通道从字节 0 重放一遍（实测 34 KB 的横幅、提示符、前面每条命令的回显）。现在「给你看了字节」等于「读了」，只往前推，且只在真的展示了字节时推。

- **编码边界造成的窗口回退会说出来（`Trimmed` 头），并区分两种情形**：「窗口末端正好落在字符中间」的字节只是早到，一次 `read --cursor A` 就取回；「这些字节是流的结尾，任何字符集都凑不成一个字」的**没有哪次读能把它们变成文本**，所以不给 `--cursor`，免得调用方进死循环。

- **批次里被 `total_bytes_limit` 吞掉的槽会说出来（`Dropped` 头）**。以前是「有 headers、206、空正文」，和「这条语句没话可说」完全一样——而 `applyTotalCap` 跑在**执行之后**，那条语句其实已经跑了。

- **生成的回复被窗口切掉时会说出来（`Truncated` 头）**。`help`、空 `cmd` 的首屏、`ls`、`ls host`、`ls ext`、`span` 以前只回 206，一份短手册和一份被切的手册长得一样。同时 `ls host` / `ls ext` / `span` 不再无视 `bytes_limit`（44 字节的表在 `bytes_limit: 20` 下照发整张）。

- **`Typed-By` 的值从 `human` 改成 `api`**。transcript 记的是**入口**（`i` HTTP/WebSocket 面、`a` MCP），而 HTTP 面既有人用也有脚本用——一个通过 `/api/term` 驱动的 agent 会在自己每条命令的回复上读到「human 打过字」，那是拿不到证据的推断。

- **`--grep-limit` 不再静默钳制**。要 10000 条以前只拿 5000 条，而且只有回复恰好被截断时才顺带告诉你有上限。

- **控制字节的门不再相信引号，因为终端不认识引号**。`DetectRawControl` 过去跳过引号里的内容，理由是「引号里是调用方的数据」——对 **shell** 成立，对**终端**不成立：字节先到行编辑器，它不解析引号。实测（真 pty）：`run h:1 echo 'a␍b'` 里那个被引号包住的回车照样提前提交了行，PowerShell 停在续行提示符，跑出了调用方没要求的命令，而回复是 200。现在命令行里出现原始 C0 字节就拒（TAB 与换行除外）。同批删掉 `allow_escapes` 参数：危险不取决于请求怎么到服务端，取决于哪一层读它。

- **frame 写错引号时，错误说的是拼法而不是 JSON**。`call <peer> "{\"a\":1}"` 是 shell 惯用写法，在这里回的是 `the frame is not JSON: invalid character '\'`——把调用方指向 JSON 本体，却没说它错在拼法。这个表层不做解转义，而且不应该做：解转义就是展开，一旦做，JSON 里一个普通的 `$schema` 就会被当成变量。现在只剥一层分组引号，然后把一句拼法写进拒绝消息。

- **删掉 `pipe_to` 参数**。它把「某条 channel 的输入」特化成一个参数，等于把业务逻辑焊进传输层；灌字节该由管道操作符表达。

- **清掉 `shell_notify` 的残骸**。工具本身早已删除，但能力表里的 `shell.notify`、`/api/notifications` 两个永远返回空列表的端点、Web UI 里永远空着的 Notifications 标签页、docs 第 11 章和 README 里那一行都还在。能力表里指向不存在操作的条目，就是一个永远给不出去、却仍然被审阅/白名单/模板讨论的许可。

## v0.2.8-rc.4 — 2026-10-22

- **`get host <name>` 读回一个 host，口令只报有无不改值**。此前 host 能建、能改、能列、能删，就是读不回来：`ls host` 只有名字，改一个字段时无法知道其余字段当前是什么，于是「部分修改」只能靠猜，而猜错就是覆盖。现在 `get host <name>` 返回条目内容，密码与密钥口令替换为 `has_password` / `has_passphrase`——把口令放进回复等于写进 transcript 和日志，而调用方真正要问的是「有没有设置」。读取不是变更，所以不受 `--mcp-manage-ssh-configs` 限制：列表本来就开放，只藏字段不藏名字没有意义。`ls host <name>` 也不再静默丢掉名字返回全表，而是明说要读单个条目该用哪个动词。

- **补上四处「表里写了、实际用不了」的能力**。`--jump-host` 一直存在，但校验要求每一跳自带凭据，而表里只有 host/user/port 三个跳板 flag，于是任何跳板配置都被拒；新增 `--jump-password` / `--jump-private-key` / `--jump-key-passphrase`。`--op truncate` 要求 `--size`，而 `write` 根本没有这个 flag，truncate 因此没有可用的写法。硬链接没有入口：`write --op link` 缺 target，handler 要的是 existing_path/new_path；现在 `create <session> file <新名> --op link --target <已有文件>`，与软链接 `--target` 同一句式。另外 `reader` 在进程已结束的通道上过去回 500 `buffer: closed`，把可预期的生命周期状态报成了内部故障；现在是 409，并说明它已产生的输出仍然可以用 `read` 读到。


- **指令表面重写成「动词 + 资源树上的地址」（破坏性，无旧名保留）**。原来是三种互不相干的形状：`verb target`（`run`、`read`、`close`）、`noun verb`（`host`、`ext`、`mcp`、`cdp`、`jrpc`）、以及 `noun --action verb`（`file`、`fwd`）。最后一种是最刺眼的证据：`file` 是唯一不接受位置动作的指令，`file nosuch read` 回 `400 file needs --action …`，而同表的 `read nosuch` 是 404——同一个错误在两张表里有两种报法，因为「哪个词是动词」这件事从来没有定论。现在只有一种形状：**一个动词，加上它作用的那个节点**。资源树是 `host → session → { <index> = channel, file <path>, forward <id>, mcp|cdp|jrpc <url> }`，`ext` 在旁边独立成列。`connect <host>` 建一个 session，`open <session>` 给它加子节点（通道 / 文件 / 转发 / peer），其余动词作用在一个节点上。23 条指令收敛成 **19 个动词**：`connect open ls get close rm run input key resize span reader read write call create edit notify help`。

  几个由此消失的概念，而不是被重命名：

  - **`pty` / `pipe` 不再是指令**。它们是 `open <session>` 的创建模式，规则直接借 ssh 的：有 `--argv` 就是无终端的管道，没有就是终端，`--pty` 可以强制回来。这不只是省一个词——pty 没有「命令结束」的信号，所以退出码读不到；一个要跑单条命令的调用方如果拿到的是终端，会把空回复读成「没有输出」而不是「还在跑」。
  - **`profile` 不再需要别名**。`host` 本来就是这个东西的名字，现在它是树上的顶层节点（`ls host` / `create host` / `rm host`），而不是一个带 `--action` 的指令。
  - **`mcp` / `cdp` / `jrpc` 不再是动词**。它们是 `open <session> <kind> <url>` 造出来的子节点。`mcp call` / `cdp recv` / `jrpc send` 这三种拼法一并归到 `call` / `read` / `write`：帧永远走 `call`（payload 逐字节，引号不重写），读帧走 `read --frame`。通道上跑 stdio server 与网络 peer 用同一套动词，调用方不需要知道自己面对的是哪一种。
  - **`file` 的十一个 `--action` 按语义分给了动词**：读内容 `read <session> file <path>`，写内容 `write`，查路径 `get`，建目录/软链 `create`，删 `rm`。`--old-text` 让 `write` 变成原地替换——是「写」还是「改」取决于提供了什么，而不是第二个词。
  - **`ps` 与 `host list` / `ext list` / `fwd --action list` 合并成一个 `ls`**。列举是同一个动作，只是集合不同：`ls`、`ls host`、`ls ext`、`ls <session>`、`ls <session> forward`。`ls <session>` 是对同一份列表的收窄，不是另一张表。
  - **`info` 改名 `get`**，`type` 改名 `input`，`fwd` 拆进 `open`/`close`/`ls`。`a1f3:1` 与 `a1f3 1` 现在等价：冒号是 `ls` 打印出来的样子，空格是语法本身。

  语法层面加了两样东西支撑它：`Op.Kinds` 声明一个动词接受哪些子资源（`open` 是 `forward/mcp/cdp/jrpc`，`ls` 是 `forward/file/host/ext/alias`），`Statement.Kind` 与 `Statement.Key` 承载解析结果，于是 kind 可以写在目标**前面或后面**；以及 `Op.MaxArgs`，让「这些词必须走 `--argv`」成为一个可拒绝的条件而不是静默丢弃（`connect host sleep 5` 看着像 `ssh host sleep 5`，直接回 400 并点名 `--argv`）。

  顺带修掉三处测试暴露出来的真问题：`connect <host> --argv cmd` 之前建成的是 pty（`ssh host cmd` 的语义是无 tty），所以一次单命令调用的退出码读不到；关闭通道时不释放它的帧游标，而句柄单调递增，等于每条开过的通道泄漏一个 map 项；`read <pipe 通道>` 会把普通命令输出当 JSON-RPC 解析，现在帧要显式 `--frame`。

  `help <verb>` 现在还会打印一张**从同一张表派生**的 flag 清单（`flagList`），所以 25 个 flag 的 `create host` 也不必在手写 usage 行里塞满；`TestEveryFlagIsDiscoverableFromHelp` 盯着这条线真的到达调用方。

- **被动监听与唤醒机制整体移除（破坏性）**。`watch` 指令、`shell_notify` 工具（及其 `notify.list` / `notify.delete`）、`internal/notify` 的规则管理器、以及「审批状态变化唤醒 Agent」的那条接线，一并删掉了。它们要解决的是同一个问题：命令跑到一半停下来等人在终端里回答时，Agent 怎么知道自己该回来了。实测这条路走不通——`notifications/resources/updated` 是订阅作用域且无 payload，MCP 也没有「把通知注入模型对话」的原语，所以注册成功的规则可能一次都不响，而失败是静默的：调用方以为自己挂了监听，实际在等一个不会来的信号。留着比删掉更危险，因为它把「继续轮询」伪装成「已经安排好了」。现在只有单向的 `notify`：它把人叫过来，然后**停下来等人**——等待由回复本身承载（长命令的回复会带回窗口内到达的字节，`Still-Running: true` 说明还没结束），而不是靠一个可能永不触发的回调。能力表里 `shell.notify` 随之消失，新增 `shell_archive`（关闭通道时归档其记录）。

- **`write --old-text / --new-text`：精确替换，命中必须唯一**。新增的 `file --action replace` 在动词重写后并入 `write`：`--old-text` 必须在文件里**恰好出现一次**，0 次或多次都报错，多次时错误给出命中次数。这是特性不是限制——改错地方的代价远高于多写几个字符的上下文。实现是「写同目录临时文件 + rename」，POSIX 上原子且保留原文件权限；Windows 上 rename 不能覆盖已存在的文件，退化为先删后改名（一处短暂缺失，明确取舍而非将就）。超过 16 MiB 的文件被拒绝——那是搬运，不是编辑。

- **`mcp` / `cdp` / `jrpc` 的连接改从 session 里穿过去（破坏性）**。`... open <url>` 变成 `... open <session> <url>`。此前这三个网关用的是 termcp 自己的网络栈：`http.DefaultClient` 与 `websocket.DefaultDialer`，于是同一个 URL 的含义取决于 termcp 恰好跑在哪台机器上——`cdp open http://localhost:9222` 连的是**进程所在机器**的调试端口，不是被控主机的。这不只是别扭：它等于给 termcp 加了一项目标主机的网络从未授予的能力（从本机打出任意出站连接），而走 session 则什么也没加——复用的就是 `-L` 那条已有隧道。现在 `internal/jrpc` 的 `Open` 必须拿到一个 `DialFunc`，`dialerForSession` 用 `sess.SSHClient().Dial` 实现它，HTTP transport 与 websocket dialer 都换成这一条。`<session>` 既接受 `ps` 打印的 id，也接受 host 名（`internal`、`prod`），后者解析到该 host 下**唯一**在跑的 session；有两三个同名目标时报错并列出 id 让你选，而不是替你在可能不同的跳板/代理之间猜一个。顺带修掉一处必然的失败：x/crypto 的 SSH channel 不实现 deadline（`ssh: tcpChan: deadline not supported`），而 gorilla 拨号时会设 deadline 并检查返回值，所以 websocket 过隧道一开始就必然失败；`deadlineFreeConn` 让三个 SetDeadline 静默成功，超时仍由 context 负责（channel 随 context 结束而拆掉）。

- **`profile` 改名 `host`**。`profile` 是这个项目自己造的词，而它描述的东西——一台机器在哪、用什么用户和密钥连——调用方本来就有名字：host。`host` 现在是正式名，`profile` 不再接受——这是一次重写，留着旧拼法只会让「哪个词是对的」重新变成需要猜的事。用法行、拒绝信息（`host needs --action …`）、审批摘要（`create host x`）一并改了。同时把全表 `Usage` 里的 `<handle>` 换成 `<channel>`：`handle` 这个词已经废除，通道就叫 channel，写成 `<session>:<index>`。

- **`ps` 带上 `learn_mode` 会展开「拿到地址之后能做什么」**。`learn_mode` 原本只给**当前**这条指令挂 usage，对 `ps` 几乎没用——刚跑完 `ps` 的调用方手里是一把地址，正想问这些地址能喂给谁，而列表本身只有 id 和状态，说不出 `close a1f3:1` 归档通道、`rm a1f3` 抹掉会话。现在 `ps learn_mode:true` 在列表后面接上 `info` / `close` / `rm` / `resize` / `read` / `span` 的用法行，一次调用换掉四次 `help` 往返。

- **`initialize` 的 instructions 重写成「这是什么」**。原来是七条规则，其中三条是「不要做 X」：读完只知道每一种失败方式，不知道手里拿着什么。现在按世界本身组织——`cmd` 是 DSL 而 `sh` 是 shell 命令（`sh` 只作为值经 `args`/`vars` 进入）、`session`／`channel` 是什么、能力集中在 `ext list`、状态集中在 `ps`、以及一条无法从任何东西推导出来的硬边界（越过人的权限不可逆）与被 held 的调用不能重试。1799 B，仍在上限内；`TestNoSpecDriftBetweenDirectivesAndSkill` 与 `TestTokenBudgetGuard` 两个方向都还锁着。

- **cdp 门补齐成一台可用的浏览器控制台，挂在 `cdp` 这个资源下面**。此前 `cdp` 只是把 WebSocket 当普通帧通道转发，于是把浏览器交给 Agent 的每一步都要手工拼装：`Target.getTargets` 找 targetId、`Target.attachToTarget` 拿 sessionId、之后每条帧自己往 JSON 里塞那串十六进制——而这一串最容易错的地方恰恰是静默的：少写 sessionId 的帧不会被拒绝，它被发给浏览器进程，于是 `Page.navigate` 回了 frameId、页面没动。现在：

  - **地址沿用资源树的规则，`:N` 表示连接，不再是自增句柄**。一台机器上的第二个浏览器、第二个 MCP server 现在表示得出来：`open internal cdp http://…:9222` → `internal cdp:1`，再开一个 → `internal cdp:2`，编号由这一层给、不复用，并在 `ls` 里列出来。旧的自增句柄（`mcp1` / `cdp1` / `jrpc3`）整个删除：它只出现在 `open` 的那一行回复里，`ls` 看不见，丢了就找不回来，也不告诉你它挂在哪个 session 上。标签页**不编号**：一条连接就能管理整个浏览器实例，页靠浏览器自己的 targetId 指（`internal cdp:1@7D87…`），那是 `Target.getTargets` 已经打印的东西，再编一套号只会让同一个东西有两个名字。只开了一条连接时编号可以省略（`internal cdp`）；开了两条还省略就回 `400` 并列出候选，而不是替你猜一个——猜错的表现是驱动了另一个浏览器、而回复说成功。
  - `mcp` / `jrpc` 用同一套（`internal mcp:1`、`internal mcp:2`），stdio server 仍按通道地址；`ls <session> <kind>` 列连接，`ls <session> cdp:1` 列标签页。
  - `ls <session> cdp:1` 直接列标签页与已附着状态（问浏览器，不查缓存），`open <session> cdp:1 --target <targetId>` 创建一个页面地址 `<session> cdp:1@<targetId>`，之后 `call <session> cdp:1@<targetId> '<frame>'` 由这一层补 sessionId。顺序错（先 enable 后 attach）不再沉默：帧发到浏览器进程时回 `400` 并点明「这是页面级方法」。`close <session> cdp:1@<targetId>` 只断开附着，标签页还在。
  - **一条连接上的帧按页过滤**。一条 socket 承载所有已附着页的帧，靠帧里的 sessionId 区分；`read <session> cdp:1@<targetId> --since N` 只回那一页的帧，不写目标时连浏览器级的帧一起回。
  - **`call` 不再把帧当参数吃掉**。`call <session> cdp '<frame>'` 的帧是整行剩余部分，但解析器原先会把第一个词当成资源树的 key（那是 `read <session> file <path>` 的规则），于是报「needs a JSON-RPC frame」——说的正是它刚吞掉的那个帧。payload 类动词现在只从紧贴写法（`cdp:1`、`cdp@<targetId>`）取 key。
  - **帧不再被吃掉**。`recv` 是一次性出队，CDP 又从不重放事件，于是「记录一个位置、做动作、回看期间发生了什么」根本做不到。`internal/jrpc` 现在给每个收到的帧编上单调序号并保留一个环形窗口，`read <session> cdp:1 --since N` 按游标取增量且**不消费**，回答带 `Latest`、`Frames` 两个头，所以下一次调用从上一个号继续。`--grep` 在窗口之前过滤。
  - **大答案变回执，不再塞进上下文**。超过 4 KB 的应答不再内联——回执给出帧号、字节数和前 512 字节，正文留在帧日志里：`read <session> cdp:1 --at 57 --offset 4096` 按字节翻页，`Next-Offset` 可直接接着用。此前这种做法只有一个坏结局：外层窗口把它截成半截 JSON，既大到不值得付 token，又坏到没法用。`--at` 是帧日志的另一条轴——`--since` 沿时间翻，`--at` 在一帧内部翻，两者都不消费。分页边界会让出半个字符，所以一页可能比要求的少一两个字节。
  - **大脚本不必穿过工具**。帧是命令行，所以 200 KB 的 bundle 得由调用方逐字节吐出来——这是唯一无法扩展的一步。浏览器自己去取就行：在会话自己的网络上把它 serve 出来，再往页面里挂一个指向该 URL 的 `<script>`：`open <session> --argv python3 -m http.server 8123` 起服务，`Runtime.evaluate` 追加一个 `document.createElement('script')`。只有 URL 穿过工具，而 127.0.0.1 是浏览器自己的回环——文件根本不必离开它所在的那台机器。整个过程只用已有的动词：那个"服务器"是一个普通 pipe 通道，注入是一条普通 CDP 方法。原始 CDP 没有 `addScriptTag`（那是 Puppeteer 的助手），所以帧自己建元素。
  - **unicode 转义还原成字符**。Chrome 把每个非 ASCII 都写成 `\uXXXX`，一路透传的结果是中文标题以转义形式到达调用方——两倍 token，且要人在脑子里解码。帧在出口做一次解码（其它转义、`\\u`、孤立代理项原样保留）。
  - **协议取自浏览器自己**：`get <session> cdp:1 protocol [Domain]` 读 `/json/protocol`（与 socket 走同一条 SSH 链路），不再有第二份会漂移的方法表。
  - 一次性形式 `call <session> cdp@<targetId> '<frame>'`（attach → call → detach，已有会话则复用而不拆掉；已附着的目标也可直接写 `cdp:1@<targetId>`）。传输/协议错误现在是**失败回复**（4xx/5xx）而不是 `200` 里裹一个 `{"error":…}`，并针对两种常见陷阱给出下一句该做什么。

- **转发默认值全部改为 loopback**。`remote`（`ssh -R`）的 `--local-host` 默认从 `0.0.0.0` 改为 `127.0.0.1`，与 `local`/`dynamic` 的 `--bind-host` 一致：端口是经认证隧道的出口，发布到网络是一个决定，不是缺省行为。测试与示例里的 Chrome 调试端口也固定 `--remote-debugging-address=127.0.0.1`——裸的 `--remote-debugging-port` 会让 Chrome 监听所有网卡，在 Windows 上每次跑测试都弹一次防火墙确认框。
## v0.2.8-rc.3 — 2026-10-21

- **构建工具链升到 Go 1.27，纳入 crypto/x509 中间证书 denylist（GO-2026-6809 / CVE-2026-111943）**。此前 `go.mod`、CI 与 Dockerfile 全部钉在 Go 1.25，而 1.25 已停止维护、永远不会带这个修复：连接 HTTPS/WSS 的远程 MCP server 时，若对端证书链途经已被吊销的中间证书且系统信任库未更新，未修补的 `x509.Certificate.Verify` 会放行。仓库没有自定义 TLS 验证（全走标准库默认路径），所以修复就是工具链：`go.mod` 最低版本提到 `go 1.27.3`（`go install` 构建随之强制带修复），CI 与 Docker 镜像跟到 1.27，本次发布起的预编译二进制都带 denylist。


- **底部会话栏列出的是会话，不再是窗口**。它原来只遍历 `allShellWins()`，于是底栏只认识「这个页面自己打开过的窗口」：MCP 的 `pty` / `session_start`、`POST /api/sessions`、以及「窗口关了但会话还在跑」这三种会话全都不在栏里——服务端一直在广播完整的 snapshot，是前端把列表建在了 DOM 上。现在 `dockEntries()` 取「所有打开窗口 ∪ snapshot 里运行中的会话」，以会话为键（`sess:<id>`；占位窗口与扩展状态卡仍是 `win:<id>`），所以关掉窗口标签不会消失，勾选也跟着会话走。没有窗口的会话以虚线上边框绘制，点一下即开终端（`focusSessionWindow`）；中键仍只丢窗口、不动会话。归档会话留在右列，扩展自己的连接留在扩展列——与两张卡片的 `isHiddenSession` 同一条规则。关闭对话框的计数与动作现在用同一个谓词（`entries`），连接中的窗口不再被排除在「要停止几个会话」之外。

- **测试里那些「说现在的行为是 X」的注释，全部对回了代码**。`index.html`、`workspace.css`、`shell-windows.js` 里四处注释还写着「dock 每个标签对应一个打开的窗口」「用户工作的会话就是打开的窗口」，正是它们让这次的问题在文档上看起来已经修好了。这类句子要么有测试顶着，要么不该存在。

- **`between()` 失败时不再只说「找不到」**。`marker` 缺失时列出同类幸存行（改名的函数一眼可见），`terminator` 缺失时打印 marker 之后的前 40 行——最常见的成因是闭包缩进不是 `\n}\n`，看到的缩进就是修法。

- **`dockCloseEntries` 换成行为探针**。原来那三条断言是 `strings.Contains(fn, "count: entries.length")` 之类：改名即崩，撒谎即过。现在在 node 里真跑一遍关闭流程，回头读对话框的措辞、destructive 标记、实际 POST 的 id 与真正被丢掉的窗口，覆盖四种条目（有窗口会话 / 无窗口会话 / 扩展状态卡 / 连接中窗口）。验证过它抓得住历史 bug：把 `_placeholder` 重新加回计数谓词，`danger` 断言立刻红。

- **initialize instructions 从 2586 B 降到 1231 B**。它原来是 12 条规则，把命令空间、TERM/1 回复格式、窗口参数语义、close/rm 生命周期、fwd/profile 语法全写了一遍——而这些都是模型一动手就能发现的：指令表在 `help` 里，参数语义在每个参数的 schema `Desc` 里，回复格式在回复自带的 Header 里。真正不能靠“边做边学”的只有四件事：只有一个工具、句柄不可猜、越过人的边界是不可逆的、被 held 的调用不能重试。现在只留这四条，其余靠渐进展开。这不是单纯的“变短”：很多客户端把它注入**每一轮** system prompt，所以重点是每条规则都在每一轮重复付费；删掉的七条在它们真正被用到的时刻都有更详细的解释。同一条约束的反方向仍然被锁着：`TestTokenBudgetGuard` 把上限从 2600 B 收到 1600 B（此前的数字只是当时文件大小的快照，几乎没有余量），`docs_test.go` 则盯着四条硬边界不许被挤掉。

- **不再提供 MCP resources**。工具的公开面只有一个 `term`，而它的参数是一条命令行；这条命令行能描述自己：空 `cmd` 返回引导，`help` 返回全部指令表，`help <directive>` 返回单条用法与坑。所以一个走 MCP 的客户端没有任何理由去读 REST 端点表——它发 `pty internal`，不调 `POST /api/sessions`。`api.md` 本身还在，还在 `GET /api.md` 上，因为它是**传输层**唯一的手写参考（端点、请求体、cursor 语义、认证），这部分 `help` 盖不到；直接写脚本的调用方 curl 那个 URL 即可。把同一批字节再经过 `resources/read` 发一遍没有多买到什么，却多一个 capability 声明和四个钩子要维护。现在初始化不再声答应 `resources`，`resources/list` 由协议层直接拒绕（而不是回一个空列表——“空列表”意思是这个服务器没有文档，“拒绕”意思是它不做 resources）；`learn-api` prompt 保留，因为一个还不知道 `cmd` 就是全部表面的 agent 不会想到去发它。

- **`vars`：把无法写进命令行的数据当成数据送进去**。一个调用方要发一个带换行、引号、分号或回车的载荷，此前没有任何办法：写进 `cmd` 的每一个字符都会被 shell 重新解释，转义则是在赌哪一层先解码。`term` 现在接受 `vars` 字典，`cmd` 里的 `$FOO` / `${FOO}` 在 **AST 解析期**按变量名替换成 `vars["FOO"]`，替换值按 shell 字面量引用（单引号包裹，内含单引号按 `'\''` 转义；双引号内的展开按双引号上下文转义），所以值里的任何字节都到不了语法层。替换是**节点替换**而不是重新解析：参数展开节点的字节区间被换掉，`cmd` 其余字节原位不动，payload 仍然是调用方所写源码的切片。`vars` 里有而 `cmd` 里没用的键不算错；`cmd` 里用了而 `vars` 没定义的变量是 **400**，点名是哪个变量——留给 shell 展开就等于两个输入静默各说各话。叫 `vars` 而不是 `env` 是因为它不是进程环境：没有东西被导出给子进程，没被 `cmd` 提到的键被忽略，而没定义的 `$NAME` 是错误而不是空串——读过 `env` 就会以为那三处行为都反过来。

- **裸控制字节默认拒绝，`allow_escapes` 是明确的放行**。`run h:1 echo a<CR>NoSuch` 在 shell 眼里是四个词的一条命令，在终端眼里 CR 是「回车提交」：一次调用跑了两条命令，却只为一条回 200。Ctrl-C / Ctrl-D / Ctrl-Z / NUL / ESC 同理。现在 `cmd` 里**引号外**的控制字节（C0，`\t` 与空格除外）默认回 400，错误里同时给出两条出路：`allow_escapes: true`，或者用 `vars` 把值当数据送。引号内的控制字节是调用方的字面量，照常放行。
- **句柄只有一个形式，通道与容器不再有歧义（破坏性）**。通道句柄现在永远是 `<session>:<index>`（`pty internal` 也返回 `abc:1` 而不是裸 `abc`），而裸 session id 是容器。`run` / `type` / `key` / `read` / `resize` / `reader` / `watch` / `span` 这些操作**通道**的指令只接受通道形，传裸 session id 在**解析期**就回 400 并附 usage，不再回退到 primary shell。之前正是这个回退让 `close <session> --force` 变成静默 no-op（#132），也让 `run <session>` 在多通道会话上默默猜一个；`span <session>` 同样在读 primary 通道的记录。`shell_id` 退回内部实现：磁盘目录、SSH channel、日志、审阅队列仍按它索引，但它不再是调用方看得到的第二种写法。

- **序号是稳定身份，不会漂移**。`nextShellIndex` 只增不减且在 `shellStateMu` 内递增，**关闭的通道序号永不复用**（`TestChannelIndexIsMonotonicAndNeverReused`），重启时从 manifest 的 `maxShellIndex` 续接（`TestChannelIndexSurvivesRestart`）。所以 `sid:N` 在整个会话生命周期内指向唯一一个通道：通道关闭后它指向一个 exited 通道，绝不会指向后来新建的那个。

- **`close` 按意图路由，不再靠“能不能解析成 shell”猜（#132）**。带了 `--force` 或 `--grace`，或者目标是一个会话而不是它的某个通道，就走 `session_terminate`；其余走 `shell_close`。目标既不是会话也不是通道时是这个类别的第三处静默：以前也回 204，现在回 `session_not_found` 的 404。

- **flag 值不再被静默改写（#131 P0-1）**。`--data` 这类取值走的是 `mvdan.cc/sh` 的字面量，而那个字面量不是调用方所写字节的副本：双引号里只有 `*syntax.Lit` 被拷贝，其余部分直接消失，于是 `--data "A`core`B"` 写成 `AB`、`--data "$HOME/x"` 写成 `/x`；单引号与双引号里的 CRLF 丢掉 CR；`$B` 被改写成 `${B}`、`$((1+2))` 被改成 `…`。现在按 part 取源码切片并递归，只去掉引号本身。payload 一直是整片切出来的，所以 `run` 从未受影响 —— 这也是为什么只有 flag 值需要修。顺带把 `help file` 写明：`--data` 会按 `--mode` 解码（`text` 下 `\n` 是换行），要二进制请用 `hex` 或 `--local-path`。

- **`cmd` 不是字符串时是 400，不再退化成引导页（#131 P0-3）**。旧读取器对任何不合用的 `cmd` 都返回 `""`，而 `""` 正是引导页 —— 于是桥接层把参数弄坏的那次调用，回的是一个像成功一样的、描述整套协议的回复，没有任何地方说命令丢了。absent / null / 字符串以外的三态现在分开判定，两个入口（MCP 与 `POST /api/term`）读同一处。

- **数字 flag 与窗口参数不再有「猜一个默认值」的兜底**。`flagNumber` 解析失败曾返回 0，而 0 在几乎所有落点都是合法值：`resize abc xyz` 变成 24x80 的一次真实 resize 并回 204，`--tail abc` 变成「没有 tail」，`--grace abc` 变成「没有 grace」，`--port abc` 变成端口 0。现在解析失败按 flag 名回 400，`resize` 的零/负尺寸同样拒绝。窗口参数（`timeout` / `*_limit` / 三个 `on_*_overflow`）同理：absent 取声明的默认值，写了但类型不对或越界是 400，边界只在 `termArgDecls` 声明一次并向 schema、解析器、`docs/api.md` 三处同时生效。

- **flag 的三态（缺席 / 写了没值 / 显式空值）不再被压成两态**。`--remote-path` 没写值时，此前和 `--remote-path ''` 一样到达处理器，读者无法区分「调用方想要一个空值」和「值在引号或续行里掉了」，两种情况只能猜；`--data ''` 也因同一处被当成未设置，于是连空文件都写不出来。现在 `--name` 无值是 `flag_needs_value` 400 并点名该 flag，显式空值照常传递。

- **`Server` 可以对并发的 `Term` 调用安全并发**。`s.currentReply` 是每次调用赋值的共享字段（用于 learn_mode 去重），两个调用会互相覆盖对方的记账；它同时也是多余的——`runStatements` 本来就为每条语句附加 usage。字段删掉后累计器是局部值。`alias` 表原本是一张裸 map，`alias x …` 与任何解析并发就是 map 读写竞态，现在有一把 RWMutex。

- **`X-Termcp-Text` 不再静默丢掉 `\r`**。同一个字段在 JSON body 与这个 header 里曾渲染出两个不同的字符串（`Path` 里的 CR 在 body 里保留、在 header 里消失），读 header 的调用方拿到一个不存在的路径而没有任何提示。现在 `\r` 与 `\n` 一样转义，两个投影逐字节一致。

- **`help type` 有了自己的说明**。`type` 有意不回车，于是 `type h make` 之后接 `run h test` 会在 shell 命令行上留下 `maketest` —— 两条指令看起来可以互换，实际不能。这一页现在明说这一点，并给出「type 配 key enter」或「直接用 run」的写法。

- **本地转发可以绑定非回环地址（`--bind-host`）**。`-L` / `-D` 此前把监听地址写死成 `127.0.0.1`，而 `--local-host` 这个 flag 从语法到文档都说支持覆盖、实际没有任何一个 local/dynamic 调用点读它——设了也照旧只绑回环。现在监听地址有自己的名字（`bind_host`，`--bind-host`），与 `-R` 的 `local_host`（目标机器绑哪里）分开：`0.0.0.0` 或 `*` 表示发布到本机所有接口。默认仍是回环，因为转发承载的是一条已认证的隧道。扩展模板同理，`bind_host` 是新字段，写在 local/dynamic 声明上的旧 `local_host` 按原意生效而不是继续被忽略。

- **`-D`（SOCKS5）拒绝非回环绑定**。这套 SOCKS5 握手不带认证（与 `ssh -D` 一致），绑到别的接口就等于给能连上它的人一个开放代理。要发布一个具体服务请用 `-L`：它承载一个固定目标，而不是「随便拨」。

- **审阅提示会说出转发绑在哪**。此前 local 分支渲染成 `open local forward :8080 -> …`（冒号前是空的，因为地址恒为回环），把「只在本机」和「开给整个网段」显示成同一句话。现在地址一定出现，非回环还附一句「reachable from the network」。

- **内置回环上的 `-R` 现在能用**。`charmbracelet/ssh` 自带 `ForwardedTCPHandler`，但默认不装进 `RequestHandlers`，且 `ReversePortForwardingCallback` 为 nil 时拒绝一切——两道门都没开，客户端拿到的是 `tcpip-forward request denied by peer`，而文档把这句解释成目标的 GatewayPorts 策略。现在装配好，绑定地址不做限制——能发这条请求的只有 termcp 自己（内置 sshd 只有 `Server.Dial` 这一个入口，生产代码仅一处调用），所以是否允许发布到网络由 `forward.open` 的审阅环节决定，那里看得见地址。顺带修掉 `-R` 把请求值当 `ListenAddr` 上报的 bug：目标 sshd 答复的真实端口此前被丢弃，`local_port 0` 时报告的是一个拨不通的 `:0`。

- **内置回环握手快了一倍**。临时主机密钥从 RSA-2048 换成 ed25519（客户端必须验 KEX 签名，RSA 约 845µs、ed25519 约 59µs）：每连接 1.55ms → 0.72ms，进程启动的密钥生成 22.7ms → 0.6ms。密钥每次进程启动重新生成、从不用于校验任何东西，RSA 的长度在这里只买成本。

- **`0` 和「没传」不再共用一个值**。窗口参数、`file` 的 `--offset`、`read` 的 `--tail`、`watch` 的 `--for`、profile 的端口和超时、HTTP 上传的 `?offset=` 全部改成可空整数：写入 `--offset 0` 此前触发 `O_TRUNC` 把文件清空，`--tail 0` 返回整个缓冲区，`watch --for 0` 静默退回 3 秒。现在 `null` 表示未指定、显式 `0` 就是零，两者在类型上分开。

- **`file` 的三个破坏性行为与两个误报**。`truncate` 缺 `--size` 时按 0 执行，静默清空文件并返回 200 —— 现在必须显式给出，`--size 0` 仍是清空的写法。读目录返回 500 并带出 `sftp: "...is a directory"` 的协议原文，现在在 `Stat` 之后立即拒绝并建议改用 `stat`。`mode=file` 曾输出 `data: ""`，看起来像被截断的正文而不是「没有内联正文」，现在该字段缺席；`mode=text` 曾把每个非 ASCII 字符转义成 `\xe4\xb8\xad`，现在按 rune 解码，只转义非法字节。

- **内部 profile 上的 `realpath` 在 Windows 上解不开符号链接**。SFTP 的线上形式是 POSIX 形状，`pkg/sftp` 于是把 `C:\dir\file` 规范化成 `/C:/dir/file`；`filepath.EvalSymlinks` 读不了这个形状——前导斜杠让它成为当前卷上的一个根路径，调用失败，链接被原样报回。也就是说这个指令在 Windows 上一直是它本该修掉的那个 bug 本身。现在解析前去掉盘符前缀的斜杠，解析后把线上形状放回去，回复格式在三个平台上一致。

- **`profile` 和 `ext` 的位置参数形式从来没成功过**。两者的第一个词可以是 action，所以名字随写法在 `Args[0]` / `Args[1]` 之间移动，而代码只认后一种：`profile <name> --action edit`、`ext <name> --action update`、`ext <name> --action retry` 一律回 `name is required`。现在 action 词被消费掉，两种写法的名字都落在同一处。同一处还修好了 `profile --action copy`（指令层发 `--source`、处理器读 `source_name`，两个名字从未对齐，这个子命令一次都没成功过）和删除不存在的 profile 返回 200 的问题。

- **`on_bytes_overflow` / `on_lines_overflow` 的 `fold` 从未生效**。判据是 `len(body) > limit`，而处理器此前已按同一限额截断过，这个比较为假是构造出来的 —— `fold` 与 `truncate` 行为完全相同。现在按处理器报告的「窗口在流结束前就用完」判定。

- **`--for 0` 会被三层依次退回 3 秒**。监听规则的静默秒数用 `int` 承载，`nil` 与 `0` 不可分，于是唯一表达「不要等」的值被当成「你没说」。现在注册与派发两层都不再做默认值兜底，注册回复会回显规则实际采用的秒数。

- **`cdp` / `jrpc` 的 `recv` 在空等一次之后永久失效**。读超时用的是 socket 上的读截止时间，而 `gorilla/websocket` 把首次读错误永久缓存在 `Conn.readErr` 里、全生命周期不清空：一次窗口过期之后，后面每次读取都直接返回那个缓存的超时、不碰 socket。症状是数据已经到达而对端仍被告知「窗口内没有数据帧」，且返回时间是 0.03ms 而不是等满窗口。现在 socket 由一条常驻协程读取且不设读截止时间，等待发生在 channel 上；写仍然保留截止时间，因为写错误只影响那一次写。

- **`recv` 配不上 `send`**。`recv` 走的是「只看事件、跳过应答」的读取路径，而 `send` 的回答带 id，会被归进另一个只有 `Recv` 读的缓冲，于是这一对从来没有配上过。现在 `recv` 先取缓冲、再等 socket。

- **进程内不再有互斥锁**。`jrpc` 的帧通道改为单槽信号量加 `atomic`，因为它的每个操作都会等待，而「持锁等待」正是 `Close` 拿不到锁、等待者释放不了锁的那个死锁——一次关闭要等到调用方窗口过期才生效。

- **别名循环不再报「未知指令」**。`alias a b` 加 `alias b a` 之后执行 `a`，回的是 `unknown directive: a`，把人引向一个并不存在的拼写错误。现在回 `alias_cycle` 并打印整条链。同一处：`mcp send` 接受任意非 JSON 文本并回 202「sent」（`cdp send` 对同一个词回 400），现在发送前校验。

## v0.2.8-rc.2 — 2026-10-19

### 变更

- **MCP 工具面收成一个入口 `term`（#117）**。`tools/list` 从 32 个工具、约 22–25 KB 变成**一个**工具、约 2.0 KB，且此后不再随能力增长：新增一种操作是在命令空间里加一条指令，不是在工具清单里加一行。`cmd` 非必填，空调用返回引导——用法摘要、开工必需的 10 条指令、以及「`help` 列出全部 23 条」的指路（实测 2187 → 953 字节：读它的调用方还没决定要做什么，18 条用不上的能力不该每轮付费，但完全不说就等于让文件、转发、扩展不可见）。`cmd` 之外是十个具名参数（`timeout` / `bytes_limit` / `lines_limit` / `total_bytes_limit` / 三个 `on_*_overflow` / `pipe_to` / `learn_mode` / `structured_only`），语义全部由同一张表生成。32 个特化工具与 `--mcp-defer-tools` 一类的开关一并删除，白名单、命名空间、审阅门控、路径范围现在问同一张能力表，「同一操作经 `term`、经 REST、经 WebSocket 产生相同状态」因此不是靠自律而是判定只有一处。同一批新增的指令还有 `alias`（运行时别名，重启即失）与 `mcp`（把任意第三方 MCP server 当成一条通道驱动）。

- **命令语法是 shell 风味的一行，但只解析不求值**。用 `mvdan.cc/sh/v3/syntax` 解析 `run a1f3:1 ls -la`，payload 按源码切片取出，所以 `$HOME` / `$(cmd)` / `'a'"b"'c'` 逐字节原样进入 shell；`;` 分隔多条指令（一条一个 slot），`&&` / `|` 留在 payload 里（那是一条命令），逗号目标是一整个词即一次批量。

- **返回值是 HTTP 风味的信封，窗口保护变成默认值**。`TERM/1 <code> <reason>` 状态行加只出现有意义的头部，同一份值另有键集一一对应的 JSON 投影；`Content-Range` 用 RFC 9110 形式且 `end` 包含在内，所以 `end+1` 就是下一次的游标，被 `total_bytes_limit` 截断时两者一起改写。三个窗口轴（字节 / 行 / 总量）对**每一个**指令生效，包括 `ps`、`info` 这类生成式回复——历史上只有 `shell_output` 有上限，其余 31 个工具的返回值没有任何体积限制。

### 新增

- **`term` 可以用纯 HTTP 调，不必是 MCP 客户端**。`POST /api/term` 的请求体就是工具的参数字典，回复是对应的 JSON 投影，渲染好的文本形态放在 `X-Termcp-Text` 头里，所以 `curl -f` 的退出码回答的是「这条请求成不成」。新增 `structured_only`（默认 `false`）让只渲染 `structuredContent` 的客户端不必再收一份等长的文本投影：真实 MCP 线上 `help` 3397 → 1741 字节、`read --tail 400` 2141 → 1114 字节。

- **出错即教学**。任何 `400` 都带 `Usage`（未知指令带整张指令表），因为出错正是调用方不知道形状的时刻；`learn_mode=true` 另把命中的指令用法附在 slot 上。批量里一条写错则**整批不执行**（解析先于所有语句，半跑的批量会报成部分成功），回复说明「前面解析成功的 N 条也没跑」，单条语句写错时不说这句。

- **调用方命名空间**。MCP 请求带 `X-Termcp-Namespace` 头，这个调用方就只看得见自己建的会话，按 id 驱动别人的会话是 `forbidden` 而不是「找不到」。列表可见（`ns.Listable`）与按 id 可达（`ns.Reachable`）是两道判定，只过滤列表是一层帘子——从日志或上一轮对话里拿到的 id 就能掀开。未声明命名空间等于实例所有者，行为不变。

- **配置导出可以设密码（#108）**。`GET /api/connections/batch` 带 `X-Termcp-Password` 头就导出一份加密文件（AES-256-GCM）；密码放**头**而不是 query，因为 URL 会进 shell history、代理日志和浏览器历史。不带这个头仍是原来那份明文 TOML，旧脚本与旧导出文件不受影响。

- **扩展可以直接接一个 HTTP MCP 端点，不另外起进程**。`kind=mcp` 的模板可以给 `url`（可选 `headers`）而不是 `command`/`args`：termcp 自己的桥跑在会话那条 pipe 通道上把行协议转发过去，所以目标主机上不需要第二个二进制、也不需要 PATH 里有 termcp，凭据不用写进命令行。为此内置 SSH server 支持注册「在自己进程里服务」的命令，桥是第一个用户。

- **审阅模式可以只挡一部分操作（#75）**。`{"enabled": true, "scopes": ["file_write","file_delete"]}` 只挡点名的 kind，没点到的一律放行，不写就等于全部（与今天相同）。两处决定了它可不可信：拼错的名字是错误而不是被静默丢掉，以及范围外的东西必须真的穿过——只挡文件的会话要能开端口转发。

- **能看见 agent 在什么时候对哪个会话做了什么（#110）**。新增 `GET /api/activity`：跨所有会话的最近动作，每行带会话名、shell、毫秒时间、谁做的（`ai`/`human`/`system`）和输出在日志里的字节偏移。数据本来就在每个 shell 的 `log.jsonl` 里，此前只能一个终端一个终端地看；输出片段刻意不进这个信息流，一个 `find` 就能刷几千行。

- **一条命令可以同时发给一批 shell（#80）**。`shell_input` / `shell_key` 的 `shell_id` 接受逗号分隔的列表，每项独立尝试（一台失效不挡住其余），回包是 `{results:[…]}`。**单个 id 的回包形状完全不变**，所以只对一个 shell 输入的调用方不用改代码。

- **页面上能看到谁连上来了（#99），也会提示有新版本（#106）**。顶栏新增「连接者」下拉，分两栏列出驱动会话的 MCP 客户端与看着页面的浏览器标签页——两者是不同传输、不同生命周期，所以分成两种行而不是塞进一个一半字段为空的形状。同一个顶栏读一次 GitHub release 列表，当前构建比最新正式版旧时挂一个胶囊；`dev-<sha>` 这类非 tag 构建在版本序里没有位置，一声不吭，预发布版按它对应的正式版处理。

- **`notify_user` 现在会响，系统通知也真的能弹出来（#94）**。声音和通知权限只在**用户手势**里才被浏览器允许，而通知是从 WebSocket 推过来的，于是权限申请被静默忽略、音频通道一直是 `suspended`。现在页面在第一次点击或按键时申请一次权限，并当场打开音频通道。

- **终端里叠在一起的颜色不再看不见字**。十六个 ANSI 色里有八个直接取自 UI 的语义色，浅色主题下 `ls` 给「其他人可写目录」的 `34;42` 两个槽正好同色，对比度 1.00——字就在自己的背景里。现在打开 xterm 的 `minimumContrastRatio`（默认 4.5，WCAG AA 下限），由它在渲染时只移动文字色的明度，16 色、256 色立方与真彩色一律适用；主题可以在 `theme.json` 里自己定。

- **下载 URL 可以指定响应 header**。`file_urls` 新增 `response_headers`，它被拼进返回的 `download_url` 的 query，所以**谁打开这个链接都会带上它**——curl、浏览器、转发给别人的链接，不需要另外约定一个通道传 header。名字不是合法 HTTP token 或值里带换行会 400。

### 修复

- **`ext` 的三个 flag 说了却不做**。`--args` 被逗号强拆，于是 argv 里带逗号的参数无法表达；`--headers` 与 `--forwards` 在解析器白名单里，却没有任何一处把它们读进 tool call——调用方看到 create 成功，header 从没发出去，隧道从没声明。现在 `--args` 走 `--argv` 同一套 shell 引用规则并取本行剩余，另外两个按 JSON 解析。`extensions` 也作为 `ext` 的同义词，因为调用方在读 help 之前先想到的是工具自己的名字。
- **三处准入判定其实没有拦住东西**。`callTool` 只看 transport error 不看 `res.IsError`，于是命名空间与模板白名单的拒绝被渲染成 `204`/`200`——命令**没有执行**，调用方却被告知执行了；`term` 把目标藏在 `cmd` 里，而外层闸门从 `shell_id`/`session_id` 反推会话，于是放行一切；批量 `shell_id` 被按**整串**解析，`GetChildShell("a,b")` 什么也找不到，而「找不到会话」在守卫里正是「无需拦截」的意思。现在拒绝在源头转成失败，`term` 在派发前对每条语句做命名空间可达性检查，两个批量参数都先拆开再逐项过两道闸。

- **`help run` 不说 pty 没有「命令结束」信号**。pipe 通道的进程是本服务启动的，退出可观测，`run` 随之返回；pty 里跑的是 shell 的子进程，终端不报告「里面那条命令结束了」，所以 `run` 在 pty 上是**采样**——空的回复只证明窗口内没有字节到达，不证明命令没输出。而直觉反应是补一次 `read`，那恰好是唯一没用的动作（`read` 是消耗型游标）。`help run` 现在写明这件事，并指出需要完整输出时用 `pipe --argv`，它的退出可观测。

- **一批表示与交互修复**。多 slot 的 `structuredContent` 改为 `{"slots":[…]}`（客户端要求顶层是对象，裸数组会让整条回复被丢弃）；生成式回复也遵守 `bytes_limit=0` 与 `lines_limit`；`Content-Range` 在被总量上限截断后不再声称已不携带的字节；子通道先排空缓冲再发布 `exited`（否则「看到 exited 立刻读」会读到 `*/0`）；`pipe --argv` 消费整行剩余并按 shell 引用规则分词（此前 `--argv echo hello` 只跑了 `echo`）；`watch` 省掉 `--channel` 按客户端能力选而不是报错；`info 'a1f3:1'` 这类带引号的目标不再静默变成空串；窗口参数的默认值、范围与说明收成 `internal/mcp/term_args.go` 一张表，`tools/list` 的 schema 与 `docs/api.md` 的表格都从它生成（`structured_only` 曾上了 schema 却漏进文档）。连接者面板此前打开是空的、计数把自己算进去、同秒接入时排序随机，窄屏下按钮并成图标，赛博朋克主题还有一份陈旧的分叉 `base.css` 盖住了新样式。

- **面向调用方的说明只剩一份**。`docs/mcp-tools.md`、`internal/webui/assets/SKILL.md`、`internal/webui/assets/extensions.md` 三份文档删除，因为它们教的是一个**能自己回答自己**的接口：`term()` 空调用给指令表、`help <directive>` 给形状与陷阱、`ext list` 给现有扩展。真正不可推导的事实搬进了代码而不是留在文件里——扩展的握手与终态语义进 `help ext`，`docs/api.md` 保留为**传输层**参考并在开头写明「只在基于它构建时才需要读」。

## v0.2.8-rc.1 — 2026-10-15

### 新增

- **扩展（extensions）：交给 Agent 的固定会话，能力被模板裁剪到白名单以内**。一份扩展就是一份 TOML 模板，Termcp 按它把会话保持在线 —— `kind` 给预设（`mcp` 用 pipe shell 跑一个 stdio MCP server，`skill` 是只能读远端文件的窗口，`prompt` 是带说明的交互终端），`allow` 是这份会话允许调用的工具白名单，模板里声明的转发随会话建立与拆除。**同一主机、同一份白名单的多个扩展共用一个连接**，各在自己的频道里工作：会话只能有一个白名单，所以只有允许面完全相同的扩展才共享，谁也无法借共享的连接摸到别人的路径。协调器负责保活，失败按 2s/5s/15s 退避重试三次后停下，并记下失败的阶段与进程最后的输出；改模板、面板的重试键或 `extension(action=retry)` 都会把预算还回来。Agent 用 `extension` 工具驱动（`list` 给出 `session_id`/`shell_id`），**扩展会话不出现在 `session_list` 里**，也不该被终止或删除。Web UI 侧栏多了一列：卡片报告状态、共享的连接与失败历史，齿轮打开模板原文（与导出、导入是同一份文件），点卡片开一扇只读的状态窗口，与终端窗口同一套外壳。这是它的第一个版本，值得先在真实用途上试。

- **终端输出可以按行、按流读了**。`shell_output` 新增 `from_line`（按 1 起算的绝对行号读取，活会话与已归档会话一致）和 `stream=o|e`（只看 stdout 或 stderr；pty 在源头就合并了两者，所以 pty 的记录按设计没有分流），每次读取都返回 `raw_bytes`/`returned_bytes`/`partial_tail_bytes`，游标一律按 `end_offset` 前进而不是 `bytes_returned`。`message` 的区段带上 `from_line`/`to_line`，`shell_input` 返回这次提交落在哪一行，`shell_open` 接受 `args`。REST 侧对应 `GET /api/shells/{id}/lines`，与 MCP 走同一条读取路径。

- **Matrix 主题**：荧光绿像素风，自带字体与背景图。

### 修复

- **主题默认跟随系统**：没存过选择的浏览器此前一律先看到浅色，深色系统每次打开都被闪一页。现在默认是 `auto`，按 `prefers-color-scheme` 解析，系统换肤时页面当场跟上；选具体主题仍然固定下来，系统配色不再影响它。

- **主机卡不再推断「在线 / 离线」**：那个词是从会话列表推出来的，而列表保留归档 —— 一个被有意归档的会话会让卡片宣称这台机器断线，扩展自己的连接（它带的是同一个 profile 名）又会让一台没有任何用户会话的机器显示「在线」。现在卡片只报事实：名字、协议、地址，以及上面有几个会话。

- **顶栏的语言与主题菜单不再被终端盖住**：菜单是 `.app-header` 的子元素，而顶栏自己是个 stacking context，菜单的 z-index 只在顶栏内部排序，于是打开的菜单正好落在终端层底下。改为在菜单打开时抬高顶栏本身 —— 子元素赢不过自己的 stacking context。

- **平铺的终端恢复了玻璃效果**：平铺层 `.pane-workspace` 自己带了 `backdrop-filter`，而它是所有平铺终端的祖先；一个 backdrop-filter 元素会成为后代的后景根，于是每个面板都取不到它本该透出的页面（Chromium 只解析第一个，其余画成纯色）。去掉这一层 filter，分离交给它本来就有的 72% 底色。

- **会话标签的选中态与窗口可见性一致**：隐藏所有窗口时标签栏仍会挑一个窗口当「当前」，被隐藏的窗口也仍参与 z-index 竞争。现在隐藏态不选任何标签，点标签直接抬升它自己那扇窗口。

在隐藏态不选任何标签，点标签直接抬升它自己那扇窗口。

## v0.2.7 — 2026-10-09

### 新增

- **主题有了「自动」：跟随系统配色，系统切换时页面当场跟上**。此前主题选择只有具体值，而 `<link>` 上写死的是 `default-light`，于是**没存过任何选择的浏览器一律先看到浅色** —— 深色系统的用户每次打开都被闪一页浅色，然后还得自己去菜单里挑一次。现在选择可以是 `auto`（菜单第一项，也是新浏览器的默认），它按 `prefers-color-scheme` 解析成 `default-dark` / `default-light`，系统配色一变就重新解析并换肤，不用刷新。选具体主题则照旧固定下来，系统配色不再影响它 —— 跟随是「你没说」时的行为，不是你说了之后还能翻盘的第二权威。

  **选择与解析结果是两个值**，这是整件事的关键：`termcp.theme` 存的是 `auto` 这个词，不是它当时解析出的主题 id。存解析结果等于把「跟随系统」偷偷变成「停在当时那一套」—— 日落换肤、定时深色都不再发生，而用户以为自己开着自动。同理，`data-theme`、`<link>` 的 URL 和资源目录只接受解析后的具体 id（没有 `themes/auto/` 这个目录，把 `auto` 写进 URL 会 404 并掉成无样式页面），菜单触发器上显示的却是**选择**：写着「自动」才对，写解析结果会让人以为自动被手动覆盖了。

  两半必须都成立，而它们跑在不同时刻：`theme-boot.js` 在 `<head>` 里、首次绘制之前解析（这是它必须独立于 `theme.js` 存在的原因，也是「第一版只写在 `:root`」那类错误的反面 —— 主题错了就是整页闪错色），`theme.js` 接管之后的一切，包括**页面开着时系统换肤**这个让自动名副其实的情形。只做前一半，页面重载后正确、两次之间错误，用户管这叫「自动没用」。监听器放在引擎的接线区而不是 `initThemeControls` 里：跟随系统是主题选择的性质，不是选择器控件的性质，页面只加载 `theme.js` 时也该生效。

  测试分两半，各自跑真源码。**启动半**（`theme_auto_test.go`）覆盖「没存过 + 系统深色 → 深色」「`auto` → 两向解析」「显式选择在两个方向上压过系统」「URL 只能出现解析后的 id」「没有 matchMedia / localStorage 抛异常也要能启动」「恶意存储值照旧被拒」「具体选择根本不去问系统」；**引擎半**（并入 `theme_switch_test.go` 的 harness，加了按 query 分键的活 `matchMedia`）覆盖「`auto` 存的是词而不是 id」「触发器显示选择」「系统翻转触发换肤并仍是 `auto`」「固定选择在系统翻转时既不换肤也不发起第二次样式加载」。**8 条反事实全部被抓**：启动忽略系统、没存过时默认浅色、URL 用选择拼、存解析结果、没有实时监听、系统覆盖固定选择、触发器显示解析结果、`auto` 解析一次就冻结。其中两条第一版是漏的 —— 「系统覆盖固定选择」的断言当时根本没等到提交就断言，等于白写；「触发器显示解析结果」当时 harness 里没有 `#trigger` 节点，改了实现也无人发现，现在两处都补上了真实断言。文档同步 `docs/cli.md` 与 `docs/design/themes.md`（原文「默认使用 `default-light`」已不成立）。

- **赛博朋克模式下资源栏叫「网络接入仓」**（此前是「连接中枢」）：这个皮肤整页都按接入仓的语气写，`Connections` 不是它的词。**名字落在两个键上**（栏目标题 `nav.nethub` 与展开提示 `nethub.expand`），只改一个会让提示里还留着一个不存在的名字，所以测试按「提示必须包含栏名」把两者钉在一起，而不是各断言一次。

- **正在拨号的连接会作为一张卡片出现在「会话」列表里，并且能被全选和批量停止（#79）**：原先「连不上/正在连」只存在于一个浮动窗口里 —— 服务端要等握手成功才注册会话，所以会话列表的每一帧快照里都没有它，会话列表也就画不出它。于是「把正在跑的东西全选然后一起停掉」这个动作天然漏掉了用户最想停的那一个：还在拨号的那个。

  现在 Sessions 列表会为每个占位窗口合成一张卡片：名字是它在拨的 profile，状态灯换成扫描条并写着「连接中」，卡片和真实会话卡片同一套模板（同一栏、同一勾选框、同一批量框架），所以全选会把拨号中的一起选中。合成 id 带 `pending:` 前缀，**刻意不与真实 session id 同域** —— 它必须永远不可能被当成服务端查得到的东西。

  批量动作按类型分流，两半都是现有服务端能力的正确用法：

  - **停止**（新增按钮，只在 Sessions 栏）：真实会话走 `POST /api/sessions/{id}/terminate` —— 断开、进入归档、输出仍可回看，这也是「断开 ≠ 删除」在 UI 上的第一次露出（此前前端只调用过 DELETE，服务端这个端点一直空着）。拨号中的走中止请求，因为终止/删除端点在它身上都会 404，而它本来就靠 `#79` 那条 ctx 取消链路停下来。
  - **删除**（原有按钮）：对真实会话仍然是删除；对拨号中的则取消拨号 —— 它还没有磁盘目录可删，DELETE 会 404，而用户在这一步想要的效果恰好就是「让它停下」。

  卡片上的 `×` 对拨号中的卡片是「取消这个连接」（不弹确认框：用户是在撤销自己刚才的一次点击，没有东西被销毁，而这条动作的全部意义就是立刻停），点卡片本体则把那个正在拨号的窗口抬到前面。

  这次还修掉了一个**第一版就漏掉的触发点**：合成卡片算得对、画得对，但**从来没人画它**。会话列表只在会话帧到达时重绘，而正在拨号的连接永远不产生会话帧 —— 它唯一的存在形式就是那个占位窗口，所以「窗口进/出容器」是它的卡片唯一能被画出来（和被清掉）的时刻，而此前没有任何东西在听这个信号。现在容器自己的 MutationObserver 会同时重绘会话列表（同一个信号也顺带覆盖了平铺模式，因为窗口移入 `pane-grid` 时也会触发容器变更）。

  验证分三层。**行为层**：一个自包含探针驱动**真实的观察器接线**（stub 掉 MutationObserver 但执行真代码），断言容器变更确实调用重绘、并断言在 `sessions.js` 尚未加载时不会抛错（该文件先加载，所以守卫是必需的）；另有 12 项断言用真实 helper 覆盖合成卡片的生成、已完成的拨号会离开列表、按 profile 精确取消、`cancelAll` 计数。**接线层**：三条测试分别钉住「容器观察器必须重绘列表」「停止走 /terminate 而非 DELETE」「删除只把真实 id 发给服务端、拨号中的走取消」「全选读的是合成列表而非原始快照」「归档栏不得出现停止键（那里所有东西都已经停了）」。**反事实**：逐条撤掉修复——观察器不重绘、停止改回 DELETE、全选只读快照、停止不取消拨号、删除把合成 id 发给服务端、渲染不回合成列表、归档也长出停止键 —— **全部被抓**；其中「观察器不重绘」正是用户实际看到的现象（卡片不出现），第一版测试因为自己调用渲染函数而放过了它。

  新样式（连接中扫描条与暂停键）加在 `base.css` / `theme.css`；减少动效的处理按仓库惯例放在 `theme.css` 已有的 `prefers-reduced-motion` 块里（在 `base.css` 新开一个块会插到该文件之前，把 `TestBackdropIsAFixedDropInLayer` 读到的文本换掉）

  停止键与垃圾桶键一样**只在有选择时出现**。这里踩到一个不显眼的坑：按钮上写了 `hidden` 属性，但 `hidden` 只是 UA 的 `[hidden] { display: none }`，任何匹配类的 `display` 声明都能压过它 —— 而 `.icon-btn` 正是 `display: inline-flex`。垃圾桶键此前被一条**只写了 `.batch-trash`** 的规则救回来，同样的属性配到第二个键上就没人救，于是它在常规状态下一直可见。规则已扩到两个键，并补了测试钉住「带 `hidden` 的键必须有规则能压过 `.icon-btn`」（断言的是规则本身，因为 markup 里那个 `hidden` 恰恰是不起作用的东西）。顺带修掉一个死类名：连接中卡片的 sid 槽继承了真实 id 的 hover 下划线与 `cursor: pointer`，那是在承诺一个它给不出的复制动作，现在只保留在可交互那一支。

### 修复

- **批量选择开关「收起比展开快得多」：不是时长不同，是收起方向 78% 的位移在第一帧就跳完了**。这个工具栏开关两个方向的 `transition` 逐字相同（`flex-basis` / `flex-grow` 0.2s），所以原因不在开关自己身上 —— 这也正是它长期没被发现的原因，单看开关的声明找不出任何毛病。

  真正的原因在**伴随键**（`#nethub-sel-invert` 与 `#nethub-open-split`，外加工具栏的 `gap: 6px`）：它们靠 `display: none` 进出流，而 **`display` 不可插值**。按下时它们在第一次样式重算就整块占满 181px+12px，开关只拿得到「它们剩下的空间」，于是从 283px 被挤到 90px —— **193px（78%）是第一帧的瞬跳**，`0.2s` 只作用在剩下的 56px 上，人眼看不到。放开时 `display: none` 一帧内把它们移出流，开关一次拿到整行，249px 全程在动。**这是单边的不连续**：离散翻转只吃掉「伴随键出现」的那个方向，所以两个方向读起来速度完全不同。

  单变量反证：把改好的赛博朋克样式在运行中强制改回 `display: none`（只动这一个变量），收起立刻回到 `283→119.5px` 第一帧跳 164px，而展开方向纹丝不动（仍是 8px）。

  修法是让伴随键**在两个状态都持有长度**，并把这个长度**用同样的 0.2s 过渡**释放/收回；`opacity` 与内联键的 `overflow` 负责零宽时不露出内容，`visibility` 延迟 0.2s 才是真正把它移出 Tab 序列的那一步。工具栏的 `gap: 6px` 同时改成每个键自己的 `margin-left` —— **容器 `gap` 同样不可插值、也不属于任何键的盒子**，只能在第一帧整块出现。改后按帧实测（Edge，1440px，暗色）：两个方向都是 0.2s、**13 帧全程在动**，第一帧瞬跳 0%（收起）/ 3%（展开，就是过渡自身的第一帧）。

  测试（`nethub_animation_test.go`）**不能只问「开关有没有过渡」** —— 坏版本也有，它坏在伴随键上。所以断言的是那个安排：伴随键在折叠态**不得** `display: none`、必须有零长 basis、**必须过渡 flex-basis**，工具栏不得有非零 `gap`，并且 reduce 段**不得**出现这三个类名。四条反事实全部被抓：伴随键退回 `display: none`、持有长度但不过渡、`gap` 回归、reduce 覆盖回归。

  **展开/收起刻意不遵守 `prefers-reduced-motion`**（赛博朋克）。这条是实测后定的，不是遗漏：那个设置是为了去掉「没人要求的动效」（状态灯的脉冲、背景的呼吸），而这个滑动是**对一次点击的应答** —— 开关本身就是打开那一行的控件，减掉它等于连「按到了」这个反馈一起去掉，行变成凭空出现；它还必须和所在面板一致，NetHub 面板自己的收起本来就没被 reduce 覆盖，「面板平滑、按钮瞬切」读起来像按钮坏了，而不是像一条被尊重的偏好。reduce 全开（`Emulation.setEmulatedMedia`）时同一实例实测 **13 帧、281→260→214→…→34，动画照常**。

  **影响面刻意止于赛博朋克**：`default-light` / `default-dark` 复用共享的 `static/css/workspace.css`，**该文件未动** —— 实测这两个主题的开关仍是收起 `283→90px`（78% 瞬跳）、展开 `34→42px`，且在 reduce 下真瞬切。动画和毛玻璃一样，是赛博朋克这个皮肤的性质，不是全站默认。

- **REST 建会话不写 `ssh_config` 会静默连上本机：现在和 MCP 一样直接拒绝**。这是审计「internal 被当成默认值」时挖出来的真实缺陷，不是风格问题。旧行为在 `resolveSSH` 里是一个兜底赋值：`if name == "" { name = "internal" }` —— 于是 `POST /api/sessions` 带 `{}` 或 `{"ssh_config":""}` **都能建出一个 termcp 宿主机上的 shell**，而 `ssh_config` 写错一个字母反而会老实地报 not found。也就是说：**唯一不会报错的那次调用，恰好落在存放着全部凭据的那台机器上**。

  三个方向都证明这不该是默认：

  - **两个 surface 本来就该一致**：MCP 的 `session_start` 从这个功能存在起就拒绝空值（`errMissingSSHConfig`，`invalid_argument`），`mcp/errors.go` 里那段注释把理由写得很清楚 ——「a forgotten ssh_config cannot silently open a shell on the wrong host」。同名的参数在两处行为不同，是个只会往危险方向暴露的缺口。
  - **旧的错误文案自己承认了**：`ssh_config is required when internal profile is disabled` —— 这句话的意思是「没禁用时它就是可选的」，恰恰把「忘了写就连本机」合理化成了方便的默认值。
  - **唯一防线是个启动 flag**：`--no-internal` 没有对应的环境变量，Docker 场景必须手打（文档里三处示范都带着它）。默认值应当倒向「报错」，而不是「给你一台机器」。

  现在 `resolveSSH` 里的兜底换成具名错误 `errSSHConfigRequired`，`400` + `ssh_config is required`，与 MCP 的措辞逐字相同；**「缺失」与「写错」仍然可区分**（拼错的 profile 照旧报 not found 并带上名字）。**这条拒绝与 `--no-internal` 无关**：缺字段的答案是「说清是哪台」，不是「这里有一台」，把两者绑在一起正是旧文案那个错误读法的来源。显式写 `"ssh_config": "internal"` 依旧可用（本次收窄的是默认值，不是拿掉 loopback 能力），`--no-internal` 也保留自己的含义：该 profile 被关闭时显式点名同样拒绝。

  测试 6 条：四种空写法（省略 / 空串 / 全空格 / 空 body）都必须 400 且**不留下会话**、显式 internal 仍 200、`termcp://` 空 locator 不得解析到 loopback、`--no-internal` 下措辞不变且不出现「no-internal」字样、未知 profile 不得被报成缺字段、以及一条**布线断言**（守卫必须留在 `resolveSSH` 这个所有建会话路由的汇聚点上，并且 `name = "internal"` 这个赋值不许再出现）。**5 条反事实全部被抓**，包括原样恢复那个 bug 本身、把拒绝重新绑回 `--no-internal`、把具名错误换成随手写的消息、改掉措辞让两个 surface 重新分叉。文档同步（`docs/api.md` 与其对外副本 `assets/api.md`，`TestSyncedDocsMatchSource` 把关）。

- **没有 GPU 的机器上界面卡成幻灯片：毛玻璃与呼吸背景在软件合成下每帧重算（#93 续）**。上一轮修掉了「帧太密」，这一轮修的是另一半 —— 帧不密了、主线程也闲着，画面还是卡。先证明不是猜的：用 CDP 驱动真实 Edge、跑真实会话（internal + 流式输出），读 CPU profile 与 rAF 帧间隔。**在本机（Intel UHD，GPU 合成开启）测不出卡**：静置 17.6ms/帧、流式输出 54 万字节/秒时仍是 17.5ms/帧、长任务 0 个，profile 里主线程 97% 空闲；把 `backdrop-filter` 全关与全开对比，差值在噪音里（17.66 vs 17.82ms）。也就是说卡的不是 JS、不是输出管线、也不是呼吸动画本身。

  把合成器换成 CPU（无 GPU：远程桌面、虚拟机、关掉硬件加速）后真相出现：流式输出时 **63ms/帧**（1x）、**200ms/帧**（2x），而主线程同样空闲 —— 卡在绘制，不在脚本。逐层拆开量出是**叠加效应**，不是单点：玻璃是主项，呼吸是乘数（呼吸让底下的层每帧变化，于是每个 `backdrop-filter` 每帧重做一次模糊，逐像素成本再乘 dpr²、乘窗口数）。同一台机器上逐个关掉：只关呼吸 51.7ms、只关玻璃 17.6ms、两个都关 17.3ms —— 所以「关呼吸」修不好，**必须把玻璃一起关**。

  修法分两个入口、一个开关（`html.no-glass`，CSS 落在新增的 `noglass.css` 分片、排在 manifest 最后，所以普通选择器就能压过前面各分片的 blur，不必给九处声明都写 `!important`；分片本体在共享资源树里，自带 `app.css` 的主题把它一并继承，只带调色板的主题照旧从共享 manifest 拿到它）：

  - **系统偏好**：`prefers-reduced-transparency: reduce`（Windows「设置 → 个性化 → 颜色 → 透明效果」的映射，实测 Edge 支持）。
  - **渲染器字符串**：启动时问一次 WebGL 的 renderer，命中 `Basic Render Driver`（无显卡驱动的机器/远程会话就是它）、`swiftshader`、`llvmpipe`/`softpipe` 时降级。问浏览器而不是猜 UA，因为 UA 里根本没有这个信息。

  两个入口在 JS 里合成同一个 class（而不是两份 `@media` 里各抄一份值），并且偏好变化时重算一次。降级后软件合成下回到 **16.6ms/帧**（对照：手动把玻璃加回去仍卡在 57.9/189.5ms），GPU 机器一个像素都不变（17.4 vs 17.4ms，`no-glass` 为 false，玻璃照旧）。

  中间踩到一个只有浏览器会告诉你的坑，也是这轮最值得记的一条：**第一版把覆盖只写在 `:root` 上，浏览器里根本没生效** —— 窗口报 `backdrop-filter: none`，却仍在画它那层 `rgba(126,176,232,.08)` 的霜。原因是当时 `theme.css` 把终端那几个玻璃 token **又声明在了 `.shell-windows-container` 等容器上**，而自定义属性是按「声明它的那个元素」解析并继承的，根上的覆盖在终端子树里被遮住了。试过在原子上加 `!important` 也没用（实测：后代自己声明的值照样赢），**唯一能干过它的是在同样的元素上重新声明**，所以当时的覆盖复述了那份选择器列表；最终以像素验收（降级后窗口底色正好是 `--bg-card` = rgb(11,18,32)，开玻璃则是背景图透上来的 rgb(25,37,61)）。

  测试钉住四个性质，每条都被破坏过一次：**顺序**（分片必须在 manifest 最后，否则级联输掉；**每个 manifest 都算**——cyberpunk 自带一份 `app.css`，主题一选中页面加载的就是它，所以分片漏在那里等于那个主题永远不降级）、**覆盖面**（通配符含 `::before/::after`，否则 `body::after` 那层自己跑）、**漏网的声明点**（测试去各分片里遍历「谁声明了这些 token」，不在覆盖列表里就失败 —— 正是这条会抓住上面那个 `:root` 阴影 bug，以及以后新加的半透明面板）、**探针真的被执行**（只定义不调用等于每台慢机器都还是半透明）。探针本身在 node 里跑真源码，覆盖 GPU/系统偏好/Basic Render Driver/SwiftShader/llvmpipe/未知渲染器/拿不到 GL 上下文七种输入。**13 条反事实全部被抓**（移动分片顺序、删掉 blur 归零、通配符漏掉伪元素、留着呼吸、终端霜没改、面板没改、探针不调用、删掉软件渲染分支、漏掉 llvmpipe、class 名漂移、只覆盖 `:root`（就是那个线上 bug）、往早期分片里新加一个半透明声明点、以及让某个主题的 manifest 漏掉这个分片）。

- **Edge 里终端一跑输出就卡顿（#93）**：根因是实测出来的，不是猜的。用 CDP 驱动真实 Edge 复现报告里的操作（打开 internal → 点控制台 `+` → 跑流式输出）后拿到三个数：WebSocket **7454 帧/秒**、平均每帧 **55 字节**、页面主线程 **68% 忙**。CPU profile 的自耗时排行也指向同一个地方 —— 每帧都要重新扫 DOM 找一个窗口（`querySelectorAll` 两项合计 7.1%）、每次都新建 `TextEncoder`、每次写都重排一次滚动检查；`ws.onmessage` 的包含耗时占全部采样 **24.9%**。**两个缺陷叠加**：服务端每读到一段 PTY 就发一帧，前端又对每一帧做一遍与帧数成正比的重复推导。只修任一边都只能把常数减小，帧率本身不动。

  服务端改成**按突发合并**：输出累积成一帧，直到达到字节上限，或者**读端已经追上写端**。第二条是让合并零延迟的关键 —— 积压一清完立刻发，所以一次按键回显（一个 chunk，后面没有东西）不会等任何定时器，而流式命令永远追不上、于是几千次 PTY 写入被合并成几帧。第一版用的是「定时间隔刷」，实测把 echo 延迟从 14ms（中位）抬到 30ms —— 每个键都等满一个周期 —— 被自己的测量推翻；另外补了一条 min-gap 来约束「始终与读端齐平」的生产者（shell 逐行 echo 循环时不留积压，追平判据看不到任何可合并的东西，实测 100k 帧/秒）。前端不再逐帧重新推导：一次查找窗口（而不是两次全量扫描）、滚动粘尾检查合并到每帧至多一次（`clientHeight`/`scrollHeight` 是布局读取，按写入次数读等于强制每次重排）。

  效果（同一操作、真实 Edge，同一台机器）：帧率 **7454 → 259 帧/秒**（少 29×），主线程 **68% → 21% 忙**，按键中位延迟 11.8ms → 8.2ms。服务端同一命令 100k → 2.3k 帧/秒（少 43×），而 echo 保持延迟**没有变差**（两侧中位都是 14ms）—— 这条是特意量的，因为「合并换吞吐」最容易悄悄花掉的就是它。

  测试钉住两个性质，因为任一被破坏都只在浏览器里看得出来：**追平即发**（`HasMoreOutput` 是唯一能区分「一段突发」和「一次回显」的信号，去掉它就退化成逐读发送）与**有界**（字节上限给全量回放，min-gap 给不留积压的生产者）。5 条反事实逐条撤掉修复 —— 去掉追平刷新、改成逐读发送、把 min-gap 归零、删掉 `terminal_done` 前的那次 flush、flush 后不重置 batch —— **全部被抓**。其中「`terminal_done` 前 flush」第一版没抓到（断言写成 `body[:doneIdx]` 里含 `flush()` 即可，而循环里本来就有别的 flush），已改成**相邻性**断言后补抓。
- **活的会话点 `×` 不再直接删除：先问「归档还是删除」（#93 附带）**。原先这个键直接 `DELETE`，一次误点就永久抹掉一个正在跑的终端，而归档栏除了批量栏之外没有第二个入口。现在会弹窗，因为两个结果差别很大、而叉号这个图标表达不了这个差别：**归档**断开会话、输出留在归档里仍可回看（可恢复），**删除**抹掉磁盘上的记录（不可恢复）。弹窗用的是批量栏对同样两个动作已有的词表，且**归档键在右端并默认获得焦点**，所以「习惯性回车」落在可恢复的那一侧而不是删除上。已归档的会话仍走原来的删除确认（没有东西可归档了），快照里查不到的 id 一律**当成活的**去问 —— 未知必须倒向可恢复的答案，绝不能倒向抹除。

  7 条反事实全部被抓：取消改成就地删除、归档改调 DELETE、未知 id 当死会话、去掉归档分支、去掉默认焦点、Esc 改成删除、关闭键绕过弹窗（自己发 DELETE）。最后两条一度**漏网**，因为探针把弹窗整个 stub 掉了、于是它真正的按键处理根本没跑 —— 探针已改成拿真实函数、并按下真实被换成 clone 的按钮，重跑后两条都被抓住。另有一条测试断言按钮的视觉顺序，写的时候才发现自己最初的假设是错的（归档在 markup 里是最后一个，而不是第一个），断言已按真实属性改写。
- **Windows 上「shell 已退出」的状态会永久丢失：磁盘永远停在 running，重启后已结束的 shell 变回活会话（#92）**。这是从一条随机失败的测试（`TestManager_ShellExitStatusIsPersisted`）里查出来的真实数据损失，不是测试报错了事：同一台机器上磁盘追平内存通常只要 ~10ms，但偶尔**永远不追平**。内存说 exited、磁盘说 running，而且失败的目录里 `updated_at == created_at` —— 说明那份 shell manifest 自创建后再没被重写过一次。

  根因是 Windows 与 POSIX 在「改写一个正被读的文件」上的行为差异。manifest 用「写临时文件再 rename 覆盖」发布，这在 POSIX 上即使别人正开着旧文件也能成功，而 Windows 会直接失败：`rename ... manifest.json: Access is denied`。而 manifest 正是这个形状——目标文件总是存在，且从进程外读它是正常操作（它们是磁盘上的普通 JSON，本项目的测试就靠轮询它来等待写入）。实测在热读下 **431 次 rename 失败 178 次（41%）**，不是什么罕见竞态。真正把「一次失败」变成「永久丢失」的是调用方：`persistOne` 把存储层的错误 `_ =` 丢掉了，于是那次写入没了就是没了，没有任何重试、没有日志。

  修复分两层。存储层 `renameOver` 对**唯一一个值得重试的失败**（Windows 的 sharing violation：`ERROR_ACCESS_DENIED` / `ERROR_SHARING_VIOLATION`）做有界退避重试（1,2,4,8,16ms，共 31ms），其余错误原样返回——权限、磁盘满、文件不存在这些重试只会推迟报错。重试在这里是安全的，因为操作幂等：临时文件里仍是完整的新内容，重试成功发布的正是那次失败本该发布的东西。POSIX 上一次都不重试（那边没有这个失败模式），常量与判据都放在 `rename_windows.go` / `rename_other.go`，所以不会把等待预算泄漏给从未需要它的平台。会话层的 `persistOne` 不再吞错：写失败会带 session/shell id 与状态记进日志——重试挡住的是那一个瞬时失败，这条日志是让**其余任何**失败不再静默消失的原因。

  验证分四层。**L1**：新增 Windows 专属回归测试，用一个真实的打开句柄把 manifest 按住一段时间，断言写入等到句柄释放后发布、且磁盘上的字节确实是 exited（不是「没报错」——报成功而什么都没发布正是这个 bug）。**L3 反事实**：拆掉重试（改回 1 次）→ 立刻以同一个 `Access is denied` 失败；保留重试但让「是否值得重试」的判据永远返回 false → 同样失败。**L4**：用之前能稳定复现丢失的探针（4 路并行、每路 30 轮）重跑，修复前 4 路中有 3 路各丢 1 轮，修复后 **120 轮零丢失**；原作者测试 `-count=30 -cpu=1,2,4 -shuffle=on` 与全包 `-count=6 -cpu=1,2,4 -shuffle=on` 均稳定（修复前全包压力下曾 2/4 次失败）。**平台横切**：新增 POSIX 专属测试，断言 rename 一个正被打开的文件既不等待也成功、且 POSIX 上没有任何错误会被当成可重试；并交叉编译 linux/darwin 的测试二进制确认两组 build tag 各自只出现在自己的平台上（Windows 二进制里没有 POSIX 测试，反之亦然）。
- **平铺的终端不再盖住页面顶栏，拖到屏幕外的窗口也弹回顶栏下面（#88）**：顶栏（wordmark、文档与语言入口）是页面的框架，但平铺层 `.pane-workspace` 是 `position: fixed; inset: 0; z-index: 10000`，一开平铺整片终端就压在顶栏上——顶栏是回主页面、切语言的唯一入口，被盖住就只能先退出平铺。拖动浮窗只按窗口容器回收（容器又是 `inset: 0`，等于整个视口），所以松手时窗口可以停在顶栏上，同样把页面自己的控件挡了。

  修法是**量一次、三处共用**：`shell-windows.js` 量出顶栏下沿并发布成 `--app-header-h`，平铺层的 `inset` 用它作上边距，拖动回收与新建窗口落位的「上边界」也用它。没有把 57px 写成常量，因为顶栏不是定高：窄屏时导航会折行、切语言会换掉标签文字、Web 字体会在首帧之后才落地——三种情况都会改变它的高度，所以用 `ResizeObserver` 盯住顶栏本身而不是只听 window 的 resize（后两种它都收不到），顶栏一变高就重发变量。页面没有顶栏时变量回落到 0，退化成原来的全视口行为。

  这条修复**没有改动最大化与移动端全屏**：它们的语义是「占满屏幕」，本来就要盖住顶栏。

  验证分两层。几何层：两个 node 探针直接把真实函数切片进 sandbox 跑（不是打桩）——拖动用例断言顶栏 60px 时「丢在顶栏上 / 丢在顶栏带里」都落在 y=60、顶栏长到 120px 时 floor 跟着上移、窗口比剩余空间还高时以顶栏下沿为准；落位用例断言点在顶栏里的点击不能把窗口放到顶栏下沿之上。**六条反事实逐条撤掉修复的一半，全部被抓**：撤掉 drag 的 floor、撤掉 placement 的 floor、CSS 改回 `inset: 0`、发布常量而非测量值、去掉 `ResizeObserver`、让测量函数返回固定 57px——最后一条尤其说明「量」的必要性：固定值在真实页面里就是错的，而只看几何的测试抓不到。**另有 `node --check` 确认改后的整份 JS 仍能解析、一个自包含探针确认浏览器真正收到的资产里带着修复**（打桩测试可以在源码正确时依然放行一份没生效的资产）。
- **SSH 断了但会话没有活着的 shell 时，会话永远停在「运行中」，从不进归档（#89）**：会话是连接容器，shell 只是容器里的一个终端 —— 敲 `exit` 结束的是终端，不是那条 SSH 连接（连接还能开新 shell、做转发和 SFTP），所以容器保持运行是刻意的。但检测「连接死了」的那套等待**全部挂在某个 shell 的 watcher 上**（`shell.go`、`shell_output.go` 各一处 `<-execSession.Done()`），容器一旦没有活终端就无人守望：远端 sshd 消失、网络断开都不会被察觉，卡片继续亮着 running。实测 25 秒不变，且此时连新开 shell 都返回 `new session: EOF` —— 卡片显示的状态是假的。

  现在会话自己盯住传输层：`sshclient` 暴露 `WaitTransport()`（包装 `ssh.Conn.Wait()`），`Session` 在创建时起一个独立守夜人，连接关闭即 `markDead`。**这不是新增 channel，也不占 fd** —— `Wait()` 挂的是 x/crypto mux 的条件变量（`sync.Cond`，断开时 `Broadcast`），所以多个观察者可共存（每个 shell 自己的 watcher 照旧工作），阻塞期间零资源、零网络开销。实测守夜人阻塞时仍可正常新开 shell 并执行命令，5 个并发等待者全部被唤醒。

  `markDead` 幂等，所以 shell watcher 与守夜人谁先看见都只记一次；故意关闭（Terminate/Disconnect/Delete）先置 `closing`，不会被误报成网络掉线。回归测试先让 shell 自己退出（容器必须仍为 running，锁住容器契约），再杀掉服务器，断言会话转为 DEAD——**在干净 HEAD 上同一测试会卡满 20 秒并以「session still \"running\" ... never move to the archive」失败**。

- **`session_start` 新增 `on_exit`：一次性命令跑完可以自动归档，不再在会话列表里堆积（#90）**：Agent 常为了跑一条命令就开一个会话，而 `mode=pipe` 的命令毫秒级退出后，容器仍按上面的容器契约留在「运行会话」里 —— 与「有人正在用」的会话长得完全一样，于是一次性会话越堆越多。

  新参数 `on_exit` 三档语义（实际两档，见下）：`"keep"`（默认）= 现状，最后一个 shell 自行结束后容器继续运行、连接可复用；`"close"` = 最后一个 shell 自行结束时 terminate，会话转入归档。**两种取值下输出都仍可用 `shell_output` 读取** —— 归档不等于丢弃，这正是当初开这个会话的目的。

  触发点是 shell 退出 watcher 里的 `closeIfLastShellEnded()`：在 `shellStateMu` 下检查是否还有 `running` 的 shell，因此与「正在新开 shell」互斥——要么新通道先落地（会话保留），要么它看到 `closing` 而被拒绝，不可能往一个正要关闭的会话里加通道。

  参数校验拒绝拼错的值（`on_exit="clsoe"` 报错而不是静默按默认处理）；`normalizeOnExit` 把任何未知值收敛为 keep，所以一个手误不会静默掐断用户的连接。回归测试三条：`close` 归档且输出仍可读、默认 `keep` 必须保持运行（反向保护，防止把不想要的会话也自动关掉）、非法值被拒绝——三条各自退回修复后都确实失败。另有一条 wire 守卫断言 `on_exit` 真的出现在模型看到的 `session_start` 描述与参数 enum 里：模型看不见的参数等于没有（**为它腾空间把 4 条未被任何测试引用的描述无损压缩了 29 B，工具描述余量从 4 B 回到 18 B**）。

  实测也覆盖了远端路径（真实 TCP sshd）：`on_exit="close"` 在 remote 会话上同样正确归档。探针顺带确认了一个既有行为：`Terminate` 对 remote 会话只关 channel（`CloseSessionOnly`），共享 SSH client 由 `Disconnect` 显式关闭——这与 `on_exit` 无关，`session_terminate` 一直如此。

- **关闭「连接中」占位窗口现在真的会中断拨号（#79）**：占位窗口上的关闭键一直写着「关闭（取消连接）」，但取消的只是浏览器那个 fetch——服务端从未看到中止，照旧把 dial 拨完。**迟到的拨号成功后会注册一个无人持有的会话**：页面上的占位窗口已经没了，它却真实存在（占着远端 shell、出现在会话列表里、Agent 通过 `list_sessions` 也能看到）。一个「取消」如果留下活会话，比不取消更糟——用户已经被告知它停了。

  现在请求上下文一路传到拨号：`DialConn` 用 `DialContext`，而握手阶段（x/crypto 不吃 context）由 `watchCancel` 在 ctx 结束时关掉 socket，把阻塞中的读唤醒——只有关闭 socket 这个信号能穿进去，所以取消才会立即生效而不用等拨号自己的 30 秒超时。同一个 `Config.Ctx` 也让「测试连接」按钮与 MCP 的 `session_start` 在调用方收手时停下来。拨号刚好在取消同一瞬间完成这种竞态也被堵上：`session.New` 在注册前重查 ctx，取消后不会留下任何会话。

  取消不再按错误级别写日志：那是调用方撤回请求，不是目标主机的故障，否则每关一个占位窗口都会报一次「连接失败」。

  回归测试用一台**故意拖延但最终会接受**的 SSH 服务器：拨号必然成功，所以只指向不可达主机的测试即使有 bug 也会通过。测试断言取消后会话数为 0——去掉修复后它确实以「canceled request left session ... (status=running)」失败。`sshclient` 层面另有一条测试卡住握手中的取消（没有 `watchCancel` 会挂到超时）。

- **`message` 的描述解释 `status` 五个字母的含义，Agent 因此能判断「人是否操作过终端」（#87）**：`message(action=list)` 返回的每个区段都带一个单字母 `status`，而这个字母**只写不解释**：`toolopts.go` 里模型看到的那份描述只说「status, time, and byte offsets」，`docs/mcp-tools.md` 只列了 `o`/`a`/`i` 三个（`q`、`A` 两个从 4b2e400 起就在日志里，文档从未提过）。`i`（人的输入）与 `a`（AI 的输入）正是「人是否碰过这个终端」的答案，而**两者在字节日志里长得完全一样**（终端回显不区分来源）——描述不说，Agent 就拿着一堆读不懂的数据。

  现在模型可见描述列出全部五个取值（`o` 输出 / `a` AI 输入 / `i` 人输入 / `q` 请求审批 / `A` 审批通过并写入），并直说 **`i` 或 `q` 即「人操作过」的证据**；长描述额外说明为什么这值得读（回显不分来源）、以及输入区段是**零长度标记**（`start == end`，字节在回显里、不重复写入）。`docs/mcp-tools.md` 补齐五个取值与两处细节：`q` 后面不一定有字节（审批被拒/超时就不产生输入），标记的是**提交那一行**的时刻而不是开始打字。

  回归测试不是文字匹配：它把一段 AI 输入（走 `shell_input`/`shell_key`）与一段人的输入（走浏览器 WebSocket 同一条 `SendTerminalBytes` 路径）打进同一条日志，再用真实的 `message(action=list)` 读回来，断言描述里命名的两个字母确实是服务端写下的那两个（并把 `a`/`i` 区段断言为零长度）——一份与 handler 漂移了的描述仍然能通过纯字符串断言，而漂移正是这里唯一的风险。

- **`ssh_config` 的模型可见描述给出导入/导出文件格式，并指出嵌套 bastion 这个坑（#81）**：Agent 经常被要求把用户粘进来的一串主机整理成「能导入的文件」，但文件格式此前只存在于 Web UI 与 `docs/api.md`，MCP 侧一个字也没有——`ssh_config` 的描述只说 `action=list names, or (if enabled) create/edit/copy/delete`。

  写这段格式时实测出一个真实的坑：**文件格式不是本工具的参数形状**。参数里 bastion 是平的 `jump_host`/`jump_user`/…，而文件里必须是嵌套的 `[connections.jump]`。把参数拼法写进文件**解析不报错、但 bastion 被静默丢弃**（`ent.Jump == nil`，导出的文件里也没有它）——直到真的拨号才发现连不上。描述里因此明写了 `[connections.jump]` 与 `[connections.jump.jump]`，并说明平的 `jump_host` 是本工具的参数、不是文件字段。

  格式规格写在 `sshConfigImportFormat` 一处，同时拼进**两种** `ssh_config` 描述：只读列表的那份，以及 `RegisterSSHConfigWriteTools` 在 `--mcp-manage-ssh-configs` 下**整段替换**的那份。后者是首次实现时差点漏掉的一半——它不走 `compactToolDescriptions`，而是直接赋值，所以在唯一允许 Agent 写 profile 的部署下，模型看到的描述里原本不会有这段格式。回归测试对两种列表都断言，正是它把这一半拓住了。

  测试不只匹配文案：`TestSSHConfigDescriptionAdvertisesTheFormatTheStoreAccepts` 把描述里宣传的形状（含嵌套 bastion）丢给真实的 `sshconfig.Store` 导入，再导出、再导回，逐项确认 bastion 存活——一份与解析器漂移了的描述仍然能通过纯字符串断言。`docs/mcp-tools.md` 同步补上完整 TOML 示例与可选字段清单。

- **告诉 Agent「等人在终端里输入」时用 `shell_notify` 挂监听，而不是空转轮询（#82）**：命令跑到一半停下来等人（`sudo` 密码、交互式安装器、任何必须由人在终端里回答的提示）时，Agent 此前只有一条路：反复 `shell_output` 轮询。工具面里没有任何一处说明还有别的做法——`shell_notify` 的描述只说它“管理通知规则”，规则 9 只说它“能反向唤醒”，而 `notify_user` 的描述里写了「问完要 WAIT」却没写「wait 的时候靠什么被叫醒」。于是这几句话合起来反而在鼓励轮询：一条看起来能收通知、但没人说什么时候该用它的工具，不会被用。

  现在三处都写明了这个用法：`shell_notify` 的模型可见描述（`toolopts.go` 的紧凑文案，即真正发给模型的那份）与长描述都补上「人停在提示符前（sudo/密码、交互式安装器）时，先 `notify_user`，再在这里注册 `event=output`，然后停止轮询——人的下一次输出会唤醒你；人答完后 `unregister`（shell/会话关闭也会自动级联清理）」；initialize instructions 的规则 9 尾随一句「Human at a prompt: notify_user, then register event=output」；`docs/mcp-tools.md` 新增「典型用法二（等人输入）」的完整四步。选 `output` 而非 `silence` 是刻意的：人去碰提示符时会产生输出（密码回显被关掉也仍有换行），而 `silence` 描述的是「没人说话」，正好把等人的场景排除在外。

  两条回归测试按真实线上载荷断言：`TestShellNotifyDescriptionTeachesWaitingOnAHuman` 走 `tools/list` 拿描述，而不是读 `tools.go`——因为 `compactToolDescriptions` 会在发给模型前把长文案换掉，只查源文件会在模型实际什么也没收到的情况下通过；`TestInstructionsPairWaitingOnAHumanWithNotifyUser` 除了断言规则 9 在，还断言它排在规则 5 的 `HARD BOUNDARY` 之后——只读到「挂监听」而没读到「先通知人」的 Agent，要么继续轮询，要么默默等着。两句都实测过：把文案改回去时对应测试失败。instructions 的 2400 B 预算只剩 78 B，因此规则 9 只加了一句。

- **连接对话框不再把上一次的状态留给下一个 profile，并清掉三处只写不读的对话框状态（#83）**：六个 modal 都是同一个常驻 DOM 元素，每次打开只切一个 class——于是凡是「下一次打开不会重写」的字段都成了残渣。最坏的是测试判定：`#conn-test-result` 的结论从不清理，在一个从未拨号的主机下面写着「✓ Connected in 12 ms」，用户读到的当然是当前这个 profile 的答案。「Test」按钮可能停在上一次的 `disabled` + 「Testing…」上，重开对话框像是永远在忙；form/TOML 的**图标**不跟视图复位，重开后图标和视图互相说谎；`#modal-conn-err` 只清 `display` 不清文本；`#modal-conn-import` 继承上一次导入的读数与半途禁用的按钮。

  更难看见的一半是慢响应：profile 的 GET 与 Test 都是无上限的拨号，旧代码没有任何守卫，于是「打开 A → 慢请求在飞 → 打开 B → A 的响应落地」会让 **A 的表单画在 B 的名字下面**。`openConnModal` 现在推进一个代数计数器（`#modal-conn._termcpOpenSeq`），profile 读取的成功/失败两条臂与 Test 的三条臂都比对该代数，关闭对话框也推进一代——属于某次打开的结果不会再画到另一次打开上。

  另外三处状态只有写入者、没有读者，其读者早已被删掉：`_connDirty`（第 12 个写入者还在，唯一的读取者在 5089e71 把离开页守卫收窄到「有终端窗口打开时」时被删除）、`_fwdSshCfg` 与其 hidden 字段 `#fw-ssh-config-modal`（服务端自己从 session 推导 `ssh_config`，这值只被写进一个没人读的 input）、`startConnName`（与 `#start-ssh-config` 重复，且两处写入，落败的那个只可能和赢家不一致）。

  顺带修掉两个同类缺陷：转发对话框的「没有会话」路径在重绑 `_fwdSessionId` 之前就返回，于是一个写着「没有会话」的对话框上按「Create」，会把转发建到**上一次打开的那个会话**上；启动对话框的目标存在 hidden 字段里，现在一律从入参写入，不再可能沿用上一个 profile。

  `internal/webui/modal_state_test.go` 用 node 跑**真实的** `openConnModal`（沿用 `host_attribution_test.go` 已有的切片边界）而不是做字符串匹配，并覆盖残留清理、慢响应丢弃、只写不读状态与两个对话框的重绑顺序；把修复 stash 掉后这些测试全部失败。

## v0.2.6 — 2026-10-07

### 本版要点

- **Web UI 变成工作台**：访问列表从「点开才有的浮层」变成常驻的 **NetHub** 侧栏（宽屏展开、中屏收成状态灯轨道、窄屏仍是左侧抽屉），会话拆成「运行中」与「已归档」两块板，节点卡回答「这是哪台机器、能不能连上、上面有几个会话」。
- **批量操作**：NetHub 一个开关进入选择态，一次级联开窗多台主机、按选择集导出配置、逗号分隔批量删除。
- **连接配置可整体搬运**：TOML 批量导入/导出（`/api/connections/batch`），并新增**临时主机**（只存内存、进程退出即消失）。
- **定位符（`termcp://`）在所有接受 id 的 MCP 工具上真正生效**，同时修掉一个审批绕过——同一个写操作，用定位符写法可以跳过人工审阅。
- **频道编号终生不变**：关掉靠前的频道不会让后面的编号前移，复制过的 `termcp://#<会话>:N` 永远指向同一个频道。
- **时间轴轨道（rail）与真实终端对齐**：清屏、滚动缓冲上限、行号坐标系全部按 xterm 的实际行为重做；大日志重放从 7.2s 降到 0.19s。
- **终端字体支持中文**：字体栈补上 CJK，Kali 这类最小化系统不再把汉字画成超宽点阵（#77）。
- **Agent 侧更稳**：工具 handler 里的 panic 不再杀掉整个进程；`notify_user` 的模型可见描述写明「问人之前先通知人」。
- **会话内核与存储更省**：每个日志一个写者 goroutine；manifest 未变则不重写（100 会话一次 persist 从 1380ms 降到 13.8ms）；shell 的退出状态落盘。

### 新功能

- **NetHub：常驻的资源侧栏，而不是一个要点的按钮**：访问列表原先只是布局轨道里的一个按钮，点开才覆盖出来——宽屏上一组常年要用的机器每次都要点一下才能看见，关着的时候又什么都不回答。现在它是页面的控制层：工作区旁边的 `<aside>` 列，收起时不消失而是缩成一条**状态灯轨道**。宽屏默认展开、中屏默认停在轨道、800px 以下仍是左侧抽屉；桌面两种形态由同一个布尔值（`setNetHubCollapsed`）驱动同一个长度变量（`--nethub-w`），所以收起是让工作区重新排布而不是把它盖住，手动选择沿用既有的 localStorage 记忆。

  节点卡回答的是「这是哪台机器、我能不能连上」：身份、Termcp 拨号的协议、运行状态、地址元数据、以及它上面有几个活会话。服务端没有 per-host 健康字段，所以状态**由页面已经收到的证据推导**——正在拨号的窗口是「连接中」，有 running 会话是「在线」，一个会话都没有意味着 Termcp 目前没有活的通路；逐帧探测每个已存主机不是选项。轨道保留同一个答案：每个节点一盏灯、有窗口打开的节点带标记、外加一个展开键；点一盏灯会直接揭示它命名的那张卡，而不是展开成一个显示不了它的列表。

  会话卡片的归属改为按 **SSH profile**（`ssh_config` 字段，非机密的标签）判定，而不是显示名——显示名是用户可改的，重命名过会话的灯不该灭（`api.Session` 新增该字段，`docs/api.md` 同步）。

- **运行中 / 已归档两块板**：「还在跑什么」和「我跑过什么」是两个不同的问题，却挤在同一个列表里。现在会话板只列 running，下面一块归档板承接其余；两块板各有自己的选择集、计数和垃圾桶（垃圾桶是隐藏而不是禁用——它本身就是「有东西被选中」的信号），选择与删除按区域独立，批量删除路径共用，因此两块板不会各自漂移；已经离开服务端注册表的选择集会被清理一次，两块板一起。

  会话板的「+」新建卡片改为**空态读数**：没有活会话时，网格原先是「一张虚线创建卡 + 一行空文案」，同一个问题两个答案，其中一个还是通往 NetHub 那扇门的第二个入口。现在无行的板会说清为什么无行，并且在收到服务端第一份快照之前不表态——在那之前每块板都是平凡为空的。

  工作区的框架改成**三轨网格**（NetHub 宽、内容、同样的宽），只有中间那轨伸缩。此前 NetHub 键作为 flex 兄弟会和两块板抢宽度，标签最长的那个翻译决定它挤扁它们还是换行；镜像的两端也正是让两块板在 dock 上居中的原因，并且保留量与实际贴靠都读同一个 `--dock-pad-x`，跨断点跟着走。800px 以下网格堆成一列并丢掉尾部保留轨，而不是留一行空的。

- **NetHub 批量选择：一个开关，一行之内对节点做全部批量操作**：工具栏原「导入/导出」两个全局按钮重构为一个批量选择开关（列表勾选图标）。收起时点击节点卡直接连接（与从前一致）；开关激活后缩为行内最左侧——选中任意节点后**开关的脸直接变成选中数**——播放键在其右侧展开：播放键主体为「打开所选主机」（逐个 150ms 级联开窗，避免同瞬窗口糊成一堆），其下拉菜单携带「导出配置」（只导出选中节点，与全量导出同 TOML 格式、可导回）与「删除」（逗号分隔批量 `DELETE /api/connections/{names}`，逐名返回结果，一条失败不影响其余）；反选键紧随开关右侧：镂空勾图标，有选中后变实心勾，空选时反选即全选。

  工具栏这三个键（开关、反选、播放分键）**与面板是同一块板**：切角、折角与角落描边全部来自 `theme.css` 唯一那条 `clip-path: polygon(...)` 规则，本文件不为它们另写多边形。它们只声明“画在什么底色上”（描边是 background-image 层，透明的键会让描边压在下层内容上）。此前这三个键被一条**同特异性、源码更晚**的规则重新钉成“关闭折角、7px 切角”，而单个类选择器打不过源码顺序，于是多边形整个消失、只剩直角描边——看上去就像样式被删了。现在那条覆盖规则已删除，键回到 `--cut: 14px` + 折角 + 底板填充。为此 `notch_geometry_test.go` 新增 `effectiveKnob()`：不再只问“选择器在不在规则里”，而是**按级联解析**每个键最终拿到的 `--cut/--notch-left/--notch-run`，这正是原先漏掉回归的盲区。

  下拉菜单挂在分键的**兄弟层**上而非其内部：多边形是 `clip-path`，而 clip 会连同**后代**一起裁掉，菜单本该出现在按键下方、正好被裁没。现在板在内层 `.nethub-open-plate`（承载多边形），菜单是它的兄弟，不再被裁。菜单锚定 `right: 0`——触发它的是右端的箭头，原先 `left: 0` 让它跑到整条键的远端下方，看起来像“弹到别处去了”；`min-width: 100%` 让菜单至少与按键同宽，菜单项恢复正常高度。（`.nethub-open-split button { height: 100% }` 曾连菜单项一起命中，按特异性把每项压成文字高度；该规则现已限定到 `.nethub-open-plate`。）

  未选中任何节点时播放键与菜单项处于禁用态；再次按下开关或按 Esc 退出并清空选中（有下拉先收下拉），**退出时会按选择集逐卡同步 `batch-selected`**——此前只清空集合、不摘类名，关掉再开会让旧卡片带着残留类重新点亮而计数为 0。选择不使用复选框，进入选择模式也不改变任何卡片的外观（编辑/快启/复制按钮原位保留）——点过的卡片点亮 accent 描边、左侧扫描条与节点名；选择只重新着色，绝不改动底板的多边形形状（切角几何仍由 theme 统一声明，选中态用 `background-color` 而非 shorthand，避免重置角落描边层）。选中状态存于模块级 `_nodeSelIds` 并在每次重画时重新套用，因此**切换开关不重建网格**（只翻类名与换 tooltip），会话帧触发的重画、语言切换也都不丢选中。内置回环节点同样可选（「打开」对它有效），但选中含它时点导出/删除立即报错——前端直接 toast，接口同名限制：`GET /api/connections/batch?names=` 含 `internal` 返回 400，批量删除对它逐名报 `reserved_profile`（新增 `sshconfig.ErrReserved` 哨兵，`IsInternalName` 一并导出，前端不再重复判断与复述文案）。底部「新增接入」由独占一行改为与导入键同行（导入改上传图标、仅图标，行宽让给新增）。新增测试覆盖导出按名过滤（含 internal 拒绝）、批量删除逐名结果，以及四项结构性回归测试按新决策更新（切角面板组、底行动作、抽屉侧入口的中置开窗）。

  嵌入式静态资源现在带 `Cache-Control: no-cache`：embed 里的文件没有修改时间，`http.FileServer` 既不发 `Last-Modified` 也不发 `ETag`，浏览器于是**启发式缓存**上一版二进制的样式表，用旧规则渲染新标记，直到硬刷新——这正是本轮改样式时反复看到的假象。

- **批量导入/导出连接配置，以及只活在内存里的临时主机**：`GET /api/connections/batch` 把远端 profile 导成一个 TOML 文件（**含**临时主机、**不含**内置 `internal`；文件里有凭据，按机密处理），`?names=a,b` 只导指定几个，其中已经不存在的名字跳过而不是让整份文件失败。`POST /api/connections/batch?temporary=false` 导入同一格式（请求体上限 16 MiB）；重名、大小写不同的重名与保留名 `internal` 会拿到 `-2`/`-3`… 后缀，**既有 profile 永不被覆盖**；任何一个 profile 非法都在写入前拒绝整批。Web UI 把文件原样交给这个端点，解析与校验都在服务端。

  `temporary: true` 标记一个只保存在进程内存里的远端 profile：它照常出现在 REST / MCP / Web UI 里，直到 termcp 退出；**从不写入** `ssh_configs/`。`PUT /api/connections/{name}?temporary=true|false` 可显式指定，省略时既有 profile 保持当前存储模式、新建的持久化；内置 `internal` 不能是临时的。批量导入/导出与临时主机共用同一套 store，因此临时 profile 的改名、导出、删除与普通 profile 走同一条路径。

- **Blackwall 动态背景与玻璃材质 token 分层**：页面底下铺一层可替换的 Blackwall 图层，表面透过它取色——板、表头、会话卡改用 glass token，且**由板这一个元素做模糊**，所以调整玻璃就是整体一起调，22 个会话的列表也只付一次 filter 而不是 22 次（画布颜色移到 `html`，否则 `body` 自己的背景会盖掉负 z-index 的图层）。`icons/blackwall.svg` 是这套槽位围绕的占位文件：替换该文件就是全部接入流程。随后背景换成成品自包含插画，只用一个 opacity 动画让它呼吸，`prefers-reduced-motion` 下关闭该装饰。

  Blackwall 的反应**从页面已经画出来的东西推导**，不新增状态源：它读频道 chip、待审计数与窗口的连线标记——断线压过工作、排队等人压过 Agent 活动、Agent 正在写的一行压过普通打字——因此新增一个写入者也不会让背景与它描述的页面不一致。扰动是叠在最前台终端上的一块合成层，绝不是给插画加 filter，所以流式会话不为它付任何代价。

  颜色 token 拆成两层：调色板拥有每一个色值字面量并携带该色的 RGB 通道（半透明用途只取色相、只加自己的 alpha），语义 token（`--accent`、`--success`、`--warning`、`--danger` 与 rail 的各状态）命名含义并指向调色板而不是重述数字。去掉重复字面量顺带修好了「一个粉色三种拼法、一个藏青两种、一个 rail 边框漂到与它框住的格子不同的色相」。

  这套皮肤**把时间轴轨道的配色也换掉了**，v0.2.4 那套（人=蓝 `#35b8ff`、AI=橙 `#ff9d2e`）不再是当前值：现在人=**黄**（`--yellow`）、AI=**粉**（`--pink`）、输出仍为绿（`--green-bright`）、审批徽章为紫（`--purple`）。四个状态由 `theme.css` 的 `--term-rail-*` 直读调色板（刻意不经 `--danger` 这类名字无关的页面状态，名字会往读者脑子里塞错词），`timeline.js` 只负责给出状态码。**升级后看到颜色变化属预期**；要改回旧配色就改这四个变量，`--assets` 可以直接覆盖。

- **窗口的连线状态与放置语义**：每个窗口的身份旁多一个点——拨号中是「连接中」，有会话是「在线」，只读是「已结束」；被抬起的窗口带 `.win-active`，所以「哪个窗口在最前」从窗口自身就能读出来，而不是只能看内联 z-index；已经开着窗口的会话在卡片上也会标出来。放置不再从事件里取值：主机条目是在钉在左缘的面板里点的，在那里抓到的坐标会把新窗口落在左墙下面板底下（那个「保证窗口在屏幕内」的 clamp 恰好把它钉在那里）。调用方现在传 `{x, y}` 或 `null`，`null` 表示居中，所以猜出来的坐标不可能把这个角落问题带回来。拖拽中的窗口仍然不受限，**松手时**才被夹回容器，因此标题栏与关闭键永远够得到；平铺面板不受影响。

### 改进

- **定位符相关实现收敛到一处（#73 的根因）**：这一轮修复暴露出同一条规则被复制在多个包/多个 handler 里，任何一份漂移都会让「同一个字符串」在两个入口得到不同结论（#73 与审批绕过都是这个成因）。现在只有一个解析入口：`requireSession` 统一接受**裸 id / session 定位符 / shell 定位符 / 裸 shell id**（shell 属于哪个容器是确定的），`requireShell` 统一接受**裸 id / session id / 定位符**；每个 handler 一律对**解析后的真实 id** 行事，而不是对传参行事。审批闸门也改为走同一条解析（否则闸门与它保护的操作会对同一个字符串给出不同结论）。所有响应中的 `session_id` / `shell_id` 与由它们拼出的 URL 都改为用解析后的值（`shell_open` / `shell_list` / `message` / `file_stat` / `file_urls` 之前会把定位符原样回显，而调用方通常会把这些字段贴回下一次调用）。`shell_notify` 的 `list` 过滤、`notify_user` 的卡片高亮同样先解析。`forward` 创建动作补上 nil 检查，与 `list`/`close` 行为一致。修复后用探针验证：上述八个场景全部转为正确行为，且新增回归测试大多在旧代码上会失败。`session.PrimaryShellIndex()`、`session.ShellIndexOutOfRangeError()`、`api.LessShellCreationOrder()`、`session.IsInternalPrimaryShell()` 分别取代 MCP 与 Web UI 各自的私有实现，同一个定位符不会再因入口不同而收到不同解释。

- **频道编号由服务端分配，终生不变、不复用**：`termcp://#<会话id>:N` 里的 `N` 曾有两套算法——复制时用频道创建当时的序号，解析时却把「当前存活列表里的下标」当序号，于是只要关掉靠前的频道，剩下的频道就整体前移（关到只剩一个时它变成 `:1`），先前复制的 `:2` 被解析成别的频道。现在编号在频道成功创建时由服务端分配（`ChildShell.Index` / `api.Session.Index`），终生不变、不复用：关掉靠前的频道不会让后面的编号前移，编号已关闭的频道解析为 `shell_not_found` / `404`，不会滑到邻居身上。`/api/sessions/{id}/shells`、`session_start` 与 `shell_open` 的返回都带上 `index`，Web UI 的标签与复制按钮直接用这个服务端值（不再自行编号，拿不到编号时禁用复制而不是瞎猜）。已关闭（DEAD）/ 重启恢复的会话按持久化快照里的同一编号解析；早于该字段的旧 manifest 在恢复时按创建顺序回填，因此重启不改变定位符的含义。MCP 的 `shell_output`、REST 的 `/api/resolve` 与 Web UI 现在共用 `session.ShellByIndex` / `SnapshotShellByIndex` 同一套查找。

- **`notify_user` 提示 Agent「要问人之前先通知人」**：此前模型实际收到的 `notify_user` 描述只有一句功能说明（`compactToolDescriptions` 会覆盖注册处的长描述），关于「何时该用」的指引根本没有到达模型。现在两条**保证送达模型**的通道都写上了这条硬性顺序：需要密码/sudo/passphrase/MFA、确认、批准、选项或任何交互式输入时，**先 `notify_user` 再发问**；长任务结束或失败同样要通知。阻塞类用 `level=warn`/`error` + `duration_seconds=0`（不自动消失）+ `session_id`（高亮对应卡片）。理由是它真的会卡住：人可能没盯着这个对话，一句没预告的提问会一直等下去，直到他碰巧看到。`initialize` 的规则 5/9 同步收紧，措辞压缩过以守在既有 token 预算内（instructions 2349/2400 B、工具描述 2741/4000 B），并新增回归测试直接断言**模型面向的那份描述**含该指引（只测 `tools.go` 会漏掉被 compact 覆盖的情形）。描述同时补上另一半：**问完就等**，不要轮询、猜答案或伪造人的回答。

- **审阅模式的规则只声明一次**：审阅模式拦截调用有两个点，各自拼了一份回复（`reviewPendingResult` 与 `reviewPendingOperationResult`），同样的 JSON 形状、同样的「没有可轮询的 id：不要重提、不要改写、不要重试——等着」句子写了两遍，于是同一条规则有两种措辞，模型会按弱的那份行事。现在形状与等待语只在一处（`reviewPendingReply` / `reviewWaitTail`），两个调用方只差「实际发生了什么」那一句：暂存的文本还需要它的结束键，已入队/被挂起的工作不可重试、用 `shell_output` 读回。两句必须不同——模型在暂存文本后读到「不要重试」会放弃一条它还必须写完的命令行。

- **终端字体栈补上 CJK 覆盖，并改为不内嵌字体（#77）**：终端字体栈此前是写死的 `'Consolas, Monaco, monospace'`，整条列表**不含任何汉字字体**。在装了 Consolas/Monaco 的机器上看不出问题，到 Kali 这类最小化 Linux 上整条栈落到 `monospace`（Debian 系 = DejaVu Sans Mono，同样无汉字），于是每个汉字都由浏览器最后的兜底字体（通常是点阵 Unifont）绘制——issue 里说的「终端变成超宽字体」不是字体丑，是字体不存在。更隐蔽的是同一界面里并存两套字体标准：xterm 不吃 CSS，它把 `fontFamily` 当 JS 选项接收并注入自己的样式表，所以只有终端格子走那串硬编码字符串，页面其余部分走 CSS 变量（本来是对的）；`ui-socket.js` 量列宽时又抄了同一串，连列宽都按错误字体算。

  曾评估过内嵌字体，实测后放弃：CJK 全集 woff2 约 9–10 MB，对单二进制分发不划算；子集到 GB2312 一级（3755 字）能压到 608 KB，但**该子集实测不含 ASCII、制表符、方块元素、盲文、箭头中的任何一个**（`fontTools` 逐码位清点：ASCII 0/95、制表符 0/128、盲文 0/256），只能当汉字补充层而无法独立支撑终端，且生僻字仍有缺口。改为**由 CSS 持有唯一的字体栈**：`tokens.css` 的 `--font-mono`，`util.js` 新增 `termcpMonoFontFamily()` 读取它（JS 保留等值常量作兜底，供变量读不到时使用），`terminal-view.js`（建 Terminal）与 `ui-socket.js`（量列宽）都改用同一来源。栈的排序由实测确定（`scripts/fontlab.py` 在 headless Chrome 里跑真实 xterm.js，量 cellW 与汉字 padding；方法与各平台矩阵见 `docs/design/font-stack.md`）：
  - **CJK 等宽面排最前**：它们被设计成拉丁 0.5em、汉字 1em，即**汉字恰好 2 倍拉丁**，是唯一能让 xterm 不必拉伸汉字的做法；Debian 系 `fonts-noto-cjk` 自带 `Noto Sans Mono CJK SC`，所以 Kali 装完这个包即命中。
  - **比例式 CJK 面垫底**：它们自带拉丁字形且推进是比例值，排在前面会接管拉丁文本，实测把 cellW 从 7.15px 抬到 13.2px（+85%），而 xterm 正是用拉丁 `W` 定 cellW、再按 `letterSpacing = cells*cellWidth - glyphWidth` 纠正**每一个**字形，于是全屏间距都被它决定。
  - **`NSimSun` 单列在比例式组之前**：比例式组一旦排在通用 `monospace` 前，Windows 的简体汉字就改由 `Microsoft YaHei`（推进 13.0px）绘制，而 `Consolas` 的格子要求 14.3px，于是每个汉字被撑开 1.3px（旧栈为 0.3px）——这是本次修复自己引入的回归，由 `scripts/fontlab.py` 量出。`NSimSun` 是 SimSun 家族的等宽面（`fontTools` 直读：汉字/拉丁 = 2.000），实测把它放在比例式组前即回到 14.0px 且 96 个测试字宽度均匀；不能用 `SimSun`（同样 2:1，但在栈中不让位），也不宜用 `MS Gothic`（实测 96 字中 40 个落到 13.0px，是逐字回退导致的宽度混杂）。
  - **`ui-monospace` 只作后期兜底**：实测它在 Windows/Chromium 上解析到的是比例式字体（W=11.41 / M=10.56 / i=3.58，并非等宽），排在 `Consolas` 前会让 cellW 从 7.15 涨到 7.61~11.4；它真正的用处是 iOS/WebKit 这类不暴露具名 Apple 字体的环境。

  新增 `internal/webui/font_stack_test.go` 锁定这套约束：`--font-mono` 与 `util.js` 的兜底常量**逐名比对**（xterm 读不了 CSS 变量，这份拷贝本身就是原缺陷的缩小版，静默漂移在开发机上完全不可见；比较前剥离注释、折叠空白，即浏览器对声明本就施加的归一）；比例式 CJK 面是否垫底、`monospace` 是否收尾、是否存在 CJK 等宽面，用结构性断言检查；并扫描 `static/js` 与 `static/css` 下的**全部**脚本与样式（由 `fs.Glob` 取文件列表而非手写清单，否则新增一个表面就能绕过它），禁止再出现只含拉丁的短字体栈（`ui-monospace, monospace` 这种，每写一次就多一个静默丢弃 CJK 的表面）。另确认随仓库分发的 xterm 构建**只声明、不消费** `rescaleOverlappingGlyphs`，设了是静默无效，故未启用。

  顺带把界面字体也收回一处：`--font-sans` 补齐各平台中文面（新增 JP/KR 与 Emoji 兜底），繁体栈 `--font-sans-hant` 从 `base.css` 的行内短列表（只有 `PingFang TC`/`Microsoft JhengHei` 两个中文名）改为 tokens.css 里的一份变量，与应用栈**同名单、仅换序**。初版实现已经漂移过——Hant 侧漏了 `Source Han Sans SC`、两个文泉驿和 JP/KR 名字，即“只是重排”变成了静默掉覆盖，因此新增 `TestHantSansStackIsSansReordered` 逐名对齐两份列表（只允许 Hant 侧多一个无 SC 对位的 `PingFang HK`）。壳内文件面板的两处行内 `ui-monospace, monospace` 也改为 `var(--font-mono)`。

- **前端资源按域拆成可缓存的分块**：两个携带 Web UI 大部分字节的文件还是整块的，改一行就要重发整个文件：`static/js/terminal-view.js`（98462 B / 1861 行）拆成 5 个模块（终端视图、面板、模板、窗口、会话切换器），`static/css/app.css`（147096 B / 2742 行）变成一个 8 行 manifest + 7 个 `@import` 分块（tokens / base / approval / terminal / timeline / workspace / theme），`index.html` 相应多 4 个 `<script src>`。

  两次拆分都按「搬移」核对而不是按「重写」：把 5 个模块按 `index.html` 的顺序拼接后与旧文件 diff，只剩顺带修掉的重复；CSS 分块按 token 流与旧 `app.css` 比较，差异恰好只有被删掉的那一条规则——没有规则被新增、改写或重排，级联由 manifest 的导入顺序保持。拆分让残留的重复显形并一并清掉：刷新转圈那块代码被复制了三遍（转发、通知、文件浏览器的 Load 键），现在是一个 `spinIconOnce()`；文件的下载/改名/删除动作存在两份（右键菜单与详情页按钮），且改名提示文案已经漂移，现在是一个 `fileMenuAction(action, path, name)`。同时删掉死代码：`terminal.css` 里为已不存在的会话菜单审阅行准备的 `.shell-switch-review` 规则（`approval_test.go` 断言它不许回来），以及每次打开菜单都写、但无人读的 `_ctxIsDir`。

  测试读取拆分后的结构时不再各自维护一份文件清单：`readTerminalJS` 从 `index.html` 推导模块顺序，`readAppCSS` 展开 manifest——手写清单会让「重排」通过测试而浏览器在模板被使用前就失败。CSS 拆分与 `--assets` 的交互也写进契约：`app.css` 现在是 manifest，所以只覆盖它一个文件会得到「既不旧也不新」的样式，通过覆盖目录换肤意味着覆盖整个 `static/css` 目录（两份 README 的 `--assets` 行同步说明），`TestAssetsCSSChunksResolveThroughTheOverride` 断言每个被导入的分块都能通过 HTTP 解析。

- **存储与持久化路径：写得更少，但不变的东西不写**：`persist()` 曾在每次变更时重写每个会话及其每个 shell 的 manifest（各自一次 fsync），九个调用点里有八个只改一个会话。现在 `persistOne(id)` 只写那一个会话及其 shell；`persist()` 留给真正动整张表的两个（`MarkAllDead`、`RestoreDead`）与启动时的扫描。每次 manifest 的 fsync 约 6.8ms（占总耗时 7.0ms），因此 100 个会话时一次 persist 从 **1380ms 降到 13.8ms**，10 个会话从 138ms 降到 14.3ms，且不再随会话数增长。`Delete` 根本不需要 persist——它把会话从注册表移除再删目录，被描述的对象已不存在，原来的循环只会重写无关会话。

  另外，`writeManifest` 现在对编码后的字节取哈希，与上次为同一路径写下的字节相同时**跳过写入**（manifest 是传入值的纯函数、不含自身时间戳、无人读它的 mtime，检查过）；写成功后**才**记哈希，所以失败的写会被重试而不是被记成已完成。两条删除路径都会丢弃缓存条目——否则「磁盘上删掉、哈希还在」会让它跳过回写，留下一个没有 manifest 的目录，而 `LoadSessions` 永远跳过那种目录。fsync 本身**刻意保留**：它占剩余开销约 97%，但去掉它 rename 的持久性就没有保证，而这里丢掉一次 rename 不是「值过期」，正是那个不可恢复的孤儿目录；这个代码库也没有文件锁或单实例保证，store 不能假设自己是唯一碰数据目录的进程。`atomicWriteFile` 补上文档注释并记下评估过的替代方案（批处理 fsync 无帮助：20 个文件批处理 226ms vs 逐个 196ms；并行 sync 有效但典型操作只写一个 manifest，不适用），`Store` 的两个磁盘缓存（`deleted`、`manifestHash`）在字段声明处写明「每条删除路径都必须使其失效」这条不变量。

  shell 的退出状态此前**从不落盘**：退出路径上没有任何地方写 manifest（watcher 只把最终状态留在内存，`notifyExit` 唯一注册的 hook 只更新通知规则），所以已经退出的 shell 在磁盘上仍写着 running，重启会把它当作活 shell 复活。`notifyExit` 现在持久化其所属会话（从 shell 反查，且只在所有者仍存在时——并发关闭的 shell 已经没有会话可描述）并通知列表变更，因此退出状态与退出码都能挺过重启。`session.go` 里说退出 watcher 会做「最终日志写入与 persist()」的注释描述的是一次已经不存在的 persist()，这正是缺口没被发现的原因，注释一并订正。

  写回已删除会话被明确拒绝：关闭会话就是删除，而尚未察觉的写入者（转录循环可能正排在 drain 中间）的下一次 append 会因为它创建所需路径而**重建**会话目录，留下一个有日志、没有 manifest 的目录，`LoadSessions` 从 manifest 推导会话列表，于是永远跳过它、也没人清理。难点是「已删除」不等于「还不存在」：会话在 `New` 里就启动了输出管道，早于 `Create` 落盘，所以一个会话生命最初的字节合法地早于它的目录。因此这个事实被显式记住（一个 deleted 集合，由 `SaveSession` 清除，使复用 id 可再写），而不是从目录缺失推断。

- **每份日志一个写者 goroutine，替掉「生命周期短于它所保护的数据」的锁**：转录路径上曾有两把这种形状的锁（一个 map 里的 mutex）。message 那一半是**真实缺陷**：一次 append 是两次 store 调用（追加字节、记录字节起点），必须不可分离，而那个 per-session mutex 住在 map 里，`ForgetSession` 会删掉条目——在删除前载入 mutex 的 append 与删除后载入的 append 持有**两把不同的 mutex**，两半于是可以交错，mark 可能被写在「另一次写入的字节落盘之前读到的偏移」上。删条目这件事无法靠加锁变安全：任何「序列化访问的东西可以被移除并重建」的设计都有两个它同时存在的窗口。改为所有权即消除该窗口——每个会话一个写者 goroutine，每次 append 都是对它的请求，两半由同一个 goroutine 执行，mark 的偏移天然正确；记住状态的 map 也归它所有，它的锁一并消失。不变量写作「条目存在当且仅当其写者正在运行」：创建用 `LoadOrStore`（只在没有条目、也就是没有写者在跑的地方创建），写者自己的 goroutine 作为最后一件事移除自己的条目，因此包外没有任何地方需要给「删除」和「停止」排序。

  storage 那一半是**一致性、没有复现出缺陷**：`logsMu` 保护按需打开、在删除 shell 或关闭时关掉的 per-shell 句柄，同样的推理适用，但旧代码通过了全部三个新测试（含 close/delete 与 append 竞争的 40 次重复），所以这一半立足的是形状论证而不是失败复现；纳入它是为了让「一份日志一个写者」在整个包里一致。代价是实测的，不是估计：message 每次 4 KiB append 从 9.5µs 变 14.5µs（+5µs，281 vs 432 MB/s），storage 约从 295 MB/s 变 340 MB/s（约快 20%）外加每个 Store 一个常驻 goroutine；两条路径都远未到上限（交互式 shell 约 0.05 MB/s），所以这个代价被记录而不是被当作否决理由。偏移会**静默**出错（丢一次 append 仍留下一个大小看似合理的文件），因此并发测试把每个返回的偏移读回来核对其中确是那个写者自己的字节，而不是数字节数。

  同一轮里 `buffer` 的等待从 `sync.Cond` 改为通道：一次等待读曾要两个 goroutine（调用者，外加一个只为让定时器或 context 能调 `Cond.Broadcast` 而启动的帮手，因为 `sync.Cond` 只能无超时等待），现在只要调用者自己一个，select 在截止时间、context 与写者每次变更都会关闭的唤醒通道上。实测每次 4 KiB 等待的 goroutine 从 2 降到 1、分配从 5 次 410 B 降到 3 次 248 B；空等的墙钟时间不变（那就是超时本身加调度噪声），**截止精度也没有改进**（两者对 5/50/200ms 都平均超时约 375µs），所以这里只声称「等待的代价更低」而不是「超时更准」。唤醒通道在锁仍持有的时候读、释放锁之后再处理，因此变更不可能落在等待者的检查与等待之间；被无关变更唤醒的等待者会重新检查再等，与 `Cond` 需要的循环相同。

- **`session_start` 与 `POST /api/sessions` 不再固定 sleep 100ms**：那 100ms 读起来像「给 shell 一点时间稳定下来」，但它不可能在做这件事，也没在做别的事——sleep 之后被读的任何东西在 sleep 期间都不会变（响应由 `sess.ID`、`PrimaryShellID`、profile 名与 `sess.PID` 构成，前三个在 `Create` 返回时就固定了，第四个恒为 0）。实测首个输出在 `Create` 之后约 240ms 才到，所以这 100ms 即便在它被加入时也从不保证输出就绪；而真正要紧的输入**完全不需要等待**：`Create` 返回后立刻发输入会被接受并回显，往返约 225ms 是它自己的。因此它只是给两种入口的每次会话创建都加了 100ms 延迟。让移除安全的性质现在是一条测试（`TestSession_InputWorksImmediatelyAfterCreate`）：`Create` 返回的那一刻就发输入并要求进程收到它——这是防止「稳定延迟」被重新引入的锁。该测试随后又修了两次平台问题：unix 分支原用 `/bin/cat`，它只是把行回显成 `hello`，而断言等的是 `GOT_hello`，于是测试等满五秒后失败在「立即输入从未到达进程」上——正是它存在要反驳的那件事；现在两个分支都用一个**会应答**而非仅回显的命令（POSIX 的 read 循环打印 `GOT_`，PowerShell 同理），并且注释写明为什么必须应答而不能回显。

- **`api.Session.PID` 被移除**：它从未被赋值过，所以每条会话记录、每个 `session_start` 响应和每张 Web UI 会话卡自该字段引入起就一直报告 `"pid": 0`；`docs/api.md` 的示例写着 12345，让这件事看起来像「一个真实的值出了问题」而不是「一个装不下值的字段」。根因不可修：进程跑在 SSH 连接的另一端，而 SSH 不会把它的号码报回来，这里任何值都只能是常量，所以诚实的修法是删掉字段而不是塞进一个编出来的数。守护进程自己的 `InstanceInfo.PID` 是另一个字段、持有真实的 `os.Getpid()`，两者容易混淆，因此改动只限会话路径；每处剩余位置都注明了字段为何不存在、以及怎样拿到真正的 pid（问 shell 要 `$$`），避免它作为疏忽被重新引入。

- **测试与 CI 只有一条命令，并补上「检测器看不见的竞态」**：`make test` 与 CI 曾在作用域与参数上都不同（`./...` 无超时 vs `./internal/...` 120s），且两边都没开竞态检测。现在两者逐字节相同——`go test ./... -count=1 -shuffle=on -race -timeout 240s`——所以 CI 失败可以用它打印的 shuffle 种子在本地复现，且 CI 覆盖整棵树（含根包的测试）。三个 CI job 都开了 `-race`（`CGO_ENABLED=1`，三个 runner 镜像都自带 gcc，windows-latest 是 15.2.0），纯 API 构建那一步也开。本地 `make test` 每个 target 只探测一次工具链，在缺 cgo/C 编译器时降级为无 race 并打印提示，`RACE=0/1` 可强制任一边；探测是一个递归变量，从不展开它的 target（build、dist…）不付任何代价。新增 `make test-stress` 覆盖 `-race` 看不到的竞态——文件系统/生命周期竞态，碰撞发生在磁盘上而不是内存里：`-cpu=1,2,4` 把 goroutine 挤到一个调度器上、按满载 CI runner 的样子把拆卸与后台写入者交错，`-count` 重复、`-shuffle` 重排。它正是复现出 session 包 TempDir 竞态（本机 30 次里 28 次）的那个工具，而普通 `-count=15` 从未抓到过。对应的生命周期清理模式（`t.Cleanup(m.Delete(id))` 要注册在 `t.TempDir` 之前）记入 `docs/agents/testing.md` 与 AGENTS.md。

- **行尾统一为 LF，并把策略写进仓库**：开发在 Windows、CI 在 Linux 与 macOS，一个文件的行尾取决于最后保存它的人。`.gitattributes` 现在声明 `* text=auto eol=lf` 并对在用扩展名显式标注 `text`，所以任何机器上的检出都一样，未来的提交也无法重新引入漂移。一个以 CRLF 提交的文件（`internal/webui/ws.go`）与两个混合行尾的设计文档被归一；另外四处与行尾无关但同样只有一行的 gofmt 问题（文件末尾缺换行、`_ ,`、字段错位、行尾空行）一并修掉，因为它们是同一类问题且否则会一直脏着。整棵树现在 gofmt 干净。没有一行 Go 逻辑改变。

- **代码按行为拆分，而不是按大小切**：十个文件承载了仓库大部分生产代码（`handlers.go` 1710 行、`session.go` 1518、`handler.go` 1466、`shellrail.go` 830、`store.go` 749、`bridge.go` 653、`server.go` 637、`manager.go` 628、`forward.go` 546），根目录的 `main.go` 965 行同时装着 serve 路径、daemon CLI、stdio 桥与 auth-hash 生成器。现在最大的文件 420 行。两次拆分都是**纯搬移**（没有声明被新增、删除、改名或修改，方法保持接收者、标识符保持可见性、包边界未变），并且是按行为切分，所以读者落到一个主题上而不是许多主题的切片。搬移经过机械核对而不是目测：每个原文件按声明区间重建后逐字节比对（9/9 与 8/8 完全一致，这正是区间平铺整个文件的证明），随后用 AST 审计把每个声明与当前包对照（internal 各包 374 个、根目录 27 个、其余包 216 个），没有丢失、没有改变、没有凭空多出。

  另有八个 104–367 行的函数各自装着两件以上不相关的事，按代码里本来就有的接缝切开：`ws.go`（连接 vs 终端输出流，输出侧移入 `wswatch.go`）、`handleDownloadFile`（问的是哪个字节窗口 / 从 termcp 主机流式发送 / 经 SFTP 流式发送，各自成函数，handler 21 行）、MCP 的 `New()`（组装服务器 vs 内联声明全部 31 个工具，表移入 `registerTools`，231 行逐字节一致、31 个 `AddTool` 顺序与名字不变，`New` 89 行）、`handleEditSSHConfig`（两段 `if v := getString(...)` 之间的四条语句，`applyEntryEdits` / `applyJumpEdits` 各接一段）、`handleReadOutput`（尾窗 / 定位字节区间 / 活游标三种读共用一个结果形状，改为 `parseReadParams` + `readOutputWindow`；这一处**不是**纯搬移且不作此声称）、根目录 `main()`（读命令行 vs 构建运行时并服务到停止，`runServer(cfg, idleTimeoutArg, idleTimeout, isDaemonChild)` 接后半，四个参数由 `.pi-tools/freevars` 走 AST 得出而非猜的）、`session.New`（141 行里 53 行在回答「这个会话跑在哪里」——进程自己的 loopback sshd 还是真实远端，`dialTransport` 回答它并报告选中的端点；这次搬移把两条 revoke 路径放在一起，因为 internal 拨号会铸造一次性凭据，拨号失败与握手失败都必须撤销它，否则服务端的 pending map 会为每次失败尝试留下一个死条目直到进程结束）、`sshserver.handleSession`（会话的一生 vs 启动进程这一步，`startProcess` 报告是否启动成功）。

- **`shell_detect` / `shell` 等低频工具面与文档同步**：`docs/api.md` 新增 `/api/connections/batch` 两节、`temporary` 语义、`index` 字段、会话记录新增 `ssh_config` 且不再有 `pid`，以及定位符在两个面上的差异（MCP 处处接受、HTTP 路径/查询参数只接受裸 id、写操作的 `ssh_config` body 字段接受 entry 定位符）——这个差异是刻意的，定位符含 `#` 与 `:` 本来也无法安全地放进 URL 路径。`docs/api.md` 在 `internal/webui/assets` 里的副本由 `TestSyncedDocsMatchSource` 保证与源文件一致。

### 修复

- **连接编辑对话框里，除内置 `internal` 外的 profile 又能改名了**：名字输入框对所有编辑场景都被设成只读，于是「编辑主机」打开后名字填着却不接受输入，看起来像被禁掉而不是改名功能没了。后端一直支持：保存时用旧名作 `?from=` 调 `PUT /api/connections/{name}`，store 改名并让持有该 profile 的会话跟着走。只读条件是 `!!edit`，而它上方的注释只为内置 `internal` 辩护（那个名字是寻址内置回环连接的唯一方式，改了就没人再找得到），需求是「锁 internal」却写成「锁所有编辑」。现在锁的只是 `internal`，其余 profile 与新建都可编辑。新增回归测试在 node 里跑真实的 `openConnModal` 断言四种场景的最终 `readOnly`（不是字符串匹配），并经变异测试确认两个方向都会失败。

- **审批模式可被定位符绕过（最严重）**：审批闸门（`gateOperation`）用**原始参数**查会话，查不到就「不拦截」，而 handler 随后自己把同一个参数解析成功并执行操作。结果：同一个受审批保护的写操作，用裸 id 写会被挂起等人工批准，**换成定位符就直接执行了**（探针实测：`file_write` 裸 id → 进审核队列、文件未创建；`termcp://#<sid>` → 文件立刻创建、队列为空）。`file_write` / `file_delete` / `file_rename` / `file_mkdir` / `file_perm` / `file_link` / `file_fs` 与 `forward` 八个写操作全中。闸门与它保护的操作现在走同一条解析，八个场景全部转为正确行为。

- **定位符在若干 MCP 工具上「成功」了但什么也没做，或直接拒收**：
  - **`shell_close` 直接拒收定位符**（报 `shell_not_found`），尽管同一个定位符在 `shell_resize` / `shell_reader_register` 上都能用。
  - **`session_terminate` 更糟：它“成功”了但什么也没做**。它用定位符解析出会话，却把**原始参数**传给 `Manager.Terminate`——那里找不到 id 就静默 no-op，于是工具回 `{"success":true}` 而会话仍在跑。假成功比报错危险：调用方以为资源已经关了。（`session_delete` 则因把定位符当存储路径名校验而被拒。）
  - **forward 把定位符当 `session_id` 存进注册表**（`internal/forward`），而会话 DEAD 时的级联回收是按真实 id 匹配的——这个本地监听端口会活过它所属的会话，成为一个没人能再关掉的死端点（实测复现：terminate 后 `forward(list)` 仍在）。
  - **`shell_notify` 同病**：规则把定位符存成 `ShellID`，于是（a）退出 watcher 按真实 shell id 的级联清理找不到它，定时器为已不存在的 shell 继续跑；（b）`channel="resource"` 广播的 uri 变成 `termcp://shells/termcp://#<sid>:2`，这个名字不对应任何东西。
  - **`message(action=list)` 静默返回空转录**：marks 用原始参数去读日志，定位符指向一个不存在的日志文件，于是“没有输出”与“读错了位置”无法区分。
  - **`forward` 的三个创建动作在无 forward manager 的部署（`-tags no_webui` 纯 API 构建）里会 panic**（nil 解引用），而同一工具的 `list`/`close` 都做了 nil 检查。
  - **`file_stat` / `file_urls` 把定位符回显进 `session_id` 与 URL**：`download_url` / `upload_url` 直接用原始参数拼路径，得到 `/api/sessions/termcp://#<sid>/files/download` —— 一个含 `#` 和 `://`、指向不了任何会话的 URL。

- **HTTP 的 `ssh_config` 字段也接受 entry 定位符**：`POST /api/sessions` 的 `ssh_config` 之前会直接送去 profile 存储校验名字，于是从连接卡片复制的 `termcp://rock64` 在 MCP 的 `session_start` 能用、在 curl 里却报 `invalid ssh config name`。它是 JSON body 字段（不是 URL 路径），`#` 与 `:` 在这里没有歧义，所以现在与 MCP 一致：接受 `termcp://<entry>`，解析成 profile 名；传入 session/shell 定位符仍报错并提示改用 entry。

- **读取路径不再继承写路径的状态检查**：`message(action=list)` 显式给 `shell_id` 时会在已关闭（DEAD）会话上报错，而只给 `session_id` 时却能正常读——同一个读操作因为写法不同而两种结果，原因是它复用了写路径的 `requireShell`（后者必须拒绝已死会话，避免写进已关闭的 transport）。marks 存在 `log.bin` 里，本来就活过 transport，现在读路径用自己的解析（不检查会话状态），两种写法一致可用。**裸 session id 读取保留为“频道 1”语义并写明**：`shell_output(shell_id=<裸会话id>)` 仍按 `PrimaryShell()` 判断走活缓冲区还是持久化日志，与 `:N` 路径改用的 `HasLiveShells()` 不同。这是有意保留而非遗漏：裸 id 问的是“1 号频道”，若因为它恰好不在世而改答另一个活着的频道，就是在回答另一个问题。

- **裸 `session-<id>` 被误判为定位符（#73 后续）**：`LooksLike` 声称 `session-abc123` 是定位符，但 `Parse` 把它当成 **entry 名**（`KindEntry`）——也就是说一个 profile 名会被拿去当会话 id 使。而 profile 名与会话 id 共用同一命名空间：ssh_config 名字允许 `session-` 前缀，所以 `session-foo` 可以是一个正当的 profile。现在约定收紧为：**裸名字（无 scheme、无 `#`）不是定位符**，保持原来的意义；只有显式会话写法（`#<id>`、`termcp://#<id>`、`termcp://<entry>#<id>`）才按会话解析，`session-` 前缀在这些位置剥掉。新增 `TestLooksLikeAgreesWithParse` 把 `LooksLike` 与 `Parse` 的类型判定逐个对齐锁定，并显式覆盖 `session-foo` 作为 profile 的正当性。

- **`shell_output(offset=0, max_bytes=0)` 会把进程打挂**：`ByteRange` 收的是绝对偏移、报告的是绝对总长，但它返回的窗口取自 `master`，是相对的；压缩正是分开这两者的东西（丢掉 `master` 的前缀会把它加进 `baseOffset`，于是绝对总长涨过 `len(master)` 而 `master` 变短）。夹取用的是绝对总长，所以「从绝对总长推出的窗口」——正是调用方读「一直到流末尾」时会做的事——向切片表达式要了比 `master` 更多的字节，边界检查直接 panic（`slice bounds out of range [:12582912] with capacity 3211264`）。这条路径**有文档可循**：`shell_output` 的 `max_bytes` 文档写着「0 = 不限」，handler 把它变成 `max = int(total - offset)`，于是对已经压缩过的会话调一次「从头读全部」就会杀掉进程——而且没有任何东西接住它，因为 MCP 服务器当时不是用 `WithRecovery` 建的：每个会话、每个浏览器标签页一起消失。同一个「量级错位」还有更安静的第二形态：当相对起点夹到 0、而 n 仍装得进 `cap(master)` 时，切片表达式靠容量而非长度成立——不 panic，调用方拿到 n 个它以为是终端输出的零字节。静默损坏比崩溃更糟，所以两种都有测试覆盖而不只是显眼的那一种。

- **工具 handler 里的 panic 不再杀掉进程**：mcp-go 在它自己的 goroutine 上派发工具调用（streamable-HTTP 与 SSE 服务器把每个请求交给各自的 goroutine），所以没有任何 HTTP handler 的 recover 能接住它，它上面的东西也都不会跑 defer：每个会话、每个浏览器标签页与守护进程的 HTTP 监听一起死掉。已核实而不是假设——去掉这层中间件会让一个调用 panic 工具的测试中止测试二进制。中间件是手写的而不是用 `mcpserver.WithRecovery()`，因为两者对「客户端该看到什么」意见不同：`WithRecovery` 返回普通 Go error，mcp-go 把它变成 JSON-RPC 协议错误（-32603）并把 panic 值当作消息——那会跳出这里其他失败都遵守的 `error_code` 契约，于是按该字段分支的客户端无事可分，而 panic 值通常是点名内部文件的运行时消息。所以两个受众拿到不同的东西，这正是该改动的意义：**客户端**收到 `{"error_code":"internal_error"}` 作为一次普通失败的工具结果（消息说明这是 termcp 自己的故障，因为对己方的 bug 说「参数非法」会把 agent 送去纠正输入；panic 值刻意排除，它点名内部实现）；**运维**在 Error 级别拿到 panic 值、`debug.Stack()` 与工具名。只恢复不记日志等于把一次响亮的崩溃换成一次安静的错误回答，所以那行日志是契约的一部分而不是点缀。两半都通过真实的 streamable-HTTP handler 端到端断言。这层中间件在所有工具中间件的最外层，所以日志包装器内部的 panic 也覆盖到——这是刻意的顺序而不是注册的偶然。它是安全网而不是任何具体 bug 的修复：被恢复的 panic 仍然是 bug，那行日志才是让它可被找到的东西。

- **整个页面不再能上下滚动**：NetHub 侧栏把自身高度上限写成 `calc(100dvh - 134px)`，而那 134 是「上下占用」的手算值——顶栏 57、dock 上内边距 16、间距 8、触发键 50、dock 下内边距 16，**实际合计 147**。少了 4px，于是侧栏恒定高出 13px，文档自己长出滚动条。它是**常数错、不是内容错**，所以很难看出：节点 30 个与 60 个溢出量都是同样的 13px，侧栏为空时也照样滚（均在 headless Chrome 中实测）。改为 147 后，700/900/1000/1400px 视口与 0/6/30/60 节点组合下页面滚动量全为 0，折叠态同样为 0。同时删掉 `.dock` 上那句`min-height: calc(100% - 52px)`：它把一个猜的顶栏高度从一个本就解析为 `auto` 的百分比里减掉，**从未生效**，只是看着像把 dock 压在视口内。新增 `TestNetHubSidebarKeepsThePageFromScrolling`：把 147 的每一项分别钉到拥有它的规则上（顶栏 padding、dock padding、触发键高度、面板间距），并要求面板与折叠轨**共用同一个常数**——两个数字正是当初 134 与 147 并存的原因；已验证把 147 改回 134 会让该测试失败。

- **rail 与终端文本错位**：行↔字节映射的服务端模型有若干处与真实终端不符，累积起来让格子落到离文本很远的地方。
  - **`height` 不再被 `count` 抬高**：`/rail` 曾用 `if height < count { height = count }` 把模型的屏幕高度补到请求的窗口大小。客户端为了「滚动落在余量内只重绘、不请求」会一次要屏幕两侧各一屏的余量，于是模型以为自己有 121 行屏幕，`ESC[H`／`ESC[2J`／`ESC[K` 这些「相对屏幕」的序列全部按错误的屏幕原点执行，`clear` 更是从错误的位置擦掉一整屏。现在 `height` 就是终端高度（仅省略时回落到 `count`），窗口大小不再影响布局。
  - **`ESC[3J` 现在会裁剪并重编号**：这是 `clear` 实际发出的「擦除已保存行」，xterm 收到后把滚动缓冲整段丢掉、只留一屏，并让幸存行的编号整体下移。模型此前完全忽略它，于是它继续描述一个终端已经没有的缓冲——实测某个真实会话：模型 122 行、xterm 25 行，每个格子偏了约四屏。等价地，退出全屏程序后的行号也一并归位。
  - **缓冲上限是 `scrollback + height` 而不是 `scrollback`**：xterm 的行缓冲按「配置的 scrollback 加上当前屏幕」来定容（`getCorrectBufferLength`），模型少留一屏就会让长会话靠后阶段的每个行号固定偏掉一个屏幕高。
  - **行号就是终端自己的行号**：模型去掉了内部的行号偏移，`rows` 的下标即 `viewportY` 坐标系里的行号，与 `/rail` 的 `top`／`total_rows` 契约一致，裁剪时整段前移而不是留下漂移。
  - **窗口外的 clear 不再让已答的窗口过期**：端点曾「光标越过请求窗口就停止重放」，但行不是光标离开就算定稿的——更靠后的 `ESC[H` 会改写已「越过」的行，`ESC[3J` 更是把整个滚动缓冲丢掉并重编号。于是窗口之后出现一次 `clear` 时，返回的 25 行全部指向已经擦掉的文本（实测）。现在一律重放到日志末尾，按最终编号回答窗口。这个「优化」本来也几乎不省：流式输出时视口就在日志底部，`top+count` 已在末尾，循环照样读到底；它唯一省下的就是视口停留在滚动历史里的情形，而那正是它答错的情形。
  - **行裁剪改为摊销 O(1)，大日志不再卡住 rail**：`trimFront` 原用 `append(rows[:0], rows[drop:]...)` 整段搬移——在 10 万行容量下每滚掉一行就 memmove 1.6 MB，20 MB 日志实测重放要 **7.2 秒**（纯拷贝，不是解析），这段时间里 rail 要么不响应、要么一直显示上一次的格子。现在改为切片前移，由 Go 的扩容来摊销那次拷贝：同一条 20 MB 日志从 7.2s 降到 **0.19s**，60 MB 约 0.59s。
  - **超过一个读取块的日志只被回放了第一块**：`OutputByteRange` 的第二个返回值是日志的**总长度**（那是为了区分「空流」与「被截断」），而读取循环把它当作「本块结束位置」赋给了游标，于是读完第一个 256 KiB 块后游标直接跳到日志末尾——任何大于 `shellRailReadChunk` 的日志都只按开头那一块推导，后面已经滚过去的行全都描述错，最新输出没有格子。现在按实际读到的字节数推进。
  - 校验方式是把同一条日志分别喂给 Node 里的 xterm.js 与本模型，逐字节比对光标所在行：400 个合成会话、323053 次比对、行文本 9636 行全部一致（真实 `log.bin` 亦逐字节一致）。另有 `TestRowLayoutAgreesWithXterm` 作为常驻差分测试：76 个用例（含生成会话）、19335 次字节位置比对，严格要求每个字节所在行与最终光标一致，行文本则只对「未被回车/光标寻址/退格改写的行」要求完全相等。

- **rail 比真实输出「短一截」**（流式输出时反复出现）：客户端判断「手上这份布局是否已覆盖屏幕」时用了 `spans.length`，而 `spans` 是按请求的 `count` 补齐的数组（末尾不足的行是 `null`），它表示**要了多少行**，不是布局真的有多少行。流式输出时取回一份「当时还没写到这里」的布局后，这个判断会认为窗口已覆盖，于是**不再重新请求**，最新几行永远没有格子——实测每秒采样都短 1–5 行，直到屏幕滚出那个假覆盖范围才补上，然后再次发生。现在覆盖判断同时受 `total_rows`（绝对行号）约束，超出布局真实范围就不再算覆盖，会重新取。

- **rail 改为「并排」而不是覆盖终端**：轨道此前绝对定位在终端右缘之上，压住最后几列文本，还占着滚动条的 gutter（想拖滚动条会点到轨道）。现在 `--term-rail-w`（桌面 14px、触屏 22px）在 `.shell-channel-body` 上预留成独立一列，终端盒（含滚动条）仍占满整个 body，`fitShellTerminal` 按 `--term-rail-w + --term-rail-gap` 少算相应的列数，因此顺序是「文本 → rail → 滚动条」：滚动条留在它原本最右侧的位置，文本在它之前结束，中间是 rail。悬停标签与详情卡改从轨道左侧展开，回到终端上方，回到底部的按钮同样避开这一列。预留是无条件的：若随标记有无而出现／消失，终端宽度会跟着变，PTY 与整份行映射每次都要重排。

- **输入标记只在提交一行时写入**：v0.2.3 里 `WriteStdin` 成功就记一条零长度标记，于是「开始打字」这个时刻本身成了区段起点——从那一刻起的所有字节（包括别的命令正在输出的内容）都被算进这段输入，后面的输出区段被吃短（实测：输入 `sdfaf` 加 5 个退格，产生一条 27 字节的 `i` 区段，把提示符和回显都圈了进去）。现在只有回车（或 ctrl+c/d/z）才写标记：一行 = 一条标记，未提交的按键只用于通道状态，不进日志。密码仍然不进日志——终端不回显就没有字节可存。

- **两个数据竞争与一个 fixture 抖动（`make test -race` 抓到）**：
  - **`internal/daemon`**：`NewIdleWatcher` 在未持锁的情况下用 `time.AfterFunc` 武装倒计时，而回调的 `expire()` 会取 `w.mu` 并写同一组 `w.timer`／`w.gen` 字段。`AfterFunc` 返回的那一刻定时器就是活的，所以一个很短的超时可以在构造函数发布它所读的状态之前跑进 `expire`——对同一个字两次无序写，`-race` 无论它们执行得多远都会报告。这正是 `idle_test.go` 里 200ms watcher 失败的原因。现在倒计时在 `expire()` 所取的锁下武装，因此定时器只有在它的状态完整之后才可达。
  - **`internal/sshserver`**：`handleSession` 结尾的 `sess.Signals(nil)` 与库从两处读取同一槽位的读没有顺序——请求循环（持会话锁）与它在「信号在 channel 注册之前到达」时启动的重放 goroutine，而那个重放 goroutine **不持锁**读取该槽位。这是常规而非罕见路径：客户端可以在 exec 被接受与 `sess.Signals(sigCh)` 之间发信号，请求循环把它缓冲下来，注册时重放。这就是 `TestRace_ConcurrentTerminate` 报出的那一对。现在槽位只写一次、永不重写；由于之后没有别的东西会读这个 channel，转发器在子进程存在之前就启动——因此请求循环不可能在持会话锁时阻塞在向它发送上——并一直排空到 `sess.Context()` 被取消，那是库停止发送的唯一时刻。进程通过 `atomic.Pointer` 而不是直接读 `cmd.Process` 拿到它，后者会与 `Start` 里的写竞争。
  - **`internal/mcp`**：`TestShellNotify_RegisterListUnregister` 也间歇失败，但在 HEAD 上同样失败，所以不是上面两个修复造成的。`startTestSession` 跑的是一个 `echo` shell、立刻退出，而 `OnExit` 会级联清掉正在退出的 shell 的规则，于是规则可能在注册与注销之间被扫掉，测试就失败在一个与它要测的东西无关的 `rule_not_found` 上。fixture 改用 `testShellIdleArgs()`——它本来就是为这个隐患记录在案的：改后 12 次 0 失败，改前 10 次里 4 次失败。
  - 两个竞态各有一条刻意制造碰撞的回归测试，且各自在修复被回退时于 `-race` 下失败：一纳秒的倒计时把回调落进构造窗口内，而在 exec 之前发信号会留下被缓冲的信号，于是注册 channel 时启动重放。

- **Windows PTY 生命周期上与库抢跑（两个只在 Windows 出现的数据竞争）**：两者都由 `make test`（`-race`）发现，且在 macOS/Linux 上不可见，因为写入者在 charmbracelet/ssh 的 Windows 构建里（`pty_windows.go`），并且只通过 ConPTY 触及 conpty 未加锁的几何缓存。
  1. `cmd.ProcessState` 每个 PTY 会话被写两次。`pty.Start` 在 Windows 上不通过 `exec.Cmd` 管理子进程；库自己的 start goroutine 会回收 `cmd.Process` 并写 `cmd.ProcessState`，而 `handleSession` 同时在调 `cmd.Wait()`——同一个字段两个未同步的写者。竞态中输的那一方读到 nil 状态，所以它必须回落到 127 而不是子进程的退出码。该机制被直接确认（对已完成的 `cmd.Wait` 再取一次 Process/Wait 会返回 nil 状态，而库是无条件赋值的），但没有端到端观测到：`exec.Cmd.Wait` 自己的「Wait was already called」保护挡住了常见交错，只剩这一侧先赢、库随后写 nil 的窄窗口。
  2. `conpty.ConPty.size` 同时被两个窗口变更消费者写：库的 winch 排空与 `drainWindowChanges`（它是有意并行跑的，见 `3f3ed5a`）。两者都调 `Pty.Resize`，后者把新的几何缓存进那个未加锁的字段。

  现在 Wait 与应用按平台分流，Unix 保持既有行为，Windows 路径不再触碰库拥有的状态：`waitChild` 在 Unix 上用 `cmd.Wait()`，在 Windows 的 PTY 上等它自己对同一进程的句柄（`os.FindProcess(pid).Wait`），不读任何库拥有的字段，退出码经 channel 传回，因此不需要共享字段——这件事能成立依赖一个上游怪癖：x/conpty 从不关闭 `Spawn` 返回的进程句柄（只关线程句柄），所以内核进程对象与 pid 活得比库的回收更久；这个依赖就地写明，回落路径现在会记日志而不是静默报告 127，`TestServer_PtyExitCode` 是这道护栏响亮的那一半（模拟那个句柄被关闭时验证它以「reported exit code 127, want 42」失败）。`applyWindow` 在 Unix 上保留 `pty.Resize`（一个 ioctl，没有共享 Go 状态），Windows 上直接对 PTY 句柄调 `ResizePseudoConsole`，绕过几何缓存——那个缓存是给 `ConPty.Size` 用的，而没有任何东西调它，句柄在分配时就固定且这个 Win32 调用是线程安全的。两个消费者都保留：丢掉我们自己那个会重新引入 `3f3ed5a` 修掉的 macOS resize 丢失。Windows 上此前没有回归覆盖，现在补上：`TestServer_PtyExitCode` 断言 PTY 会话报告子进程的真实退出码；`TestSession_PtyResizeReachesChild` 不再跳过 Windows（原先用 `stty`），改为通过 PowerShell 的控制台 API 读几何，并把数字包在标记里，使被回显的命令行不会被误当作答案——把 Windows 的 resize 重新路由回 `Pty.Resize` 会让 `-race` 经这条测试报出 `conpty_windows.go:159`。

- **退出 watcher 与 `t.TempDir` 清理抢跑（CI 上出现过两次）**：四个保留 DEAD 的生命周期测试把一个仍然活着的写入者交给了 `t.TempDir` 的 `RemoveAll`。`Terminate` 有意不等 per-shell 的退出 watcher（在那里 join 会让自然退出路径自死锁，因为正是 watcher 自己驱动 DEAD 转换），所以 watcher 的最后一次 manifest 落盘（`notifyExit` → `persistOne` → `SaveShell`，一次写入 shell 目录的 `atomicWriteFile`）会在 `Terminate` 返回后几毫秒才落地。紧接着结束的测试随后在清理阶段失败：一个 `.tmp-*`（或已改名的 manifest）出现在 `RemoveAll` 的目录列举与 rmdir 之间，于是以「directory not empty」中止。没有内存被触碰，所以 `-race` 看不见它；它两次上到 CI（runs 37486929684、37336490236），并在本机 `GOMAXPROCS=1 -count=30` 下 30 次复现 28 次。`Delete` 就是 join 点：`finalize` 在 `DeleteSession` 移除目录之前等 `watchWG`，而 store 的 deleted 集合此后拒绝任何掉队的 append。因此紧接 `Create` 之后、按 LIFO 早于 `t.TempDir` 注册 `t.Cleanup(m.Delete(id))`；对重启形状的测试要通过**第一个** manager 删除（它拥有带 watcher 的会话对象，恢复出来的副本没有）。

## v0.2.5 — 2026-10-01

### 新功能

- **stdio MCP 桥 + 按需后台实例**：给只能拉起本地子进程的 MCP 客户端（Claude Desktop 等）一条 stdio 命令——`termcp stdio` 前台按行读 stdin，把每条 MCP 消息转发到 HTTP MCP 端点，服务端回复（含通知）写回 stdout。端点是 `stdio` 后紧跟的可选值：不写就是本机 `http://<host>:<port>/stream`（streamable）；`sse`（或 `/sse`、或以 `/sse` 结尾的完整 URL）改用 SSE 传输——桥打开事件流，从 `endpoint` 事件学出消息 POST 地址；完整的 `http(s)://` URL 则指向任意 MCP HTTP 端点。桥是独立命令、纯转发，面向已在应答的实例：先跑 `termcp daemon start`（或直接 `termcp`、交给服务管理器）再用 `termcp stdio` 进桥；`termcp daemon stdio` 则是组合命令——一条命令先把后台实例拉起、再进桥（端点值直接跟在动作后，如 `termcp daemon stdio sse`；仅限落在 `--host`/`--port` 实例上的端点）；子命令必须写在最前、动作紧跟其后，动作写错位会被指回正确拼写（`termcp daemon start stdio` 会提示 `termcp daemon stdio`）。后台实例就是完整 Termcp（Web UI、REST、两种 HTTP MCP 全都在，浏览器打开即可旁观 Agent 正在驱动的同一批会话），日志落在 `<data-dir>/termcp.log`（追加写，不轮转）。Web UI 的 API / MCP / SKILLS 页（`/api.html`）在两种 HTTP 传输旁同步给出 stdio 的现成配置——mcpServers 的 `command`/`args` 与 `claude mcp add` 命令，`--host`/`--port` 随页面所在实例自动生成（回环默认值省略）。
  - **批量管道不丢回复**：`cat 脚本 | termcp stdio` 这类整批写入后立刻关闭 stdin 的用法也能取回全部回复再退出——streamable 侧首条消息按序转发、等 initialize 响应带回会话 ID 之后其余才并发（此前后续消息会抢在会话建立前发出，被服务端以 404 Invalid session ID 拒绝）；SSE 侧登记未答复的请求，EOF 后等到每条回复都出现在事件流上（此前 EOF 会立刻拆流，整批回复丢失、进程静默退出）。
  - **凭据不被接受在启动前就说清楚**：本地端点的预检除「有没有实例」外还检查认证——实例要求认证而桥未带（或带错）凭据时，直接提示 `pass its token with --auth-token, or its hash with --auth-hash` 并退出，而不是让每条消息去撞 401。
  - **空闲自动退出（默认按动作分）**：`termcp daemon stdio` 拉起的实例在无连接、无请求满 30 秒后自动退出，`termcp daemon start` 拉起的实例默认不限时、运行到被停止为止（两者都用 `--idle-timeout` 调整、`0` 关闭）。倒计时数的是「在途请求」——WebSocket、SSE、streamable GET 流这类整个连接都阻塞在 handler 里的请求让它随客户端在线而存活，客户端断开后重新开始倒计时；倒计时自实例创建即开始，因此没人连过的新实例同样会退出。这是常规退出路径，走与 Ctrl+C 相同的优雅关闭（会话置 DEAD、日志落盘）；`--idle-timeout 10m` 调整、`0` 关闭，前台实例绝不自动退出。前台跑着的 stdio 桥同样算一条连接——initialize 之前桥以轻量心跳（GET `api/version`）刷新倒计时，会话建立后由桥的长连接接管，因此 `termcp daemon stdio` 不会在首批 MCP 消息到来前被自己拉起的实例甩掉。心跳间隔按**实例自己上报**的倒计时算（`GET /api/daemon` 带 `idle_timeout_ms`），而不是按 30 秒默认值假设，所以实例即便用 `--idle-timeout 6s` 这类短倒计时起，桥也 ping 得比它快。实例报 0（不限时）就不 ping。
  - **管理动作收在 `daemon` 子命令里，且全部走 HTTP 端点**：裸写 `termcp daemon` 列出动作（start / stop / status / stdio）并提示 `--help`，`termcp daemon --help` 展开完整参数与细节；`termcp daemon status` 被动汇报端点上的实例（pid/url/version/日志路径，其探针请求整体不计入活跃、不会把倒计时「喂活」——探针的每个请求都带 `X-Termcp-Probe`，包括在 `/api/daemon` 被 401 后回落到的公开 `/api.md`，所以对开了鉴权的实例做无凭据 status 也不会喂活它）；`termcp daemon start` 确保实例在跑——端点上有东西应答就复用，**手动起的实例同样算数**（提示它没有空闲倒计时、需在原处停止），否则拉起一个分离实例等它就绪；`termcp daemon stdio` 在此基础上再留在前台当 stdio 桥；`termcp daemon stop` 请求实例经 HTTP 优雅停机。子命令必须写在最前、动作紧跟其后（`termcp --port 9000 daemon start` 这类写法会被指正）。查找与停止都不查进程表：实例在哪里监听就能在哪里找到，跨 data-dir、跨平台都成立；只有守护实例接受 stop，手动实例被如实汇报而不被「猎杀」。
  - **服务端新增两个端点**：`GET /api/daemon`（是否守护实例、pid、版本、启动时间、日志路径、生效的空闲倒计时 `idle_timeout_ms`；受认证保护）与 `POST /api/daemon/stop`（仅守护实例生效，手动实例回 409；先回 200 再优雅关闭）。`docs/api.md` 同步记录。
  - **认证贯穿 daemon 与 stdio**：管理命令（status/start/stop）与桥都按配置出示凭据——明文 token（`--auth-token` / `$TERMCP_AUTH_TOKEN`），或只保留了哈希时用哈希串本身（`--auth-hash` / `$TERMCP_AUTH_HASH`）；哈希配置的实例同时接受哈希串作为凭据（与明文等同机密），因此 `GET /api/daemon`、`POST /api/daemon/stop`、`/stream`、`/sse` 在两种配置下都可用。凭据经环境变量传给后台实例，不进 argv。

- **Agent 现在知道实例地址，也就能把人指到对的地方**：客户端连进来的那个地址挂在 `tools/list` 里 `notify_user` 的工具描述上，Agent 因此能在该让人去看、去输密码、去批准某条复核命令时直接给出 URL，而不是说"打开 Web UI"却不给地址。选这条通道是因为它是**唯一保证送达模型**的：工具描述不到达，模型就根本调不了该工具；而 `initialize` 的 instructions 在 MCP 里是可选的、很多客户端直接丢弃，把随请求变化的地址塞进这份固定规则还会多出一个真相来源。也不提供 `termcp://instance` 资源：`termcp://` 是 SSH 主机/会话/shell 的定位符命名空间，那个 URI 会被解析成一台名为 `instance` 的主机配置。地址每次请求各算一次、不会重复追加：主机名取自请求本身（`X-Forwarded-Host` 优先，反代改写了 `Host` 时靠它兜住），协议由 TLS 或 `X-Forwarded-Proto` 判定；只有不带 `Host` 的请求（HTTP/1.0）才回落到绑定地址，因此 `termcp stdio` 桥这类走回环的客户端拿到的是回环地址。`resources/list`、`resources/read` 的返回 URI 与 `learn-api` prompt 里的地址同样按请求各算一次，同一个实例对同一个客户端只给一个地址；读取时按路径匹配回注册的 URI，所以客户端拿到的地址直接读回来即可。
- **会话生命周期命令支持批量（逗号分隔 id）**：`session_terminate` / `session_delete`（MCP）与 `DELETE /api/sessions/{id}`、`POST /api/sessions/{id}/terminate|/disconnect`（REST）的 id 参数接受逗号分隔列表（如 `a,b,c`；MCP 侧每项同样可以是 `termcp://` 定位符）。逐条独立执行、逐条返回结果（`ok` / `code` / `error`，code 为 `session_not_found` 或 `operation_failed`），单条失败不再中断其余——此前 Web UI 清理已结束会话与批量删除逐个发请求，中途一条失败（会话已被其他客户端清掉、Windows 上日志文件被占用）整条链就断，后面的全部不执行。单 id 的请求与响应契约完全不变（204/404 等）；Web UI 两处批量流程改为一次请求，部分失败时在提示里列出具体是哪几条。
- **纯 API 构建（`-tags no_webui`，`make build-api`）**：产物是 `dist/termcp-api-<os>-<arch>`，可与完整版并存。该构建不嵌入也不注册 Web UI——`/`、`/api.html`、`/static/*` 一律 404——只保留 REST、MCP、WebSocket 与两份 agent 文档（`/api.md`、`/skills.md`）；默认构建（`make build`）完全不受影响。CI 在三种平台上编译该变体并跑配套测试。
- **Web UI 标题旁显示构建版本**：`h1` 右侧由新端点 `GET /api/version` 填写版本号，与 `termcp -version` 的首行相同（HEAD 正好带 tag 时为该 tag，否则 `dev-<commit>`，脏工作区再缀 `-dirty`；`go build`/`go install` 则回落到 Go 工具链嵌入的模块版本——release tag 或本地检出对应的伪版本；`dev` 表示二进制里没有任何版本信息，`go run` 与 `-buildvcs=false` 都属此类，不代表源码未打 tag），脚本可据此判断实例版本而无需解析 CLI 输出；取不到就留空，不占位。浏览器标签页图标（Web UI 与 `api.html`）新增为与终端一致的 `terminal-shell.svg`。`docs/api.md` 新增第 13 节记录该端点。

## v0.2.4 — 2026-09-29

### 新功能

- **终端时间轴轨道（rail）**：终端右缘一条细轨，每个终端行一个格子，按该行内容的状态着色——绿色是 shell 输出，蓝色是人在 HTTP/WebSocket 上的输入，橙色是 AI 经 MCP 的输入；悬停（桌面）显示状态与时刻，点按（触屏）打开详情卡，给出时刻、距今、字节区间与长度。轨道只读：点格子不会滚动终端。
  - **行↔字节的映射由服务端推导**：`GET /api/shells/{id}/rail?cols=…&top=…&count=…&height=…` 把该 shell 的字节日志在指定宽度下重放进一个小终端模型——按列宽换行、回车覆盖、退格、制表、光标寻址、行/屏擦除、宽字符占两列——每个终端行得到它当前显示的字节区间（`spans`；该行没有字节则为 `null`，一个格子都不画），空行与输出的换行照常占格。同一响应体里附上覆盖这些字节的 marks 与总行数，画一条时间轴因此不用下载字节，也不用第二次请求。映射从不记录：重载的通道一次写入整个转录，缩放窗口又让每一行重排，记录下来的行号在那一刻就已过时——日志与宽度是它仅有的输入，所以每次请求按当时的宽度重新推导，加载、缩放、滚动走同一条路径。`cols` 必填（缺失或超出 2–1000 返回 `400`），`top`/`count`/`height` 越界回落到默认值；布局读取在窗口边缘停止，窗口以下的日志不再重放。客户端在终端有新输出与缩放时刷新，并有最小间隔兜底，持续输出不会变成请求风暴；取回的窗口在屏幕两侧各留一屏余量，落在余量内的滚动只是一次重绘，全屏程序占屏时轨道收起、退出后原样回来。
  - **一格是一行，不是一段字节**：进度条把一兆字节画进一行，慢速粘贴把两个字节铺成十行——按字节比例铺开的轨道会把这两者排反。一行上多种状态并存时取「Agent 输入 > 人的输入 > 输出」；复核决定（`q`/`A`）不夺走该行的颜色，而是以徽章出现在它判定那行的卡片上。
  - **一段输出带上产出它的输入的颜色的框**：最近一条前置输入（人=蓝、Agent=橙）给其后的一段输出描边，输出本身仍是绿色，因此「这段是谁的命令打出来的」一眼可读，而「这里有输出」不因此被稀释。框只包住整段——首行上边、末行下边——中间的行没有横边，一段命令的输出读起来是一个整体。颜色取自样式表里输入状态自身的值，`--assets` 改一处即可换色。
  - **窗口化取数，成本不随日志增长**：`marks` 端点接受 `start`/`end`，只回答决定该窗口的标记——窗口起点所在的一条、窗口内的每一条，以及作为最后一段终点的下一条（它不是窗口的区段，只是边界）；两个参数必须成对出现，半个窗口返回 `400` 而不是悄悄给出整份索引。服务端为此维护一份稀疏索引（每 64 条标记记一个 `log.jsonl` 内位置，只在内存中），窗口请求只读到窗口附近。200k 标记 / 97 MiB 日志下，整份索引约 12 MiB、约 0.36 s，一屏窗口是 KB 量级、亚毫秒级。`rail` 的 marks 走同一条平铺路径，两个端点不可能对「一段是什么」给出不同答案；不传参数的 `marks` 形状与语义完全不变。
- **shell 通道状态标签**：标签条上的 chip 从只显示「结束」变成实时状态——`输入中…`（人在打字）、`AI…`（Agent 在写）、`输出中…`（已提交，命令在跑）、`已完成`（数秒无字节）、`结束`。服务端为每次输入推送 `shell_activity` 帧（`shell_id`、`src`、`submit`），浏览器自己的按键也走这条服务端路径，而不是前端自己猜——Agent 经 MCP 的输入根本不会经过页面。`submit` 由服务端给出，因为终端字节流不划分行：重绘会输出换行与光标移动却不结束任何一行，靠看换行判断会把还在输入的行判成已提交；提交（回车）与 ctrl+c/d/z 这类结束一行的控制字符由输入侧知道真相。
- **`--assets`：外置静态资源目录**（默认 `~/.termcp/assets`，可用 `$TERMCP_ASSETS_DIR` 覆盖）：目录里存在的文件覆盖内嵌副本，目录里没有的文件回落到内嵌，目录不存在等于什么都没发生。Web UI 与 MCP 文档资源经同一个组合 FS 解析，因此改一处样式不必重新编译。路径存在但是文件（不是目录）时启动即报错，而不是带着一个永远不生效的覆盖继续跑。

### 改进

- **定位符相关的重复实现收敛到一处**：这一轮修复暴露出同一条规则被复制在多个包/多个 handler 里，任何一份漂移都会让「同一个字符串」在两个入口得到不同结论（#73 与审批绕过都是这个成因）。因此顺手收敛：`session.PrimaryShellIndex()` 取代 MCP 与 Web UI 各自私有的 `primaryIndex` / `primaryShellIndex`；`session.ShellIndexOutOfRangeError()` 统一四处「序号越界」文案（MCP 活会话、MCP DEAD 会话、MCP 读路径、REST `/api/resolve`），同一个定位符不会再因入口不同而收到不同解释；`api.LessShellCreationOrder()` 成为唯一的创建序比较器（`storage` 排序持久化快照、`session` 排序内存快照与位置回退共用），避免 tie-break 不同导致同一个 N 解析到不同频道；`session.IsInternalPrimaryShell()` 收拢「内部主 shell 的关闭是无操作」这条策略（MCP `shell_close` 与 Web UI `DELETE /api/shells/{id}` 共用），避免一个入口删掉另一个入口拒绝删的东西。行为不变，仅收敛实现。

- **`docs/api.md` 记录时间轴与新的 WS 帧**：新增 `/rail` 一节——查询参数、`spans`/`marks`/`total_rows`、模型能精确到什么、备用屏为什么什么都不画；`marks` 一节写明窗口参数与两种取数的成本差；WS 帧表补上 `shell_activity`，`terminal` 帧不再携带日志字节区间——能记录的映射都会在重载或缩放时过时，行映射由 `/rail` 推导。

### 修复

- **输入标记只在提交一行时写入**：v0.2.3 里 `WriteStdin` 成功就记一条零长度标记，于是「开始打字」这个时刻本身成了区段起点——从那一刻起的所有字节（包括别的命令正在输出的内容）都被算进这段输入，后面的输出区段被吃短（实测：输入 `sdfaf` 加 5 个退格，产生一条 27 字节的 `i` 区段，把提示符和回显都圈了进去）。现在只有回车（或 ctrl+c/d/z）才写标记：一行 = 一条标记，未提交的按键只用于通道状态，不进日志。密码仍然不进日志——终端不回显就没有字节可存。

## v0.2.3 — 2026-09-27

### Breaking

- **会话不再决定容器的生死**：shell 的自然退出、手动关闭（哪怕关掉最后一个）都不再把 Session 翻为 `exited`/DEAD。Session 持有的是 SSH transport，端口转发、SFTP 和 `shell_open` 都只依赖它，因此“零 shell 但 `running`”是合法且可复用的状态；`exited` 只由 `session_terminate`、断线、server shutdown 产生。此前 `session_start(mode="pipe")` 的单次命令跑完就丢掉整个连接（连带关闭端口转发），现在需要显式 `session_terminate`。
- **模式（pty/pipe）改为 shell 级属性**：`session_start` 的 `mode` 只作用于它创建的首个 shell（`default_mode` 同理），后续 shell 由 `shell_open` 的 `mode` 决定；会话记录不再带 `mode` 字段。`shell_resize` 只接受 pty shell，对 pipe shell 报错而不是静默无效。

### 修复

- **Web UI 端口转发弹窗不再报“没有活动会话”**：弹窗打开时没有记录当前会话上下文，导致每次创建转发都被前端拒绝；现在恢复该上下文赋值（回归来自 v0.2.2 删除旧工具面板的改动）。
- **不再拿本机 PATH 去猜目标机的 shell**：`command` 为空时客户端曾用本机探测到的 shell（Windows 上常是 `C:\Program Files\WindowsApps\...\pwsh.exe`）作为 SSH exec 命令，远端 zsh 因此报 `command not found`。现在空命令按**命令优先级链**解析：调用方 command → profile 的 `default_shell` →（仅 pty）目标机自己的登录 shell。`pipe` + 空命令且 profile 无 `default_shell` 直接拒绝——pipe 通道没有登录 shell 可申请，猜一个只会把本机路径发到远端。`default_shell` 现在是该连接上**每个** shell 的默认命令，不再只影响首个 shell。

### 新功能

- **Web UI 新建 shell 通道改为按钮 + 展开菜单**：标签条尾部与空面板的 “+” 按钮为主键（直接新建默认 pty 登录 shell）+ 下拉箭头（向上展开菜单）。菜单可选 `pty` / `pipe`，选定后弹对话框填写命令：pty 留空即登录 shell，pipe 必填。对话框接受**命令行**（`ls -la`、`python -m http.server`），前端拆成可执行文件 + 参数再发请求——REST/MCP 接口收的仍是 argv，整行直接当作可执行文件会报 `executable file not found`。
- **主机配置表单按连接顺序排列**：凭据 → 本配置项（默认 Shell、默认审核）→ 网络路径（代理 → SSH 跳板链），跳板链置于表单最下方——它是最后真正拨号到目标的一段。内建回环配置只需隐藏网络路径部分，不再连带隐藏默认 Shell / 默认审核。

## v0.2.2 — 2026-09-25

### Breaking

- **会话输出改用追加式字节日志**：每个 shell 现在以 `log.bin` 保存终端看到的完整字节流，并以 `log.jsonl` 记录来源、时间和偏移；会话与 shell 列表直接从 `sessions/<session_id>/<shell_id>/` 目录树派生，不再维护 `sessions.json`、`messages/` 等重复索引。旧布局不会迁移、删除或继续读取，因此升级后旧会话不会出现在 `session_list` 中。所有时间戳统一为 Unix 毫秒；`message` 工具只保留 `action="list"`，内容改由 `shell_output` 按 offset 读取。
- **终端传输不再使用 base64**：WebSocket 与 REST 响应中的 `d` 现在是普通 JSON 字符串，客户端必须停止 base64 解码。磁盘上的 `log.bin` 仍保留原始字节；只有传输层遇到非法 UTF-8 时会显示为 U+FFFD。
- **删除 `GET /api/connection-templates`**：新建主机表单的默认模板由 Web UI 自己维护，服务端不再提供该端点。

### 新功能

- **复核模式：Agent 写入前由人审批**：可按会话开启，覆盖该会话的全部 shell。开启后，Agent 经 MCP 发起的终端输入、文件写操作和端口转发变更都会先进入复核队列；读取操作以及人通过 WebSocket / REST / Web UI 发起的操作不受影响。
  - `shell_input` 先暂存文本，`shell_key` 再把文本与结束键合成一条完整命令行，避免把一次命令拆成多次审批；裸 `Ctrl+C`、`Enter` 等按键仍可独立进入队列。文件与转发请求显示可读摘要和操作类型。
  - 每个请求由一名复核者批准或拒绝；AI 不能自行审批，也拿不到可用于审批的 `pending_id`。批准会立即执行原操作，执行失败返回 `409`；拒绝、过期、关闭复核或会话结束都会 fail-closed，未执行内容不会在之后恢复。
  - 复核面板由终端标签条中的锁打开，锁、会话标签和会话卡片都会显示待复核数量；点击审批通知会直接聚焦对应会话并打开面板。手机端标签条可横向滚动，复核入口不会挤掉会话标题。
  - 终端输入的复核状态写入对应 shell 的 `log.jsonl`（`q` 表示进入队列，`A` 表示批准并写入）；Agent 可用 `shell_notify` 等待审批结果，无需轮询。
  - 连接配置新增 `default_approval`，可让由该配置创建的会话默认开启复核，包括 Agent 创建的会话。内置 `internal` 配置也可保存这一覆盖项；未配置时默认关闭，损坏的覆盖文件会报错而不是静默放行。
  - 复核的边界是 MCP 写操作，不解析 shell 语义；`session_start(command=…)` 当前仍不进入复核队列。
- **Web UI 支持三种语言**：新增 English、简体中文和繁体中文（台湾用语），首次访问按 `navigator.languages` 选择，也可在标题栏切换并持久化为 Auto / ENG / 简中 / 繁中。切换语言不会刷新页面、重新请求列表或重建正在运行的终端。
- **触屏端专用工作区**：手机和平板按触控能力识别，终端使用全屏布局并适配旋转、动态视口和安全区；标题栏提供主机抽屉与实时会话切换。主机列表改为左侧抽屉，会话区直接出现在首屏，新增主机入口位于列表末尾。

### 改进

- **Web UI 导航与窗口交互**：桌面会话标签栏可拖动并记住位置；终端窗口初始尺寸会限制在视口内，四角均可调整大小。触屏端可在未开窗、最小化、折叠和全屏状态之间可靠地切换、恢复并置顶会话。
- **会话卡片语义更直接**：点击名称即可重命名，点击 session ID 即可复制；运行状态改为 ID 左侧的绿/红指示灯，选择框与名称归为一组。带 `session_id` 的通知支持鼠标和键盘直达对应会话。
- **错误信息始终可见**：连接失败和 WebSocket 重连提示移到可折叠区段之外，并可单独关闭；即使主机抽屉已收起或会话区已折叠，也不会隐藏关键状态。
- **前端资源模块化**：原本约 252 KB 的单文件 Web UI 拆为精简 HTML、独立 CSS 和按功能划分的 JavaScript 模块，便于浏览器分别缓存；同时删除无入口且与终端内 Files / Forwardings 重复的旧工具面板。

### 修复

- **SSH 客户端断开后不再遗留子进程**：内部 SSH 会话会在连接上下文结束时终止仍在运行的 child process，避免泄漏进程、goroutine 和 Windows PTY 句柄。
- **修复触屏端会话恢复与层级问题**：最小化不再销毁终端；全屏窗口可正确置顶；会话切换菜单使用最新服务端快照；主机编辑弹窗、加载提示和新增主机卡片在窄屏下保持可见、可点。

## v0.2.1 — 2026-09-20

### 新功能

- **`--disable-auth` / `TERMCP_DISABLE_AUTH_TOKEN`**：显式关闭 HTTP 认证，非 loopback 绑定也放行（此前无认证绑定非 loopback 直接启动失败）。用于录屏、演示、单用户工作站等 loopback-only 场景；启动日志降为 warn。与 `--auth-token`/`--auth-hash` 同时配置视为矛盾并直接报错，不做静默取舍。环境变量只接受 `1`/`true`/`yes`/`on`，`=0`/`=false` 等按未设置处理，避免误开。
- **`--mcp-defer-tools`（默认关闭）**：开启后才给 19 个低频工具（11 个 SFTP `file_*`、`forward`、`shell_resize`/`shell_detect`/`shell_notify`/`shell_reader_register`/`shell_reader_unregister`、`message`、`ssh_config`）打 `defer_loading` 标记，12 个核心工具永远立即可见。默认全 31 个工具带完整 Schema 一次列出——不支持懒加载的客户端、或经网关丢弃标记的链路（实测 Codex 0.155.1 + AxonHub 会吞掉带标记的工具，模型侧看到“零工具”）会因标记丢失而完全看不到这些工具。`Server.shouldDeferTool` 为唯一判定点，`TestDeferLoadingPolicy` 覆盖两种模式。

## v0.2.0 — 2026-09-20

### Breaking

- **非 loopback 绑定必须配置认证**：监听 `0.0.0.0`、局域网 IP 或非 `localhost` 主机名时，若未提供 `--auth-token` / `--auth-hash` / `TERMCP_AUTH_TOKEN` / `TERMCP_AUTH_HASH`，启动直接失败（此前允许无认证运行）。loopback 绑定保持无认证默认行为不变。
- **`session_start` 必填 `ssh_config`**：此前未传 `ssh_config` 时会隐式回退到 `"internal"`（本机 loopback），导致当调用方意在连远端主机但漏传配置（如只传了 `name`）时会误打开宿主机终端。现在必须显式指定 `ssh_config`（连宿主请显式传 `"internal"`，连远端传 profile 名称）；未传或为空时直接返回 `invalid_argument`（`ssh_config is required`）。
- **`shell_output` 统一游标读取**：唯一输出读取入口，活会话（内存缓冲）、已退出会话（保留缓冲）、已关闭/重启恢复会话（磁盘消息流）全部同一套字节流游标语义。新增 `offset`（无状态字节定位，配合 `start_offset`/`end_offset`/`total_bytes`/`has_more` 翻页）与 `tail_lines`（只取末尾 N 行，token 友好）；返回体新增 `source`/`session_id`/`shell_id` 等游标元数据。
- **删除 `history(action=get_transcript)`**：已关闭（DEAD）会话输出读取并入 `shell_output`（`shell_id=会话id或shell_id`），不再提供全量转录导出，避免一次性把整个会话拖入 LLM 上下文。随归档子系统一并移除 WebUI 的 `GET /api/history/{id}/transcript` 导出，翻页改用 `/api/shells/{id}/output-range`。
- **低频工具合并为 action 枚举**：`local_forward` / `remote_forward` / `dynamic_forward` / `list_forwards` / `close_forward` → `forward(action=...)`；`message_list` / `message_get` → `message(action=...)`；7 个 `history_*` 工具 → `history(action=...)`；5 个 `ssh_config_*` 工具 → `ssh_config(action=...)`（写操作通过 `--mcp-manage-ssh-configs` 开关）。
- **删除 9 个低频文件工具**：`file_chmod` / `file_chown` / `file_chtimes` / `file_readlink` / `file_symlink` / `file_link` / `file_truncate` / `file_realpath` / `file_statvfs` → `file_perm` / `file_link` / `file_fs`（各带 `action` 枚举）。
- **工具总数 31**：`history(action=get_transcript)` 移除、新增 `session_delete`（彻底删除会话），`shell_output` 新增 `offset`/`tail_lines` 两参数。

### 新功能

- **单一静态 Token 的 HTTP 认证**：新增 `internal/auth` 包 + 共享 mux 外层中间件，一次覆盖 Web UI、REST、MCP SSE、`/stream`、WebSocket。配置 `--auth-token` / `TERMCP_AUTH_TOKEN`（明文）或 `--auth-hash` / `TERMCP_AUTH_HASH`（`sha256-<salt_hex>-<digest_hex>`，`digest = SHA256(salt || token)`，服务端不落明文），二者互斥、flag 优先于环境变量。凭据按序尝试 `Authorization: Bearer` → `Authorization: Basic`（密码字段即 token，用户名忽略）→ `termcp_token` cookie（Basic 成功后自动下发：HttpOnly、SameSite=Strict，TLS 下带 Secure；解决浏览器 WebSocket 握手无法自定义请求头的问题）；全部失败返回 `401` + `WWW-Authenticate: Basic`（浏览器原生登录框，无自定义登录页、无 `/auth/login`）。校验用 `crypto/subtle` 常数时间比对，token 不进日志、不进 URL。新增 `--gen-auth-hash` flag：生成 token 的 salted SHA-256 哈希（供 `--auth-hash` 使用）后退出；token 取自参数，或在不带参数时从 stdin 无回显读取（不进 shell 历史）。文档同步更新 README（中英）、`docs/api.md`、`docs/architecture.md`、Web UI `api.html` 与 Docker 示例。
- **反向唤醒通知 `shell_notify`**（信令与数据分离）：新增 `internal/notify` 统一通知内核，支持 `event=output`（双沿触发：立即 + 2s 尾沿兜底）/`exit`（一次性，进程退出/SSH 中断）/`silence`（N 秒无输出，一次性）；双通道 `resource`（广播 `notifications/resources/updated`，uri `termcp://shells/<id>`）与 `sampling`（向**注册规则的客户端 session** 发送 `sampling/createMessage`，systemPrompt `termcp notification daemon`）；全局 1s 冷却阀防刷屏；`register`/`unregister`/`list` 三个 action，shell 退出/关闭/会话删除自动级联反注册（零协程/定时器泄漏）。MCP 层用 `AddTerminateListener` 与 forward 清理共存（不再互相覆盖）；sampling 在注册时捕获 `ClientSession`，解决定时器 goroutine 中无 session 导致发送失败的问题。Web UI 终端窗口新增 **Notifications 标签页**：实时列出该会话已注册的通知规则（event/channel/silence 秒数），可一键拆除；新增 `GET /api/notifications`（支持 `shell_id`/`session_id` 过滤）与 `DELETE /api/notifications/{id}`，规则变更经 `notify.Manager` 回调广播实时刷新。文档：`docs/mcp-tools.md` 新增 `shell_notify` 章节，README 特性表补充。
- **资源 URL 寻址与复制按钮**：为 Termcp 资源定义统一的 URL 寻址——entry `termcp://[entry_name]`（如 `termcp://internal`）；session `termcp://#[session_name]`；shell `termcp://#[session_name]:[shell_index]`。`[session_name]` 取**会话 id**（卡片上等宽小字，无 `session-` 前缀），`[shell_index]` 取会话内**频道顺序（1 起）**，与频道标签 `shell-1`/`shell-2` 一致，省略序号 = 首个 shell。session/shell 一律使用无 entry 前缀的**短格式**（会话名由用户命名、与 entry 名无对应关系，前缀不可靠）；旧的长格式 `termcp://[entry]#[session][:N]` 仍被接受以兼容既有链接，但 entry 部分被忽略、以会话 id 为准。`termcp://shells/<shell_id>` 是通知广播专用 URI，明确拒绝作为定位符。Web UI 新增/改造小复制按钮，统一复制短格式 URL：entry 卡片名字旁（新增，紧贴名字）、session 卡片（原复制 session id 改为 URL）、终端窗口标题栏与 Tools 面板、以及**每个底部 shell 频道标签**（新增，复制该频道的 `:index` URL）。点击复制按钮不触发连接/切换频道/关闭窗口。
- **MCP 工具直接接受 `termcp://` 定位符**（`internal/mcp/resource_url.go`）：新增定位符解析器并接入工具参数解析链，用户可直接把 Web UI 复制的 URL 粘进对话，无需先查询再换裸 id。`session_start(ssh_config="termcp://mac")` 解析为 entry profile；`session_terminate` / `session_info` 的 `session_id` 接受 `termcp://#<sid>`；`shell_input` / `shell_key` / `shell_output` 等 `shell_id` 参数接受 `termcp://#<sid>`（→ 首个 shell）与 `termcp://#<sid>:N`（→ 第 N 个频道），同时兼容传入裸 session id（自动落到主 shell）。已关闭（DEAD）会话的定位符或裸 id 返回带提示的 `session_not_found` 错误（引导改用 `shell_output` 读取），频道序号越界返回 `shell_not_found` 并附会话实际频道数，畸形定位符返回 `invalid_argument` 并附解析诊断。MCP instructions 与工具 schema 同步说明定位符用法。
- **AI 直读文档（HTTP + MCP resources）**：实例把自己的文档随二进制发布，同一 HTTP 端口直接提供 `GET /api.md`（全英文 REST + WebSocket 权威参考，`text/markdown` 显式声明、不依赖平台 mime 表）与 `/skills.md`（curl 技能包，下载后存为 `~/.agents/skills/termcp/SKILL.md` 即为可加载的 agent skill）；MCP 侧工具参数全部由 `tools/list` schema 自描述，不冗余提供工具文档——不装 MCP、不用打开 Web UI 也能让 AI 学会调用 HTTP API。MCP 侧把这两份文档注册为 resources（`resources/read` 的 URI 就是实例的 `<origin>/…` HTTP 地址，一个 URI 两条获取路径），新增 `learn-api` prompt 引导 agent 先读文档再动手；initialize instructions 增补第 10 条指向这批文档。Web UI 的 **API / MCP** 页（`/api.html`）新增 **2. Agent docs & skill** 区：技能下载地址（可点 Download / 一键 Copy）、`curl` 安装命令与两份文档的 URL 列表，不再只能靠手拼路径。仓库内 `docs/api.md` 为唯一真源，`make sync-assets` 同步到 `internal/webui/assets/`，`TestSyncedDocsMatchSource` 防漂移；同时修正 `WithResourceCapabilities(true,true)` 的虚假声明（mcp-go v0.50 无 subscribe 处理，改为不宣称 subscribe/listChanged）。
- **文档端点免认证（仅 GET/HEAD）**：`/api.md` 与 `/skills.md` 是纯静态、零数据、零机密的文档，配置 `--auth-token` 后也允许**无凭据**获取——否则"不装 MCP、先读文档再用 API"的流程在带 token 的实例上直接 401 死锁（agent 还没拿到 token 就没法学怎么用）。其余所有面（Web UI/REST/MCP/WS）依旧全部要求凭据；写方法与路径穿越均不放行（`internal/auth` 白名单精确匹配 + 测试覆盖）。
- **REST 定位符解析 `GET /api/resolve?url=termcp://...`**：把 Web UI 复制的定位符在 HTTP 侧一次性解析成具体 id，纯 REST/curl 的 agent 不再需要自己实现语法解析。返回 `{"kind":"entry"|"session"|"shell", ...}`：entry → `ssh_config`；session → `session_id`/`name`/`status`；shell → `session_id`+`shell_id`+`index`（1 起，与 `shell-1`/`shell-2` 标签一致）。已关闭（DEAD）会话返回 `"status":"exited"`（只读）；错误语义：400 畸形定位符、404 未知 profile/会话/序号越界、409 对已关闭会话用 shell 定位符。定位符解析器抽到共享包 `internal/locator`（MCP `internal/mcp/resource_url.go` 改为薄适配层，两边同一份语法与测试）。
- **skill 安装目录写清 Claude Code 与共享约定**：实测确认 Claude Code（2.1.x）只读 `~/.claude/skills/<名字>/SKILL.md`，**不读** `~/.agents/skills/`（后者是其他 agent 的共享约定目录），此前文档只写了 `~/.agents/skills/termcp/SKILL.md`，导致装完 Claude 侧根本没加载、自然"不知道 termcp:// 是啥"。README（中英）、`docs/api.md`、`/skills.md`、`/api.html` 统一改为：Claude Code 用 `~/.claude/skills/termcp/SKILL.md`，其他 agent 用 `~/.agents/skills/termcp/SKILL.md`，项目级为 `<project>/.claude/skills/termcp/SKILL.md`；并说明 skill 在会话启动时加载、需重启会话，Claude Code 无 per-skill 子命令（安装=写文件，卸载=删目录，插件形态用 `claude plugin install/uninstall`）。README 同步把"三种入口"扩为"四种入口"（新增 Agent Skill 行）、介绍段与快速导航加入 skill 条目。
- **Agent Skill 更名 `termcp-http` → `termcp` 并补齐定位符用法**：`/skills.md` 的 frontmatter `name: termcp`、安装目标 `~/.agents/skills/termcp/SKILL.md`（目录名即发现名，与 name 一致）。description 明确点名 `termcp://` 定位符，使 agent 在用户说“打开 termcp://rock64”时能命中该 skill；正文新增 **3. Resource locators (termcp://)** 一节：三种形式的语法表、`GET /api/resolve` 的 curl 用法与返回示例、“打开 entry 定位符 = `POST /api/sessions {ssh_config}`”的语义、已关闭会话只读与错误码，以及“别把定位符当命令/网页去打开”的硬规则。README（中英）新增 **Agent Skill** 独立小节并强化特性条目。
- **REST 终端 I/O（无 MCP 的 CLI 路径）**：新增 `POST /api/shells/{id}/input`（`{"text","press_enter"}`）、`POST /api/shells/{id}/key`（`{"key","repeat"}`，键名同 `shell_key`）、`POST /api/shells/{id}/resize`（`{"rows","cols"}`），把此前仅有 WebSocket 可写的输入/按键/尺寸能力开放给脚本与 curl；错误语义统一（404 未知 shell、409 非运行态、400 参数错误）。

### 改进

- **交互式 shell 裸启动，不再注入任何启动参数**：移除 `disableHistoryExpansion`（zsh `-o NO_BANG_HIST` / bash `+o histexpand`）。这些参数是 shell 私有选项，目标机没有 bash/zsh、`$SHELL` 或 `/bin/sh` 指向 dash/busybox ash 时会把参数当非法选项直接拒绝：`/bin/sh: illegal option +o histexpand`，交互会话根本起不来。现在 `$SHELL` 检测到什么就原样启动什么，不追加任何 flag；代价是 bash/zsh 交互会话恢复默认的 `!` 历史展开，含 `!` 的密码/URL 需自行 `set +H`（bash）/ `unsetopt banghist`（zsh）或加引号。
- **Web UI 仅在窗体打开时拦截离开页面**：离开页面保护（`beforeunload`）此前因统计了服务端后台运行的会话和端口转发，导致即使用户关掉了所有 session 终端窗体，关闭/刷新网页时仍会弹出“系统可能不会保存您所做的更改”。现在调整为仅在页面上实际存在打开的终端窗体（含浮动与平铺网格窗体）时才弹窗拦截；窗体全部关闭后直接离开，不打扰用户。
- **修复快速命令输出被截断**：SSH 会话在进程退出时立即上报 exit-status，此时末尾 stdout 可能仍在通道缓冲中未读，而旧的读取循环一看到进程退出就停止、随后立刻封存缓冲，导致 `echo`/`ls` 之类快速命令丢失最后几行。现在读取循环以通道 EOF 为准持续读取，封存缓冲前先等待该 shell 的输出管道排空（带超时兜底）。
- **修复 PTY 窗口改动被丢弃**：内部 SSH 会话（`pty` 模式）此前在服务端又开了一个 window-change 消费者，与库自身的 resize 处理竞争同一个通道，约一半的 resize 事件被丢弃——WebUI/MCP 调整窗口后子进程终端尺寸时大时小。现在统一交给库处理，客户端 resize 可靠地传到子进程（新增 `stty size` 回归测试）。
- **清理并发读写隐患**：内部 SSH 服务端不再跨 goroutine 直接读会话的 PTY 结构（改为在 session 请求 goroutine 上取一次再交接），PTY 的 fork/exec 与库的 PTY 关闭用同一把锁串行；`ExecSession` 的 stdin 写入与关闭也串行（x/crypto 的 `Write` 与 `CloseWrite` 并发会竞争通道 EOF 标志）。内存 SSH 传输 `duplexConn` 的 `Close`/`Write` 不再可能 `send on closed channel`。`go test -race ./...` 现全绿。
- **结构化工具错误码**：工具失败结果不再是纯文本消息，而是一个带专用字段的 JSON 对象 `{"error_code":"...","error":"..."}`（仅失败结果携带）。Agent 可像处理 `(value, error)` 一样按 `error_code` 分支，无需字符串匹配；`snake_case` 码包括 `invalid_argument` / `session_not_found` / `shell_not_found` / `session_not_running` / `reader_not_registered` / `history_not_found` / `forward_not_found` / `ssh_config_not_found` / `rule_not_found` / `conflict` / `not_configured` / `connection_failed` / `operation_failed`。`forward` 与 `ssh_config` 内部改用 sentinel error（`ErrNotFound`），经 `errors.Is` 映射为对应错误码；WARN 日志新增 `error_code` 属性。
- **修复 `file_read` 越界/超大读取导致服务端 Panic**：当 `offset` 超过文件大小且 `length` 省略（或为 0）时，旧的 `length = totalSize - offset` 会得到负数而触发 `makeslice: len out of range`。新增纯函数 `normalizeReadRange` 归一化窗口：不计算 `offset+length` 避免溢出，`offset` 钳制到 `[0, totalSize]`，`length` 不为负；text/hex 模式单次读入上限 8 MiB（超出置 `has_more` 并可用 `offset` 翻页），`mode=file` 下载仍不限流。

- **修复已退出/恢复会话调用文件及转发工具导致 Panic 的问题**：当对已退出（DEAD）或重启后从磁盘恢复的无活跃 SSH 连接的会话调用 `file_write`/`file_read` 等 SFTP 工具或端口转发工具时，`sftpClient` 与端口转发函数补充了 `SSHClient == nil` 的防御性校验，返回规范的 MCP 工具错误，避免了 `pkg/sftp.NewClient(nil)` 空指针解引用崩溃；同时在 `internal/sftp.NewClient` 与 Web UI 文件 API 中增加了对空连接的防守。
- **Web UI 窗口拖拽 resize 体验与 PTY 尺寸同步**：增大拖动手柄触发面积至 30×30px 并提升 z-index 防止被右下角滚动浮标遮挡；改用 Pointer Capture 杜绝甩出窗口时的鼠标丢帧；rAF 节流配合强制重排消除拖动滞后；修复松开鼠标（`onUp`）时活动 shell 通道未派发远程 PTY 尺寸同步的问题。
- **Web UI Sessions 列表批量选择与删除**：标题栏常驻三个纯图标按钮——全选/取消全选（复选框两态图标）、红色垃圾桶批量删除选中（无选中时置灰，气泡提示选中数量）、扫帚一键清理已退出 Dead 会话（弹窗确认后顺序批量删除）；标题栏左侧在选中数 N>0 时实时显示 `[N selected]`。卡片右上角叉号始终可单删；右下角复选框常驻，点击（`stopPropagation`）切换选中态，卡片主体点按仍打开/聚焦终端；选中卡片显示蓝色描边。动态刷新保留已选集合并与全选状态、计数双向联动。
- **引导 Agent 偏好长连接交互会话**：精简 instructions 第 2 条明确指出推荐单个交互会话（保持 cwd/env/审计历史），澄清 `shell_output` 返回的是新增字节（读空 ≠ 没输出，需继续轮询），警告 `session_start` 的 `command/args` 是 run-and-exit 单次程序，不应用于多次分拆 `bash -c`。
- **已关闭会话默认读取不再全量倾倒**：无 `offset`/`tail_lines` 的已关闭会话读取默认返回末尾最近一块（≤8 KiB，行对齐），配合 `has_more`/`end_offset` 翻页；`max_bytes` 缺省 8192 与 schema 一致（显式 `0` 仍表示不限）。
- **SSH 连接失败可见性**：会话创建失败（如 `ssh dial` 超时/拒绝）现在在 Termcp 终端打出 `[ERROR] session create failed`（含目标地址、超时、模式，不含凭据）；MCP 工具错误结果从 Debug 升级为 `[WARN]` 并附带错误预览；Web UI "测试连接"失败同步打 `[WARN]`。连接类错误（超时/拒绝/不可达/重置）自动追加 `Hint:` 诊断提示，MCP 工具结果与 Web UI 响应同样携带。
- **拨号错误上下文**：直连失败错误信息包含目标地址与拨号超时，如 `ssh dial: connect 192.168.0.145:22 (timeout 30s): dial tcp ...`，不再只有裸的 `i/o timeout` / `connectex ...`。

- **`ReadOutput` timeout 修复**：接受 `timeout=0`（非阻塞轮询），下限从 0.1 改为 0。
- **`ssh_config` 写操作双保险**：schema 层面 `action` enum 默认仅 `list`；dispatcher 层面即使客户端绕过 schema 也会拒绝。
- **统一 dispatch 架构**：新增 `group_handlers.go`，4 个 action dispatcher 复用现有 handler。
- **指令精简**：12 条 → 7 条（3,054 B → 1,467 B）。

### 修复

- **已关闭（DEAD）会话的文件/转发类工具统一返回 `session_not_running`**：此前 `file_read`/`file_write`/`file_stat` 等拿到的是已关闭的 SSH 连接，报出底层 `SFTP: sftp: use of closed network connection`（错误码 `operation_failed`）；`forward` 更会在关闭的会话上成功创建一个永不工作的本地监听；`shell_open` 返回模糊的 `session failed`。现在四类入口（`file_*` 含 `file_urls`、`forward`、`shell_open`）统一以 `session_not_running` 拒绝，错误文本提示改用 `shell_output` 读取输出；REST 侧 `GET /api/sessions/{id}/files` 与 `POST /api/sessions/{id}/forwards` 同步改为 409。
- **会话转入 DEAD 时级联关闭其端口转发**：`session_terminate`、进程自然退出、连接断掉或服务重启（`MarkAllDead`）都会触发 `internal/session` 的 `SetOnDeadHook`，由 `ForwardManager.CloseBySession` 释放该会话的全部转发（此前监听一直残留为 active，直到 `session_delete` 才清理）。
- **MCP `initialize` 的 `serverInfo.version` 跟随构建版本**：此前硬编码 `0.0.4`，与 `termcp --version` 报告的真实版本不一致；现在 `main` 把同一个版本串传给 MCP server。
- **`GET /api/resolve` 对已关闭会话的 shell 定位符返回 409**（文档早已如此描述），会话定位符仍返回 200 + `status=exited` 只读提示；同时移除 `resolveResponse` 中从未赋值的 `archived` 字段。

### 文档

- **README（中英）Docker 示例改为单行并精简整节**：以 `\` 结尾的续行在 bash 可用但在 PowerShell 是语法错误，现在所有 shell 示例（`docker run`/`docker build`/`curl`/`claude mcp add`）均为单行；同时去掉 Dockerfile 注释与说明的重复、`--mcp-manage-ssh-configs` 单独占一条 run 示例、与示例重复的 `export` 代码块，Compose 去掉冗余 `build args`（仓库 Dockerfile 默认走 `proxy.golang.org`）。
- **Dockerfile 去掉 `EXPOSE` 与硬编码 `ENTRYPOINT`**：镜像只提供二进制，监听地址/端口由部署命令传入（示例：`docker run ... ghcr.io/open-mcp-ai/termcp:latest termcp --host 0.0.0.0 --port 18765`）；`release.yml` 与镜像构建补上 `-X main.version` 版本注入，使 `termcp --version` 与 MCP `serverInfo.version` 在发布产物中真的跟随 git tag。
- **清理归档（archive）残留措辞**：README.zh 简介、`docs/mcp-tools.md`、`internal/mcp/docs.go` 的 skills 资源描述、`/skills.md` frontmatter 不再提 “归档/transcripts/screenshots”；注释与错误文本统一为“已关闭（DEAD）会话”。
- **README 工具表去重**：`session_start`/`session_list`/`session_info`/`session_terminate` 不再出现两次，`session_delete` 并入会话容器行（31 个工具一一列出）。
- **README（中英）新增 “AI-native by design / AI Native 设计” 小节**：把“Agent 是常驻用户”的定位落到具体机制上——同层平级入口、token/轮次预算（延迟加载、tail/offset 游标、唤醒信号）、实例自描述（`/api.md`、`/skills.md`、`learn-api`）、密钥留在平台侧、DEAD 可恢复、人工保留中断权。
- **README（中英）标语与简介精简**：去掉“不仅是一个 MCP…更是一个平台”的句式，标语改为“一个 AI Native 的终端平台：跨平台、可视化、人机协作 / An AI-native terminal platform: cross-platform, visual, built for human–agent collaboration”（避免“跨平台…平台”叠字）；简介首段删掉 PTY/标签页/SFTP 与“接入本机/远程”等实现细节和 MCP 角色说明，改为“多主机、多会话同时管理、全程可视化”与“连接配置由平台独立维护，Agent 无需读取凭据即可使用”；结尾改为“跨平台、云原生、纯 Go 无 CGO；单二进制、低开销、可长期驻留”。
- **“为什么选 Termcp”重排为两大板块**：“多会话可视化管理”（功能强大的 Web UI，本地一行命令或云端容器同一套界面）与“AI Native 设计”（无缝人机交互、结对操作），把原“打破边界”（跨轮次驱动 TUI/REPL 的能力）并进 AI Native 开头，删除与简介重复的四入口表格与独立的“可视化管理”小节。

---

## v0.1.12 — 2026-08-17

### Breaking

- **MCP 工具全面改名**：所有工具改为两级 `<group>_<action>` 命名（如 `session_start`、`shell_send_input`），与 resource model 对齐。旧名称无别名。
- **默认数据目录改为 `~/.termcp`**：优先级 `--data-dir` > `$TERMCP_DATA_DIR` > `~/.termcp`。目录权限收紧为 `0700`（SSH 配置属敏感数据）。

### 新功能

- **断开 ≠ 删除，会话保留只读历史**：会话异常退出后保留为只读 DEAD 磁贴（缓冲与输出不丢，重启后仍可恢复查看）；主动关闭的会话归档后不再残留 DEAD 磁贴。仅显式删除才会清理缓冲与消息文件。
- **会话历史工具**：新增 `list_history` / `get_transcript` / `search_messages` / `rename_session` / `update_session_meta` / `purge_session` / `screenshot` 七个 MCP 工具，及配套 `/api/history` REST 端点，支持检索、重命名、清理历史记录与终端截图。
- **Web UI 平铺工作区**：终端窗口可一键平铺为网格布局（iTerm2 风格），支持单窗格最大化、活动窗格高亮、自动/列/行/双列四种排布策略。
- **平铺/浮动单按钮切换**：切换按钮并入标签栏右侧，与 eye（隐藏全部）、排布策略下拉同行；平铺时按钮蓝色高亮提示当前状态。
- **SSH 连接测试按钮**：新建连接前可直接测试连通性。
- **离开页面保护**：关闭页面前提醒，防止误关正在运行的会话；终端新增"回到最新输出"按钮。

### 改进

- **构建**：新增平台感知 Makefile；默认按 release 模式构建（`-s -w -trimpath`）。
- 精简全部 MCP 工具描述与服务端 instructions（这些内容每轮注入模型上下文，显著降低 token 占用），并修正多处描述的歧义表述。

## v0.1.11 — 2026-08-02

### Breaking

- **删除 admin HTTP API**：移除 `--admin-host` / `--admin-port` / `--admin-token` 开关与独立 admin 端口。SSH 配置管理改为 MCP 工具（用 `--mcp-manage-ssh-configs` 启用）。
- **删除 `ssh-config init` / `ssh-config list` CLI 子命令**（从未出现在 `--help`）。SSH 配置改由 Web UI、`list_ssh_configs` 及 `--mcp-manage-ssh-configs` 的 MCP 工具管理。

### 新功能

- **MCP SSH 配置管理**（`--mcp-manage-ssh-configs`，默认关闭）：
  - `create_ssh_config`：结构化参数创建 remote SSH profile（host/user/password/private_key/jump）。
  - `edit_ssh_config`：增量修补已有 profile，省略字段保持原值（含凭据）。
  - `copy_ssh_config`：服务端复制 profile（含凭据），凭据不会经过 AI。
  - `delete_ssh_config`：按名称删除 profile。
  - 凭据写入后不可读取，日志不记录敏感字段。
- **WebUI 面板折叠**：Entries/Sessions 面板可折叠，状态持久化到 localStorage。
- **连接删除确认弹窗**：样式与整体 UI 统一。

### 修复

- 修正用户可见字符串中的配置文件名。

### 文档

- 新增 Docker 部署文档；README 全面重写；新增演示视频。

## v0.1.10 — 2026-07-20

### 修复

- **会话级联清理**：会话退出时级联回收子 shell 与转发资源，并对齐 shell API 行为。

## v0.1.9 — 2026-07-15

### 修复

- **转发生命周期**：端口转发创建时与会话绑定，UI 入口统一封装，不再出现孤儿转发。

## v0.1.8 — 2026-07-14

### 文档

- **Web UI `api.html`**：首页标题栏新增 **API / MCP** 入口；精简为 MCP 可复制配置 + HTTP/WebSocket API 速查表，含 `claude mcp add --transport http`、通用 `mcpServers` JSON 与 URL-only 说明；`/sse` 与 `/stream` 对等说明同步补齐（README / README.zh / `docs/mcp-tools.md` / `docs/api.md` / architecture）。

## v0.1.7 — 2026-07-11

### Breaking（MCP 重设计）

- **Session / Shell 双 ID**：`start_session` 返回互不相同的 `session_id`（连接容器）与 `shell_id`（终端通道）。首个 shell 不再与 session 共用 id。
- **I/O 只认 `shell_id`**：`send_input` / `press_key` / `read_output` / `resize_pty` / `register_reader` / `unregister_reader` / `close_shell` 参数改为 `shell_id`。连接级操作（forwards、files、terminate、delete、start_subshell）仍用 `session_id`。
- **删除工具**：`send_and_read`、`background_send`、`delete_session`（硬切换，无别名）。
- **删除参数**：`send_input.press_enter`。执行命令改为 `send_input` + `press_key(key="enter")`。
- **新增 `press_key`**：命名按键白名单（enter/tab/esc/方向键/backspace/delete/home/end/ctrl+c|d|z|l|u|w），可选 `repeat`。
- **转发 OpenSSH 命名**：`local_forward` = ssh `-L`；新增 `remote_forward` = ssh `-R`；删除 `forward_port`。旧版 `local_forward` 曾错误实现为 `-R`，现已纠正。
- **`start_subshell` / `list_subshells`**：参数 `parent_session_id` → `session_id`；返回字段对齐 `shell_id` / `shells`。
- **去掉恒空 `initial_output`**；`read_output` 默认 `timeout` 从 5 改为 3。
- **生命周期叙事**：MCP 只保留 `terminate_session`；`force=true` 立即强杀，HTTP `DELETE /api/sessions/{id}` 仍保留。

### 修复

- **`read_output.max_lines` 丢数据**：行数限制改为 buffer 层按换行截断游标；未返回行保留且 `has_more=true`（原先先消费再字符串截断）。
- **internal `close_shell` 误拆会话**：子 shell 主动关闭设 `deliberateClose`，退出 watcher 不再把 intentional channel close 当 SSH 断连。

### 文档

- 重写 MCP `instructions`、`docs/mcp-tools.md`、CLAUDE multi-session 规则；对齐 resource-model。

## v0.1.6 — 2026-07-11

### 新功能

- **SSH profile 改名**：配置文件同步迁移，引用不断链。
- **internal profile 虚拟化**：内置 loopback 连接不再落盘，且禁止编辑/删除。
- **`--no-internal` 开关**：禁用内建 loopback SSH profile。

## v0.1.5 — 2026-07-10

### 修复

- 密码框眼睛按钮纵向居中；密码/私钥字段自动 trim，防止首尾空格干扰认证。

## v0.1.4 — 2026-07-10

### 修复

- **`go install` 后 Web UI 资源缺失**：`vendor` 目录重命名为 `static`，避免 Go module zip 默认排除 `vendor` 路径导致 xterm.js 等静态资源丢失。

## v0.1.3 — 2026-07-09

### 修复

- 新建连接弹窗中 Key Passphrase 字段随 Auth 方式切换显隐，仅在 Private Key 时显示。

## v0.1.2 — 2026-07-03

### 新功能

- **SFTP 文件工具套件**：新增 10 个文件管理 MCP 工具（读写、列目录、删除、重命名、建目录等），统一走 SSH 路径。

### 改进

- **REST API 统一**：清理冗余端点，统一资源式设计。
- **转发/子 shell 变更实时推送**：创建与删除后通过 WebSocket 自动刷新 UI，无需手动刷新。
- Shell 平等化与会话层重构（sync.Map、SSH 断线检测）。

### 修复

- **exited session panic**：`SendTerminalBytes` 增加 nil 检查，会话退出后写入不再崩溃。

## v0.1.1 — 2026-07-01

### 新功能

- **SOCKS5 代理与跳板链**：SSH 配置支持 SOCKS5 代理与 ProxyJump 多级跳板。

### 修复

- **Enter 按目标系统发送**：换行符按目标 shell 所属平台（Windows CRLF / Unix LF）而非 Termcp 本机 OS 决定，修复从 Windows 管理 Unix 主机时的输入异常。

## v0.1.0 — 2026-06-30

### 新功能

- **单会话多 shell 通道**：SSH shell 通道多路复用（统一 ChildShell 模型），一个会话内可开多个终端通道。
- **`close_shell` / `list_subshells` MCP 工具**：父子 shell 生命周期拆分，支持显式关闭单个 shell 与列出全部子 shell。
- **MCP 文件工具回归**：重新引入 SFTP 文件读写工具。

### 改进

- internal SSH 支持 SFTP subsystem；SSH 配置迁移至 TOML；包结构与命名重构、清理死代码。

### 修复

- **root shell 自然退出不再带垮 internal session**：主 shell 退出时正确区分连接关闭与整体断开。
- WebUI 连接加载指示器纵向居中，清理启动日志。

### 文档

- 文档与代码同步（31 个 MCP 工具清单、内存 SSH 架构说明）。

## v0.0.4 — 2026-05-23

### 新功能

- **Web UI**：浏览器端终端（xterm.js + WebSocket），支持实时会话列表（SSE）、全量输出回放、连接模板一键启动。单端口 18765 同时服务 MCP 和 Web UI。

- **服务端 SSH 配置**：SSH 连接信息存储在 `data/ssh_configs/<name>/config.json`，MCP 工具只需传配置名。支持 `internal`（loopback）和 `remote`（远端 SSH）两种类型，可选 `default_shell` 和 `default_mode`。新增 `ssh-config init` / `ssh-config list` CLI 子命令和可选 Admin HTTP API。

- **Streamable HTTP 传输**：新增 `/stream` 端点（MCP Streamable HTTP 规范），兼容 Open WebUI 等客户端。

- **read_output / send_and_read 增强**：返回 `session_status`、`session_uptime_seconds`；新增 `max_bytes` 参数（默认 8KB）配合 `has_more` 实现大输出分页。

- **MCP Agent 规则注入**：`initialize` 返回 `instructions`，引导 Agent 正确使用工具链（多步执行、crash-loop 检测、密码安全等）。

### 改进

- **PTY 标准终端模式**：SSH 客户端请求 PTY 时设置完整 termios（`ICANON`/`ICRNL`/`ONLCR`/`OPOST`/`ISIG`），修复 Python 3.13 pyrepl 崩溃等交互式程序异常。

- **输出缓冲区重构**：从 ring buffer 改为 append-only 多读者缓冲。每个 reader 独立游标，已消费前缀自动压缩，无固定容量覆盖。

- **TERM 环境变量传播**：PTY 请求的 `TERM` 值（如 `xterm-256color`）正确传递给子进程环境，修复 CI 中 `TERM=dumb` 导致的测试失败。

### 修复

- **Shell 历史展开干扰**：交互式 shell 启动时自动禁用 `!` 历史展开（zsh: `-o NO_BANG_HIST`，bash/sh: `+o histexpand`），防止含 `!` 的密码、URL 执行失败。

- **移除 SFTP 工具**：删除 `upload_file`/`download_file`/`list_files`，清理 sftp subsystem 残留，`trust_unknown_host` 默认 `false`。

- **Windows 跳过 TERM 测试**：`TestServer_PtyEnviron` 在 Windows 跳过，TERM 是 Unix 概念。

- **优化 .gitignore**：防范二进制文件误提交。

## v0.0.3 — 2026-05-12

### 新功能

- **detect_shell MCP 工具**：探测 Termcp 主机上的可用交互 shell（bash/zsh/fish/pwsh/cmd），返回路径、family 和提示。跨平台混合环境中 Agent 可据此选择正确的命令语法。

### 改进

- **Shell 检测重构**：提取为可注入的 `Detector` 结构体，测试时可替换为固定实现，消除环境依赖。

- **Debug 日志增强**：MCP 工具调用时记录请求参数和输出预览，便于排查 Agent 行为。

### 修复

- **Kali sudo 密码提示泄漏**：修复 sudo 密码提示输出到父进程 TTY 的问题。

## v0.0.2 — 2026-05-07

### 新功能

- **Windows 平台支持**：全平台 Windows 支持，通过 ConPTY 运行 PowerShell PTY 会话。charmbracelet/ssh 提供原生伪终端分配，输入编码（CRLF）和输出规范化自动处理。

- **跨平台 CI**：测试 workflow 覆盖三平台 — `ubuntu-latest`、`macos-latest`、`windows-latest`，PR 和 push 到 `main`/`dev` 均触发。

- **多平台构建发布**：Release workflow 构建 6 个目标 — `linux/amd64`、`linux/arm64`、`darwin/amd64`、`darwin/arm64`、`windows/amd64`、`windows/arm64`。

### 改进

- **SSH 库替换**：`gliderlabs/ssh` → `charmbracelet/ssh`。charmbracelet/ssh 内置 `AllocatePty()` 自动管理 PTY 生命周期，移除手工 `pty.StartWithSize`/`io.Copy`/`pty.Setsize` 代码。公共 API（`New`/`Start`/`Stop`/`Addr` 等）签名不变。

- **跨平台输入处理**：`SendInput` 在 `press_enter=true` 时自动选择平台换行符 — Windows 用 CRLF（`\r\n`），Unix 用 LF（`\n`）。

- **SFTP 路径规范化**：远程路径自动将反斜杠转为正斜杠，避免 Windows 路径分隔符导致 SSH 文件操作失败。

- **信号转发验证**：新增 `TestServer_SignalTerm` 和 `TestServer_SignalInterrupt` 验证 SIGTERM/SIGINT 通过 SSH 通道正确转发至目标进程。

### 修复

- **Windows PTY 交互输出为空**：ARM64 上 PowerShell/ConPTY 输出时序问题导致首次读取为空。改为 `Write-Output` 原生命令配合 marker 轮询读取（`testReadOutputUntil`）解决。

- **Windows 进程退出行为不确定**：PowerShell `-Command` 在 ConPTY 下完成命令后保持交互态，自然退出测试在 Windows 跳过。

- **Windows 跳过 POSIX signal 测试**：`SIGTERM`/`SIGINT` 测试在 Windows 跳过，Windows 不支持 POSIX 信号。

## v0.0.1 — 2026-05-05

### 初始发布

- Termcp 首个版本：把交互式程序作为持久 SSH 会话暴露给 AI Agent 的 MCP server。
