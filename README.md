# codewiki

从源码生成人类可读的项目文档。单二进制，无运行时依赖，只用 Go 标准库。

它读代码，不读注释和文档——业务域、架构、状态机、数据模型都从源码结构和 LLM 归纳里来。

## 输出什么

`codewiki wiki` 产出的是一套主题式 wiki，每页回答一个具体问题：

```
# 系统由 API、Web 和执行工具三个应用共同支撑完整业务闭环

## 拓扑与职责边界          ← mermaid 图，边上标注协议
## 各部分分别负责什么        ← 对照表，含「不应承担的职责」
## 一次典型业务闭环          ← sequenceDiagram
## 为什么要拆成三个应用      ← 设计意图，不是复述代码
## 边界与陷阱               ← 多副本不安全、事务边界、绕过校验的路径
```

每页带出处：`…历史记录会按当前权限重新计算可见列… Sources: [execution_history.py](apps/api/src/yuanfang/modules/query/execution_history.py#L100-L225)`

另有一条模板化产物线（`outline` / `enrich` / `verify`），产出十类结构化文档（业务说明、架构、详细设计、数据模型、接口、流程、运维、质量、变更影响、入门），适合当参考手册。

## 构建

```bash
make build-all          # 三平台二进制 → bin/
# 或
pwsh ./build.ps1
```

把 `skill/` 目录复制到 `.agents/skills/codewiki`（或任意 skill 目录）即可使用。

## 安装

```bash
npm install -g @myg133/codewiki
codewiki --help
```

或免安装直接运行：

```bash
npx @myg133/codewiki scan -root . -out facts.json
```

支持 `win32-x64`、`linux-x64`、`linux-arm64`、`darwin-x64`、`darwin-arm64`。
npm 包本身只有几 KB 的启动器，二进制由平台子包提供，安装时按 `os`/`cpu`
自动选择，不会下载多余产物。

也可以直接从源码构建：

```bash
make build-all          # 三平台二进制 → bin/
pwsh ./build.ps1        # Windows
```

把 `skill/` 目录复制到 `.agents/skills/codewiki`（或任意 skill 目录）即可使用。

## 发布

### 本地手动发布

```bash
node npm/gen-platforms.js

CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags '-s -w' \
  -o npm/codewiki-win32-x64/bin/codewiki.exe ./cmd/codewiki
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags '-s -w' \
  -o npm/codewiki-linux-x64/bin/codewiki ./cmd/codewiki
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags '-s -w' \
  -o npm/codewiki-linux-arm64/bin/codewiki ./cmd/codewiki
CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 go build -trimpath -ldflags '-s -w' \
  -o npm/codewiki-darwin-x64/bin/codewiki ./cmd/codewiki
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags '-s -w' \
  -o npm/codewiki-darwin-arm64/bin/codewiki ./cmd/codewiki

npm login
node npm/publish.js --dry-run
node npm/publish.js
```

`publish.js` 会先发 5 个平台子包，全部成功后才发主包；已存在的版本自动跳过。

### CI 自动发布（OIDC）

推 tag 触发：

```bash
git tag v0.2.0
git push origin v0.2.0
```

首次发布必须在本地完成（包的设置页需要包已存在才能配置 trusted publisher）。之后在 npm 上为每个包配置 Trusted Publisher：

```
npmjs.com/package/@myg133/codewiki/access
  → Trusted Publisher
  → GitHub Actions
  → Organization: myg133
  → Repository: codewiki
  → Workflow: release.yml
```

配置后 workflow 通过 GitHub OIDC 换取短期凭证，**不需要 NPM_TOKEN secret**，
并且发布时自动附带 provenance 签名（`--provenance`）。

需要为 5 个平台子包同样配置一遍。

## 快速开始

```bash
# 1. 配置模型
codewiki config -set-key sk-xxx
codewiki config -set-provider openai -set-base-url http://localhost:8317/v1 -set-model MiniMax-M2.7-highspeed

# 2. 解析代码结构（纯本地，秒级）
codewiki scan -root /path/to/repo -out /path/to/out

# 3. 让 LLM 读代码归纳业务域（工具调用，约 2-5 分钟）
codewiki analyze -root /path/to/repo -facts /path/to/out/facts.json -out /path/to/out/business-model.json

# 4. 规划 wiki 页面清单
codewiki wiki -root /path/to/repo -facts /path/to/out/facts.json -out /path/to/out/wiki -stage plan

# 5. 逐页生成
codewiki wiki -root /path/to/repo -facts /path/to/out/facts.json -out /path/to/out/wiki -stage write -concurrency 4

# 6. 修图 + 生成索引 + 浏览
codewiki wiki -root /path/to/repo -facts /path/to/out/facts.json -out /path/to/out/wiki -stage fix
codewiki wiki -root /path/to/repo -facts /path/to/out/facts.json -out /path/to/out/wiki -stage index
codewiki serve -root /path/to/out -docs /path/to/out/wiki -port 9681
```

## 增量更新

代码改了不用全量重跑。

每页在 `wiki.json` 里记录它依赖的源码文件哈希（`source_sha`）。再次执行 `-stage write` 时：

```bash
codewiki wiki ... -stage write
#   · 跳过 三应用协同架构（源码未变）
#   ✓ 查询解析与执行分离以支持受控的数据访问
#   完成 1 篇，跳过 28 篇（源码未变）
```

只有 `evidence` 指向的文件发生变更、或路由/表清单变化的页面会被重写。

```bash
# 已有文档补记基线（不调用 LLM）
codewiki wiki ... -stage stamp

# 页面结构重构后重新规划
codewiki wiki ... -stage plan

# 强制全部重写
codewiki wiki ... -stage write -force
```

模型判断过时或源码结构大改时，重跑 `plan` 即可；`plan` 只规划标题和 focus，不写正文。

## 命令

| 命令 | 作用 | 调 LLM |
|---|---|---|
| `scan` | 解析文件、模块、符号、路由、表、依赖 | 否 |
| `analyze` | 工具调用循环，归纳业务域/实体/规则/链路 | 是 |
| `wiki` | 规划 → 逐页生成 → 修图 → 索引 | 是 |
| `outline` | 生成十类结构化文档骨架 | 否 |
| `enrich` | 用 LLM 填充骨架里的 `need` 占位 | 是 |
| `verify` | 校验出处哈希、未填充占位、mermaid 语法 | 否 |
| `ask` | 基于已生成的文档回答问题，带出处 | 是 |
| `serve` | 本地文档站点 | 否 |
| `config` | 模型配置与连通性测试 | 是 |

## 提问

文档生成之后可以直接提问，不用翻源码：

```bash
codewiki ask -root /path/to/repo -facts facts.json -docs wiki "会话空闲后是怎么回收的"
```

它从问题里抽取实体（符号名、表名、路由、文件路径），查 `links.json` 定位页面，
用全文检索补漏，材料不足时读对应源码，最后由模型合成带出处的回答：

```
结论：会话空闲后不是立即销毁，而是由 `Hub.ReapSessions()` 周期性扫描，
回收同时满足"无页面、无历史"的会话。…
Sources: [hub.go](go/pkg/server/hub.go#L548-L585)
```

只看命中页面、不花 token：

```bash
codewiki ask -root /path/to/repo -facts facts.json -docs wiki -hits "MCP 工具怎么注册"
```

`-hits` 会打印每页的得分和命中原因（符号名、表名、路由、文件），
可以用来判断文档覆盖是否够——搜不到说明这块文档有缺口。

## 设计要点

**出处可校验。** 每处引用记录 `path:line` 和该行内容的哈希。代码改动导致内容漂移时 `verify` 报错，`verify -fix` 自动修正行号。

**没有模板。** `wiki` 的章节结构由模型按该模块的实际逻辑决定——讲状态的页会有 `stateDiagram-v2`，讲部署的页会有 compose 拓扑图。模板化文档走 `outline` 那条线。

**图必须能渲染。** 生成后跑一遍修复：`[/path]` 会被 mermaid 当成平行四边形语法，边标签里的 `{id}` 会被当成菱形节点，`PK_FK` 不是合法的 ER 复合键。这些都在 `repairMermaid` 里自动处理。

**排除依赖与产物。** `node_modules`、`vendor`、`dist`、锁文件、生成代码不参与分析。

## 目录

```
cmd/codewiki/     Go 源码（package main，纯标准库）
skill/            SKILL.md、写作指南、模板；复制到 skill 目录即可用
  bin/            构建产物（不入库）
testdata/         回归用 fixture
build.ps1         Windows 构建脚本
Makefile          make build-all / install / fmt / vet
```

## 配置

```bash
codewiki config                    # 查看当前配置
codewiki config -temperature 1     # 设置采样温度，默认值为 1
codewiki config -set-key sk-xxx    # 写 ~/.codewiki/credentials.json
codewiki config -test              # 连通性测试
```

任意 OpenAI 兼容端点均可。按模型支持的字段选择一条命令设置响应上限。

| 请求字段 | 配置命令 |
| --- | --- |
| `max_completion_tokens`（GPT-6 系列） | `codewiki config -max-completion-tokens 8192` |
| `max_tokens` | `codewiki config -max-tokens 8192` |

也可以直接编辑 `~/.codewiki/config.json`。例如，配置 `"max_completion_tokens": 2048` 后，每次请求都会原样发送这个字段和值。改用 `"max_tokens": 2048` 即可切换到旧参数。两项都省略时使用服务端默认值，同时设置两个正值会提示冲突。运行 `codewiki config -json` 可查看生效配置。
