# interview-deck

把 `D:\面试用` 下的 markdown / html / docx 文档切成可检索的小节，支持全文搜索、按格式和目录标签过滤、随机抽复习卡。

先做成 CLI：中文检索的成败取决于分词和切块，这两件事在终端里就能验证；界面留到方案确认之后再上。

## 用法

```bash
go build -o bin/idx.exe ./cmd/idx

./bin/idx.exe stats                          # 索引 + 复习进度概览
./bin/idx.exe search "分布式事务" -n 5        # 全文检索，结果显示 文件:行号
./bin/idx.exe search "Redis 持久化" -tag 中间件  # 按目录标签过滤
./bin/idx.exe search "事务" -fmt docx           # 按格式过滤：md / html / docx
./bin/idx.exe search "事务" -fold 2 -n 6       # 每篇文档最多 2 条，结果更分散
./bin/idx.exe search "\"精确短语\" -排除"        # 引号取短语，减号排除（整句要加引号）
./bin/idx.exe search "事务 fmt:html tag:Go"   # 查询式里也能写字段过滤
./bin/idx.exe review -n 10 -tag Go           # 按遗忘曲线复习
./bin/idx.exe card -n 3 -tag Go              # 随机抽卡（不进复习记录）
./bin/idx.exe jd -file jd.txt                # JD 匹配：硬命中 / 缺口矩阵
./bin/idx.exe jd "熟悉 Redis 持久化"          # 也可以直接粘贴
./bin/idx.exe jd -stdin < jd.txt             # 从管道读
./bin/idx.exe search "事务" -v -rebuild       # 看耗时 / 强制重建
```

`review` 是交互式的：显示卡片后在提示符输入

| 键 | 含义 | 下次间隔 |
|---|---|---|
| `g` 或回车 | 会了 | 1→2→4→7→15→30 天逐级递增 |
| `h` | 模糊，有印象 | 上次间隔减半 |
| `a` | 不会 | 等级归零，明天再来，并进强化池 |
| `s` | 跳过，不记录 | — |
| `q` | 退出 | — |

调度是简化版 SM-2：等级 0–5 决定间隔，`a` 会把等级打回 0，`h` 不掉等级只缩间隔。
复习记录以内容 hash 为键存在 `.cache/review.json`——文档改过之后 hash 变了、进度归零，
这是有意的：内容变了本来就该重学。

`-root` 可换文档库根目录，默认 `D:/面试用`。GUI 里的工作区配置存在 `.cache/workplaces.json`。

## 几个设计决定

**不用 SQLite FTS5，自己建二元组倒排。** FTS5 的 `unicode61` 按空格切词，中文整段会变成一个 token，搜「事务」命中不到「分布式事务」；`trigram` 又搜不到 2 字词，而中文关键词大量是 2 字（事务、索引、缓冲、幂等）。按二元组建索引，任意长度都能命中：

```
"Redis 分布式事务" → ["redis" "分布" "布式" "式事" "事务"]
```

**按整篇内容 sha256 去重。** 库里有 `AI网关` 与 `AI网关_迁移前备份_20261118` 这类整份备份，不去重会让同一段知识出现两遍，把真正要的挤下去。实测 858 篇里有 **200 篇是重复**。

**md / html / docx 都索引，但同一篇只留一份。** 有同名 `.md` 的 html 不重复索引（md 是源，查看器能从 md 找到它的 html 版本）；没有 md 副本的 html 直接进索引，用 `x/net/html` 抽正文并跳掉 style/script/aside/nav。

**切块按 `##`/`###`，不按问答。** 文档不是 Q&A 结构，是分节笔记。切块时保留文档标题与目录层级，结果才有上下文。过短（<80 字）并入前块，过长（>2400 字）按段落再切。

**搜索打分只做三件事**：词元覆盖率为主，标题命中加 35% 权重，超长小节做长度惩罚。语料只有一万多块，复杂模型的收益远不如「能搜到」本身。

**文档标题也进倒排，并用来区分命中位置**：索引词元来自 `文档标题 + 小节标题 + 正文`；
`Hit.TitleMatch` 标记词元是否出现在标题里（含精确短语整体出现在标题的情况）。
界面据此把结果拆成上下两栏，CLI 每条结果前也会打 `[标题]` / `[正文]`。

## 实测数据

| 指标 | 数值 |
|---|---|
| 扫描 1660 篇（md + 无同名 md 的 html + docx）→ 索引 1312 篇（327 篇重复、21 篇过大） | 4.8 s |
| 切出小节 | 28,148 块 |
| 正文字符 | 1743 万字 |
| 首次构建 + 写缓存 | 5.3 s |
| **缓存命中后单次启动** | **约 1 s** |
| 单次检索 | 1–30 ms |
| 缓存文件 | 52 MB |

有同名 `.md` 的 html 不重复进索引：md 是源，查看器能从 md 找到它的 html 版本。
`.docx` 用标准库解 zip + XML，把 `Heading1/2/3` 映射成 markdown 标题；旧版二进制 `.doc` 不解析。
再往下压要换掉 gob、改成自研二进制（bigram 字典 + delta 编码的正向索引），
收益约 0.2 s——对一个人的自用工具不值得，先这样。

## 图形界面

```bash
go build -o bin/deck.exe ./cmd/app
.\bin\deck.exe                          # 空界面，自己输入关键词
.\bin\deck.exe -q "分布式事务"           # 启动即带结果
.\bin\deck.exe D:/面试用 -q "GMP"        # 换文档库
```

三栏：左标签（一级目录，点一下过滤）、中结果（搜索框下有一排格式筛选：全部 / md / html / docx / doc）、右正文。
左栏顶部有 **工作模式：检索 / JD 匹配**，切到 JD 后中栏变成粘贴框 + 命中矩阵。
格式筛选在索引层生效，列表上限拿到的就是目标格式的前 N 条。`doc` 目前只作为占位提示：
旧版二进制 `.doc` 解析不了，需要先转成 `.docx`。

**左上角工作区栏**：下拉切换已有工作区，输入框新建具名工作区，再输入文件夹路径（多个用 `;` 隔开）点「添加」。
切换或添加后会在后台重建该工作区的索引，界面显示「正在重建索引…」，完成后自动换结果。
新建的工作区开始时没有文件夹，添加后才有可搜内容。工作区之间缓存互不覆盖。

中栏两栏结果各自是**独立的滚动视口**，内容超出时可以直接往下滚看完全部结果；
`FlexBasis: 0` 是必须的，否则列表会按内容高度参与 flex 分配，把另一栏挤到几像素高。

启动慢的根因是 JD 证据索引每次启动都要重建倒排（实测 1.57 s）。现在 GUI 和 MCP 都改成
首次做 JD 匹配时才建一次，检索模式启动只剩缓存读取 + 解码（实测 0.33 s）。

中栏结果列表**分成上下两栏**：上面是「标题匹配 · 优先看」（文档标题 / 小节标题命中），
下面是「正文匹配 · 次要」。两栏共用同一个选中状态，点任意一条都在右栏打开；
首次检索默认选中第一条标题命中。两栏各自计数，没有结果时各自显示空态。

中栏还有两处：**折叠 2/篇** 按钮默认开启，同一篇文档最多留 2 条，点它切回"展开全部"；
复习提示条显示"今日复习 N 张 · 强化池 N 张"，点一下直接把一张到期卡片填进结果列表。
按 `a` 评过的卡片进强化池，连续答对到等级 3 才毕业。

查询语法在 CLI 和 GUI 共用：`"精确短语"`、`-排除`、`tag:`、`path:`、`fmt:`，空格为 AND。
CLI 里整个检索式要加一层引号，否则 `-` 开头的词会被 flag 解析器吃掉。

右栏是文档查看器，顶部有 **小节 / 全文 / HTML** 三个切换：

| 模式 | 内容 | 说明 |
|---|---|---|
| 小节（默认） | 命中的 `##`/`###` 正文 | 按 Markdown 渲染，代码块自动着色 |
| 全文 | 命中的整篇源文件 | `.md` 按 Markdown 渲染，`.html` 走 `ParseHTML`；按行高估算滚到命中行，可继续往下滚 |
| HTML | `.html` 文档自身；`.md`/`.docx` 则找同目录同名 `.html` | 走 `ParseHTML` 的阅读器模式，丢掉 style/script/aside；纯 html 文档现在可直接搜到并打开 |

模式切换下面有 **文档大纲** 下拉（复用 `ui.Select` 的 `OptionsFunc`）：从当前文档的所有
`chunk.Section` 生成，选一项就在小节视图里显示对应正文，不用回中栏重新搜。

正文用 NSGo 的 `base/textview.TextView`：标题、列表、表格、代码围栏、公式都按 Markdown 渲染，
长文可滚动，命中词在正文里高亮（黄底，当前项橙底）。检索式里挑一个正文里真的出现的片段做高亮——
中文检索靠 bigram 打分，命中块未必含完整检索词，「分布式事务」经常只写着「事务」。

用的是 NSGo（`github.com/nsgo-dev/nsgo`），`go.mod` 里 replace 到本地 `../nsgo`——
它还没有 stable API，指向固定 commit 的本地副本比锁版本号更可控。

几个在 NSGo 上踩到的点，记下来免得下次重踩：

| 现象 | 原因 | 解法 |
|---|---|---|
| `Children` 变化不刷新 | 它是静态数组，不是函数 | 动态列表用 `core.List{Count, Row}`，条件显示用 `core.Show{When, Then, Else}` |
| `[]T` 不能放进 `Signal` | `Signal` 要求 `comparable` | 包一层指针 struct，整体替换 |
| 长文本右侧被截断 | flex 的 `FlexGrow/FlexShrink` 不驱动文本折行 | 给容器**确定宽度**（`Width: Pct(37)`），文本才会在栏内折行 |
| `MaxLines` 报错 | 它在 `core.Text` 上，不在 `core.Style` 上 | 写到 Text 层 |
| `core.Edges{Horizontal:…}` 编译失败 | 字段是 `Top/Right/Bottom/Left` | 用 `core.Symmetric(垂直, 水平)` |
| `ui.TextView` 要显式转成 `textview.TextView` | 它是另一个包里的具名类型 | `ui.TextView(common)` 包一层 |

`base/textview` 的 `Search` 是子串匹配（KMP），不是检索器那套 bigram，直接把整句检索式喂进去
会一个都高亮不到；先从正文里挑出真实存在的词或二元组再 `SetQuery`。

无头测试在 `cmd/app/main_test.go`：渲染树非空、高亮 span 存在、HTML 模式可切换、
全文模式滚动偏移大于 0、大纲控件存在、JD 模式可切换且矩阵能渲染、
中栏上下两栏的优先级标题存在。
`internal/imdex/query_test.go` 覆盖查询语法、按文档折叠和错题池；
`internal/imdex/title_match_test.go` 覆盖小节标题 / 文档标题 / 正文 / 短语的命中位置判定；
`internal/imdex/jd_test.go` 覆盖 JD 拆词、判定、证据源过滤。
`cmd/mcp/main_test.go` 覆盖握手、工具清单、search / jd_match 调用和通知。`go test ./...` 就能跑，不用起窗口。

## JD 匹配

把岗位描述贴进来，逐条给出 **硬命中 / 弱命中 / 缺口** 矩阵，附证据路径与行号。
判定直接复用检索器的 bigram 覆盖率 + 标题加权打分，没有第二套相似度——
JD 写「分布式事务」、笔记只写「事务」也能对上。

CLI 三种喂法（每行一条要求）：

```bash
./bin/idx.exe jd -file jd.txt
./bin/idx.exe jd "熟悉 Redis 持久化"
./bin/idx.exe jd -stdin < jd.txt
```

GUI 里左栏切到 **JD 匹配**，粘贴后点「开始匹配」；点矩阵里的一条，
证据小节会送到右栏接着读。套话（负责 / 熟悉 / 优先…）在拆词前剔掉，
英文技术词单独抽，语料里完全没有的词会列进「语料无记录」。

**证据源排除岗位材料。** 库里 `分公司材料/`、`投递作战/`、`岗位拆解…` 这些文档本身
写着各种 JD，不过滤就变成拿 JD 搜 JD，条条硬命中。启动时另建一份 JD 专用索引
（约 1 秒）只用于匹配，普通检索不受影响。

## MCP 工具

```bash
go build -o bin/mcp.exe ./cmd/mcp
```

`cmd/mcp` 是 stdio MCP server：标准库手写 JSON-RPC 2.0，无额外依赖；
stdout 只写协议数据，日志全部走 stderr。启动时读索引缓存并建 JD 证据索引。

| 工具 | 用途 |
|---|---|
| `search` | 全文检索；支持 `"精确短语"`、`-排除`、`tag:` / `path:` / `fmt:`，默认每篇折叠 2 条 |
| `read_section` | 按 `hash` / `path` / `query` 读完整小节正文 |
| `jd_match` | 粘贴 JD，返回硬命中 / 缺口矩阵 |
| `review_due` | 今日到期卡片，强化池优先 |
| `mark_review` | 记录 again / hard / good，写回 `review.json` |
| `stats` | 索引规模与复习进度 |

已注册到 `C:\Users\hxf\.workbuddy\mcp.json`（服务名 `interview-deck`），
需要在连接器管理页点 **Trust** 才会启用。缓存目录通过 `INTERVIEW_DECK_CACHE`
指到项目内的 `.cache`，所以从任意工作目录启动都能命中缓存。

启用后面试练习时可以直接问 Agent：

- 「我项目里关于熔断怎么讲」→ `search` 找证据，再 `read_section` 读全文
- 「把这份 JD 和我的笔记对一下」→ `jd_match` 出矩阵
- 「今天该复习什么」→ `review_due`，答完 `mark_review`

## 缓存

`.cache/index-<工作区指纹>.gob` 存文件清单（mtime + size）、切好的块、倒排表；
`.cache/workplaces.json` 存工作区的名字和文件夹列表。任何一篇文档被编辑、
新增或删除，清单对不上就全量重建。缓存只做整库重建，不做增量：1626 篇约 5 秒，
增量逻辑的复杂度换不来这点速度。新增 docx 解析后是 1660 篇约 5 秒。

缓存跟着当前工作目录走（`.cache/`），不写 C 盘；要换位置设 `INTERVIEW_DECK_CACHE`。

## 待办

- [x] 索引持久化
- [x] 复习记录与间隔重复
- [x] 命中位置的行号定位
- [x] 用 NSGo 做界面：左侧标签树、中间结果列表、右侧正文高亮
- [x] Markdown / HTML 文档查看器（小节 / 全文 / HTML 三模式，带滚动与高亮）
- [x] Everything 式查询语法：`"精确短语"`、`-排除`、`tag:` / `path:` / `fmt:` 字段过滤
- [x] 结果按文档折叠、全文跳命中行、文档大纲
- [x] 错题库与每日一题提示
- [x] JD 匹配：硬命中 / 缺口矩阵（CLI + GUI，证据源排除岗位材料）
- [x] MCP 工具：search / read_section / jd_match / review_due / mark_review / stats
- [x] 标题匹配 / 正文匹配分成上下两栏（优先看标题命中）
- [x] 两栏结果可独立滚动、JD 索引按需构建（启动快 1.5 秒）
- [x] 工作区：自定义命名、多文件夹、切换隔离缓存（GUI 左上角）
- [ ] 增量索引：只重建变化文档，而不是整库 1.4 秒重建
