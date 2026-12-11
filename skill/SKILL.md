---
name: codewiki
description: 从源码生成可校验的项目文档，并支持基于文档提问代码与业务问题。适用场景：(1) 生成文档——给仓库写文档、项目 wiki、架构总览、架构图、业务说明、详细设计、数据模型、接口参考、端到端流程、运维手册、新人 onboarding 材料；(2) 提问——问某个功能/模块/函数怎么实现、在哪、依赖什么、改了会影响谁、某个机制怎么工作，回答带源码出处；(3) 校验——检查文档是否随代码漂移，可在 CI 里做门禁；(4) 接手陌生代码库，需要快速建立可靠认知。触发点是意图（用文档承载或查询对代码的理解），不是字面词 codewiki。
---

# codewiki

从代码事实出发写文档，并让文档随时间保持可信。

## 它解决什么问题

用 LLM 一次性生成项目文档很容易，难的是**三个月后这份文档还对不对**。
绝大多数「AI 生成的项目 wiki」在代码演进几轮后就开始误导人，而且没人知道是哪一段开始错的。

codewiki 的对策是把文档拆成两层：

- **事实层**（`facts.json`）—— 确定性抽取，随时可从代码重建，不含任何猜测。
- **叙述层**（`docs/*.md`）—— 由人或模型撰写，但每条论断必须挂一个**可机器校验的出处**。

`verify` 会重新计算每个被引用代码段的哈希。代码变了它会报错；代码只是行号移动了它会给
出精确的新行号并自动修正。这样「文档过期」从一件靠人自觉的事，变成一条能让 CI 失败的检查。

## 命令

二进制在 `bin/codewiki.exe`（Windows）／`bin/codewiki-linux-amd64`／`bin/codewiki-darwin-arm64`。

### 日常只需一条

```bash
codewiki generate -root .              # 抽取事实 + 生成十类文档 + 校验
codewiki generate -root . -enrich      # 再加一步：用 LLM 补全 TODO
codewiki serve -root .                 # 浏览器里看
```

`generate` 的参数：

| 参数 | 作用 |
|---|---|
| `-force` | 覆盖已存在文档（默认**跳过**人工内容，绝不静默覆盖） |
| `-enrich` | 生成后用 LLM 补全 TODO（需先 `codewiki config`） |
| `-only SLUGS` | 配合 `-enrich`：只处理指定文档 |
| `-dry-run` | 配合 `-enrich`：只预估开销，不调模型 |
| `-verify=false` | 关掉生成后的校验 |

### 其余命令

```bash
codewiki analyze -root .                # LLM 主动探索源码，归纳业务模型
codewiki enrich  -root . --dry-run      # 只算账，不调模型
codewiki enrich  -root . -only 05-api-reference
codewiki verify  -root . -strict        # CI 卡点
codewiki serve   -root . -open          # 本地浏览
codewiki config  -provider deepseek -set-key <key>
codewiki config  -test                  # 验证配置可用
```

## analyze：LLM 驱动工具做业务归纳

机械抽取能得到「有哪些路由」，但得不到「这些路由属于哪几个业务域」。
后者是判断题，必须由 LLM 做。

```bash
codewiki scan   -root .      # 先建立索引
codewiki analyze -root .     # LLM 自主探索 → business-model.json
codewiki outline -root .     # 自动读取 business-model，生成业务文档
```

分工：

| 工具负责 | LLM 负责 |
|---|---|
| 索引：符号 / 路由 / 表 / 配置 | 哪些代码是业务核心 |
| 原语：读文件、搜符号、列路由、查表 | 业务域怎么划、中文怎么命名 |
| 预算：轮次上限、返回长度限制 | 实体关系、状态机、业务规则 |
| 收口：快超轮次时强制归纳 | 架构图该画什么 |
| 校验：出处哈希 | 什么值得写 |

真实效果对比（一个 49 万行的平台）：

- 机械聚类：`spaces(143) platform(33) sources(12) models(11) audit(7)`
- LLM 归纳：「空间与成员管理」「本体建模与发布」「数据接入、映射与管道导入」
  「实例查询与自然语言问答」「智能建模与文档抽取」「规则引擎与模型质量评测」
  「Action 动作编排与写回」「场景推演」等 12 个业务域

产出 `business-model.json` 后，`outline` 会自动用它生成：

- 业务说明：按业务能力域组织（而不是按目录），含实体与规则
- 架构总览：真实的系统上下文图（参与者和外部依赖来自代码，不是占位符）

没有 business-model 时，自动退回模块视角，不报错。

### 底层命令（CI 与调试用）

```bash
codewiki scan    -root .    # 只重建 facts.json
codewiki outline -root .    # 只重建文档骨架
```

分步跑的价值：CI 里想缓存 facts、或在 enrich 失败后只重跑某一步时不用重新扫全仓。

> `generate` 里的 verify **不会**让命令失败。它只负责生成，历史遗留的超期问题
> 应该在独立的 `verify` 步骤里卡点，否则一次 `generate` 会把两种失败混在一起。

产物默认落在 **`.codewiki/`** 下，不污染仓库根目录：

```
<root>/.codewiki/facts.json      事实层，可随时重建
<root>/.codewiki/config.json     记住文档目录与端口，命令间共享
<root>/.codewiki/docs/          十类文档 + README.md 索引
```

想把文档放到别处（比如随代码提交的 `docs/`）：

```bash
codewiki outline -root . -out docs
```

位置会被记进 `.codewiki/config.json`，后续 `verify` 与 `serve` 自动跟随，**不需要重复传参**。

### 参数

| 命令 | 参数 | 用途 |
|---|---|---|
| `scan` | `-out FILE` | 自定义 facts 输出路径 |
| `scan` | `-json` | 同时把 facts 打到 stdout，供其他程序消费 |
| `outline` | `-out DIR` | 文档目录；默认 `.codewiki/docs`，或上次设定的位置 |
| `outline` | `-force` | 覆盖已存在文档（默认**跳过**人工内容，绝不静默覆盖） |
| `verify` | `-fix` | 只修正「内容未变、仅行号漂移」的标记，不动正文 |
| `verify` | `-strict` | 把行号漂移也算作失败 |
| `verify` | `-json` | 输出机器可读报告 |
| `serve` | `-port N` | 端口，默认 9681，被占用时自动顺延 |
| `serve` | `-open` | 启动后自动开浏览器 |
| `serve` | `-host 0.0.0.0` | 内网共享文档 |
| `enrich` | `-dry-run` | 只统计会处理多少段落、预估 token，不调模型不改文件 |
| `enrich` | `-only SLUGS` | 只处理指定文档，如 `-only 05-api-reference` |
| `enrich` | `-max-sections N` | 本次最多处理 N 个段落，控制花费 |
| `enrich` | `-redo` | 重写已补全的段落 |
| `enrich` | `-concurrency N` | 并发请求数 |
| `analyze` | `-max-rounds N` | LLM 最多调多少次工具，默认 30 |
| `analyze` | `-out FILE` | 业务模型输出路径 |
| `outline` | `-business FILE` | 指定 business-model.json，默认自动找 `.codewiki/business-model.json` |
| `config` | `-provider P` | 预设：deepseek / openai / zhipu / moonshot / qwen / ollama / lmstudio |
| `config` | `-set-key K` | 保存密钥到 `~/.codewiki/credentials.json`（0600） |
| `config` | `-temperature T` | 采样温度，默认 1；越接近 0 越确定 |
| `config` | `-max-completion-tokens N` 或 `-max-tokens N` | 选择请求使用的响应上限字段，GPT-6 系列使用前者 |
| `config` | `-test` | 发一次最小请求验证配置可用 |

## 工作流程

### 从零为仓库建立文档

1. `codewiki generate -root .` —— 一条命令完成抽取与骨架生成，并自动校验一遍。
   先看第一步的统计：若某个数字明显不对（比如模块数为 1、路由为 0），
   说明该语言/框架的抽取没覆盖到，这是事实层的问题，**不要靠叙述层糊过去**。
2. `codewiki enrich -root . --dry-run` 看要处理多少段落、大概多少 token。
3. `codewiki enrich -root .` —— 用 LLM 补全。建议先 `-only 05-api-reference` 试一篇，
   看看生成风格是否符合预期再跑全量。
4. 剩余 `TODO` 逐篇补写。遵守 `references/writing-guide.md`：
   - 只写能从代码/事实里得到依据的内容；不确定就写 `TODO`，不要编。
   - 每条关键论断后挂一个出处标记。
5. `codewiki verify -root .` —— 确认出处全都有效。有 `stale` 就是引用写错了。
6. 需要新出处时，用 `codewiki verify -json` 或直接读 `facts.json` 拿到精确的 `path:line-end`。

### 文档已存在，只想确认没腐烂

```bash
codewiki scan -root . && codewiki verify -root . -strict
```

按报告处理：

- `line-drift` → `verify -fix` 自动修，内容没变。
- `stale` → 代码真变了，**必须人读**那段代码并重写对应段落。
- `missing-file` → 文件被删/改名，更新引用或删掉该段。
- `docs_without_any_ref` → 这篇文档一句出处都没有，等于不可信，优先补引用。

### 接进 CI

```yaml
- run: codewiki generate -root .
- run: codewiki verify -root . -strict
```

`verify` 在 `stale` / `missing-file` / `bad-range` 存在时退出码为 1。
注意 `generate` 里的校验不阻断退出码 —— 卡点由第二步的 `verify` 负责。

## 关于占位与完整性

有了 LLM，就不应该留 TODO。留 TODO 等于承认工具没做完，而 LLM 本是来替人分析的。

所以：

- **骨架用机器占位** `<!-- need: 说明 -->`，渲染时不可见，不是 TODO。
- **`enrich` 必须把它全部填掉**，填完占位消失，成品里不留任何痕迹。
- **`verify` 把残留占位视为不完整，直接失败**，而不是当“已知限制”放行。

```bash
codewiki generate -root .   # 骨架：44 处待填
codewiki verify   -root .   # ❌ 未填充占位 44 → EXIT=1
codewiki enrich   -root .   # 填完
codewiki verify   -root .   # ✅ EXIT=0
```

成品里**没有 TODO、没有 AI 标记、没有占位符**。
不完整时让 `verify` 报错，而不是把问题摔给读者。

能机械推导的内容（签名、参数、DDL 类型约束、配置缺失后果、测试盲区、并发线索）
在 `scan`/`outline` 阶段就填实，不需要 LLM；剩下的叙述性内容由 `enrich` 写。

AI 生成过的段落记在 `.codewiki/enriched.json`（块哈希），不写进文档；
`-redo` 靠它识别，而不是靠文档里的标记。

## enrich：用 LLM 补全，但受约束

`enrich` 与「让模型整篇重写文档」的区别在于三个硬约束：

1. **只改含 TODO 的段落**。文档头、已有的人工内容、表格一个字不动。
2. **模型只能依据编号代码片段写作**。它写 `[S1]`，程序再把编号还原成真实的
   `<!-- src: path:line-end sha:... -->`。模型没有机会编行号，
   **AI 写的内容同样受 `verify` 约束**。
3. **成品无痕迹**。文档里不写 AI 标记、不写 TODO；已处理状态记在
   `.codewiki/enriched.json`，不污染产物。

支持任何 OpenAI 兼容服务（DeepSeek、OpenAI、智谱、Moonshot、通义、Ollama、vLLM、MiniMax、LM Studio）。
切换供应商时，按模型设置 `base_url`、`model` 和对应的响应上限字段。

### 推理模型

MiniMax-M2、DeepSeek-R1、QwQ 这类推理模型会先输出一大段思考。codewiki 会：

- 剥离 `<think` / `<thinking` / `<reasoning` 块，**思考过程绝不进入文档**；
- 丢弃达到响应上限时被截断的未闭合思考块。
- 若模型只返回了 `reasoning_content` 而没有正文，报错而不是静默写空。

注意：思考 token 照样计费（实测 47 段消耗输出约 67K token，而真正写入文档的不到一半）。
这是质量与成本的交换，可以用非推理模型降低成本。

### 成本控制

```bash
codewiki enrich -root . --dry-run              # 先看：多少段落、多少 token
codewiki enrich -root . -only 05-api-reference  # 先拿一篇试
codewiki enrich -root . -max-sections 10        # 分批跑
```

### 密钥存放

| 位置 | 内容 | 说明 |
|---|---|---|
| `~/.codewiki/config.json` | 供应商、模型、并发 | 可安全分享 |
| `~/.codewiki/credentials.json` | 仅密钥 | 0600 权限 |
| 环境变量 | `CODEWIKI_API_KEY` 或 `<PROVIDER>_API_KEY` | 优先级最高，适合 CI |

密钥**不会**写进项目目录，不会被提交进仓库。

## 什么算「项目代码」

分析对象必须是你自己写的代码，不是依赖库、生成物或测试脚手架。两道闸门：

**1. git 文件清单（主）**

仓库有 git 时，用 `git ls-files --cached --others --exclude-standard` 取文件。
这天然排除了 `.gitignore` 里的所有东西（`node_modules/`、`.venv/`、`dist/`、`.zread/`），
**不依赖目录名硬编码**。换任何项目都能自动适应。

**2. 目录名与产物名（兜底）**

无 git 时（或有人误提交了依赖）用名单拦：

- 依赖：`node_modules` `vendor` `bower_components` `third_party` `external` `deps`
  `site-packages` `dist-packages` `__pypackages__`
- 构建：`dist` `build` `out` `target` `.next` `.nuxt` `.svelte-kit` `.turbo`
- 缓存：`__pycache__` `.mypy_cache` `.pytest_cache` `.ruff_cache` `.tox` `.nox`
- 生成物：`*.min.js` `*.min.css` `*.bundle.js` `_pb2.py` `*.pb.go` `.g.dart` `*.generated.*`

**3. 测试代码不进入业务文档**

测试文件在 scan 阶段保留（质量文档需要它们），但生成文档时按类型过滤：

| 文档 | 测试代码 |
|---|---|
| 业务 / 架构 / 详细设计 / 数据模型 / 接口 / 流程 / 运维 / 变更 / 入门 | 排除 |
| 质量与风险 | 保留（测试地图就是它的一部分） |

`enrich` 选证据时同样排除 tests/ 与 mock/，否则会出现
「业务价值主张引用了 `extract-mock.ts`」这类错误。

## 十类文档

| # | 文档 | 读者 | 它回答的问题 |
|---|---|---|---|
| 01 | 业务说明 | 产品、新人、对接方 | 为谁解决什么问题？核心业务对象与规则是什么？ |
| 02 | 架构总览 | 工程师、评审 | 模块边界、依赖方向、选型理由、横切关注点 |
| 03 | 详细设计 | 接手实现的人 | 每个模块的职责、接口、数据流、并发与错误路径 |
| 04 | 数据模型 | 后端、DBA、分析 | 实体关系、字段语义、schema 演进史 |
| 05 | 接口参考 | 前端、集成方、测试 | 端点、入参出参、错误码、鉴权 |
| 06 | 端到端流程 | 所有人 | 一条业务请求如何穿过系统；异步任务与外部集成 |
| 07 | 运维与配置 | SRE、值班 | 配置矩阵、部署拓扑、可观测性、排障手册 |
| 08 | 质量与风险 | Tech Lead | 测试覆盖地图、信任边界、技术债 |
| 09 | 变更影响分析 | 要改代码的人 | 热点文件、改 X 会波及谁、变更 checklist |
| 10 | 入门导览 | 第一天上班的人 | 怎么跑起来、按什么顺序读代码、常见任务 |

可按项目裁剪：内部库可能不需要 06；纯前端项目 04 可以很薄。**但不要删掉 09 和 10**——
它们是「让人敢改代码」的关键，也是最容易被忽略的两篇。

## 出处标记

格式固定，一行一条，`verify` 靠它工作：

```
<!-- src: services/order/main.go:14-19 sha:f68d431e anchor:"type Order struct {" -->
```

- `path:start-end` —— 1-based，含两端。
- `sha` —— 该**片段**内容的哈希，不是全文哈希。这样文件别处改动不会误报。
- `anchor` —— 片段首行的文本指纹，用于内容没变但行号下移时重新定位。

手写时不必自己算 sha：写 `codewiki verify` 让它报错，或从 `facts.json` / 生成的骨架里
复制现成的标记。**不要手算**，也不要凭记忆写行号。

## 索引层：从代码定位文档

`wiki/links.json` 是文档与代码之间的双向索引，**只供消费方查询，不出现在 wiki 正文里**。

```bash
codewiki wiki -root <repo> -facts <facts.json> -out <wiki目录> -stage link
```

结构：

```json
{
  "pages": [
    {
      "slug": "query-over-effective-ontology",
      "title": "...",
      "files":   ["apps/api/src/yuanfang/modules/query/service.py"],
      "routes":  ["POST /spaces/{spaceId}/query/parse"],
      "tables":  ["query_execution"],
      "symbols": ["compile_query", "inject_permission_predicate"],
      "figures": 8,
      "cites":   25,
      "chars":   7000,
      "uncited": 4
    }
  ],
  "by_file":   { "…/query/service.py": ["query-over-effective-ontology"] },
  "by_table":  { "query_execution": ["query-over-effective-ontology"] },
  "by_route":  { "POST /spaces/{spaceId}/query/parse": ["…"] },
  "by_symbol": { "compile_query": ["…"] }
}
```

三个典型用法：

**用户问某个函数做什么** → 查 `by_symbol`，直接打开对应的页，不用全文搜索：

```bash
node -e "const l=require('./wiki/links.json'); console.log(l.by_symbol['compile_query'])"
```

**改动影响面** → 查 `by_table` / `by_route`，知道哪些页需要复核：

```bash
node -e "const l=require('./wiki/links.json'); console.log(l.by_table['space_member'])"
```

**定位某文件的说明** → 查 `by_file`：

```bash
node -e "const l=require('./wiki/links.json'); console.log(l.by_file['apps/api/src/yuanfang/settings.py'])"
```

索引同样用于增量更新：每页在 `wiki.json` 里记着依赖文件的哈希（`source_sha`），`-stage write` 只重写哈希变了的页。

## 提问：直接问代码和业务

文档生成之后，可以直接基于它回答问题，不需要读源码。

```bash
codewiki ask -root <repo> -facts <facts.json> -docs <wiki目录> "会话空闲后是怎么回收的"
```

流程：从问题里抽取实体（符号名、表名、路由、文件路径）→ 查 `links.json` 定位页面 → 全文检索补漏 → 材料不足时读对应源码 → LLM 合成带出处的回答。

输出形如：

```
结论：会话空闲后不是立即销毁，而是由 `Hub.ReapSessions()` 周期性扫描，
回收同时满足"无页面、无历史"的会话。…
Sources: [hub.go](go/pkg/server/hub.go#L548-L585)
```

只想知道哪几页相关、不想花 token 时用 `-hits`：

```bash
codewiki ask -root <repo> -facts <facts.json> -docs <wiki> -hits "MCP 工具怎么注册"
```

```
1. [245.5] 空闲会话由统一生命周期策略回收… — idle-session-lifecycle
2. [130.8] 测试围绕聊天传递、工具调用… — test-strategy-and-verification-matrix
```

适合的场景：

- 新人问「这块怎么工作」，比翻文档快
- 改代码前确认影响面（问「X 依赖哪些模块」）
- 验证文档是否讲清了某个机制（答不上来说明文档有缺口）

回答里的每个技术判断都带出处，可以直接跳到源码核对。

### 检索怎么变准的

三层机制，都在二进制里，不需要人工维护词表：

1. **查询改写**（默认开启）：模型先把问题改写成文档里的实际术语，再检索。问「浏览器和服务器之间用什么协议」，会改写成「WebSocket /ws SSE 双向通信」之类。`-no-rewrite` 可关闭（省一次调用，但口语化提问命中率会下降）。
2. **领域词表**：`codewiki wiki ... -stage glossary` 从文档自动生成 `glossary.json`。
   - 共现分析：同一页面高频共现的词（PMI 加权）
   - LLM 精修：读页面标题和摘要，产出同义词/上位词/中英对照
   - 词组形式如 `["协议", "WebSocket", "HTTP", "SSE"]`，用户说其中一个就能命中整组
3. **索引直连**：问题里出现符号名、表名、路由、文件路径时，走 `links.json` 直接定位页面，不受分词影响。

`glossary.json` 是可读可改的 JSON，发现分组不准可以直接编辑；删掉它则回退到纯共现分析。

## 质量门禁

`audit` 把「写得好不好」变成可计算、可失败的检查，阈值写在程序里而非提示词里：

```bash
codewiki audit -root <repo> -facts <facts.json> -docs <wiki目录>
# 不达标时退出码为 1，可直接接 CI
```

八项门禁（阈值写在 `cmd/codewiki/audit.go` 的 `qualityTargets`，改标准即改常量）：

| 指标 | 含义 | 默认目标 |
|---|---|---|
| 业务域覆盖 | 业务模型里的每个域在文档中有对应内容 | ≥ 90% |
| 业务链路覆盖 | 每条端到端链路被展开 | ≥ 70% |
| 图类型完整 | flowchart / sequenceDiagram / stateDiagram / erDiagram 四类齐全 | 必须齐全 |
| 状态机覆盖 | 有状态列的表画出状态图的比例 | ≥ 50% |
| 标识符密度 | 每千字反引号标识符数 | ≥ 12 |
| 出处密度 | 每千字 `Sources:` 数 | ≥ 2.0 |
| 图节点密度 | 每张 mermaid 图的平均节点数 | ≥ 6 |
| 无出处断言率 | 技术判断句中无出处引用的比例 | ≤ 35% |

路由覆盖、表覆盖、符号密度只作为参考输出，不参与通过判定——文档的价值在于讲清逻辑关系，不在于罗列全部接口和字段。数据表由 ER 图承载，接口由时序图承载。

不达标时会列出具体缺口：未覆盖的路由、未覆盖的表、有状态列却没有状态图的表。据此定向补写，而不是重跑全部。

## 边界与已知限制

这些限制是真实的，遇到时应当告诉用户，而不是假装文档完整：

- **抽取是启发式的**，不是 AST 解析。支持 Go、Python、TypeScript/JavaScript、Rust、Java、
  Kotlin、C#、PHP、Ruby 的常见声明形态，以及 SQL、Flask/FastAPI、Express、Spring、
  net/http、axum、actix 的路由写法。罕见语法会漏。
- **服务间调用不会出现在 import 图里**。走 HTTP/gRPC/消息的模块间依赖需要人工补充，
  `outline` 会在架构文档里提示这一点。
- **Go 匿名 handler 的方法分派可能推断不出**（当方法判断写在另一个函数里时），会标成 `ANY`。
- `docs/` 默认被排除在扫描外，防止生成物反过来污染事实。
- 生成的骨架里，表格是事实，`TODO` 是待办。**不要把 `TODO` 当成已完成的内容**。
- `enrich` 需要网络与 API key，会消耗真实 token。先用 `--dry-run` 看量。
- 推理模型的思考 token 也计费，但不会被写进文档。
- `enrich` 不会改标题里的 TODO（`### 流程一：TODO`）——标题属于骨架结构，
  需要人决定叫什么。运行后会提示还剩多少处。
- AI 写的内容受 `verify` 约束，但**不受事实约束**：它可能写一句正确但无关的话。
  出处能证明「这段代码存在」，不能证明「你的描述准确」。发布前仍需人读。

## 参考文件

- `references/writing-guide.md` —— 十类文档的写作规范、每类该写什么不该写什么、
  如何判断「这条论断有依据」、出处怎么放。
- `references/facts-schema.md` —— `facts.json` 的完整字段说明，扩展二进制或写
  自定义脚本时读。

## 扩展二进制

源代码在 `src/`，标准库实现，无第三方依赖：

```bash
cd src && go build -o ../bin/codewiki.exe .          # Windows
cd src && GOOS=linux GOARCH=amd64 go build -o ../bin/codewiki .   # 交叉编译
```

改抽取规则主要在 `extract.go`（符号）、`extract2.go`（路由/配置/表）、
`walker.go`（文件识别）。改动后请用真实仓库验证，不要只看编译通过。
