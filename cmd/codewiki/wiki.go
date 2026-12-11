package main

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type WikiPage struct {
	Slug       string   `json:"slug"`
	Title      string   `json:"title"`
	Section    string   `json:"section"`
	Group      string   `json:"group,omitempty"`
	Level      string   `json:"level"`
	Focus      string   `json:"focus"`
	Evidence   []string `json:"evidence"`
	Routes     []string `json:"routes,omitempty"`
	Tables     []string `json:"tables,omitempty"`
	MustRoutes []string `json:"must_routes,omitempty"`
	MustTables []string `json:"must_tables,omitempty"`
	Sources    []string `json:"sources,omitempty"`
	SourceSHA  string   `json:"source_sha,omitempty"`
	WrittenAt  string   `json:"written_at,omitempty"`
}

type WikiPlan struct {
	Pages []WikiPage `json:"pages"`
}

func cmdWiki(args []string) int {
	fs := newFlagSet("wiki")
	root := fs.String("root", ".", "仓库根目录")
	factsPath := fs.String("facts", "", "facts.json 路径，默认 <root>/.codewiki/facts.json")
	out := fs.String("out", "", "输出目录，默认 <root>/.codewiki/wiki")
	pages := fs.Int("pages", 26, "目标页数")
	stage := fs.String("stage", "plan", "plan | write | all")
	concurrency := fs.Int("concurrency", 3, "生成并发数")
	force := fs.Bool("force", false, "忽略增量判断，全部重写")
	skipCite := fs.Bool("no-cite-fix", false, "跳过出处修正")
	only := fs.String("only", "", "只生成指定 slug（逗号分隔）")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	fp := *factsPath
	if fp == "" {
		fp = filepath.Join(*root, ".codewiki", "facts.json")
	}
	raw, err := os.ReadFile(fp)
	if err != nil {
		fmt.Fprintf(os.Stderr, "读取 facts 失败: %v\n", err)
		return 1
	}
	var facts Facts
	if err := json.Unmarshal(raw, &facts); err != nil {
		fmt.Fprintf(os.Stderr, "解析 facts 失败: %v\n", err)
		return 1
	}

	outDir := *out
	if outDir == "" {
		outDir = filepath.Join(*root, ".codewiki", "wiki")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "创建目录失败: %v\n", err)
		return 1
	}

	cfg := loadLLMConfig()
	key := resolveAPIKey(cfg.Provider)
	if key == "" {
		fmt.Fprintln(os.Stderr, "未找到 API key，先运行 codewiki config -set-key <key>")
		return 1
	}
	client := newLLMClient(cfg, key)

	planPath := filepath.Join(outDir, "wiki.json")
	var plan *WikiPlan

	if *stage == "plan" || *stage == "all" {
		fmt.Println("规划页面结构…")
		p, tokens, perr := planWiki(client, &facts, *pages)
		if perr != nil {
			fmt.Fprintf(os.Stderr, "规划失败: %v\n", perr)
			return 1
		}
		plan = p
		ar, at := assignCoverage(&facts, plan)
		fmt.Printf("  规划 %d 页，%d token，覆盖分配 %d 路由 / %d 表\n", len(plan.Pages), tokens, ar, at)
		for _, pg := range plan.Pages {
			fmt.Printf("    [%s] %s\n", pg.Section, pg.Title)
		}
		if b, err := json.MarshalIndent(plan, "", "  "); err == nil {
			_ = os.WriteFile(planPath, b, 0o644)
		}
	}

	if *stage == "write" || *stage == "all" {
		if plan == nil {
			b, err := os.ReadFile(planPath)
			if err != nil {
				fmt.Fprintf(os.Stderr, "读取计划失败，先运行 -stage plan: %v\n", err)
				return 1
			}
			plan = &WikiPlan{}
			if err := json.Unmarshal(b, plan); err != nil {
				fmt.Fprintf(os.Stderr, "解析计划失败: %v\n", err)
				return 1
			}
		}
		if *only != "" {
			want := map[string]bool{}
			for _, s := range strings.Split(*only, ",") {
				want[strings.TrimSpace(s)] = true
			}
			var kept []WikiPage
			for _, p := range plan.Pages {
				if want[p.Slug] {
					kept = append(kept, p)
				}
			}
			if len(kept) == 0 {
				fmt.Fprintln(os.Stderr, "没有匹配的 slug")
				return 1
			}
			full := plan
			plan = &WikiPlan{Pages: kept}
			defer func() {
				bySlug := map[string]WikiPage{}
				for _, p := range plan.Pages {
					bySlug[p.Slug] = p
				}
				for i := range full.Pages {
					if p, ok := bySlug[full.Pages[i].Slug]; ok {
						full.Pages[i] = p
					}
				}
				savePlan(full, planPath)
			}()
		}
		fmt.Printf("生成 %d 篇文档（并发 %d）…\n", len(plan.Pages), *concurrency)
		if written, failed, skipped := writeWiki(client, &facts, plan, outDir, *concurrency, *force); failed > 0 {
			fmt.Printf("  完成 %d 篇，跳过 %d 篇（源码未变），失败 %d 篇\n", written, skipped, failed)
			savePlan(plan, planPath)
			return 1
		} else if skipped > 0 {
			fmt.Printf("  完成 %d 篇，跳过 %d 篇（源码未变）\n", written, skipped)
		} else {
			fmt.Printf("  完成 %d 篇\n", written)
		}
		savePlan(plan, planPath)
		if !*skipCite {
			cts, cfx, cmiss := fixCitations(facts.Root, outDir)
			fmt.Printf("  出处 %d 条，修正 %d 条，无效 %d 条\n", cts, cfx, cmiss)
		}
		if err := writeReadableIndex(plan, outDir); err != nil {
			fmt.Fprintf(os.Stderr, "写索引失败: %v\n", err)
		}
	}

	if *stage == "index" {
		if plan == nil {
			b, err := os.ReadFile(planPath)
			if err == nil {
				plan = &WikiPlan{}
				_ = json.Unmarshal(b, plan)
			}
		}
		if plan != nil {
			if err := writeReadableIndex(plan, outDir); err != nil {
				fmt.Fprintf(os.Stderr, "写索引失败: %v\n", err)
				return 1
			}
			fmt.Println("已生成 index.md")
		}
	}

	if *stage == "assign" {
		if plan == nil {
			if b, err := os.ReadFile(planPath); err == nil {
				plan = &WikiPlan{}
				_ = json.Unmarshal(b, plan)
			}
		}
		if plan == nil {
			fmt.Fprintln(os.Stderr, "缺少 wiki.json")
			return 1
		}
		ar, at := assignCoverage(&facts, plan)
		savePlan(plan, planPath)
		fmt.Printf("覆盖分配：%d 路由 / %d 表\n", ar, at)
		for _, p := range plan.Pages {
			if len(p.MustRoutes) > 0 || len(p.MustTables) > 0 {
				fmt.Printf("  %-40s %d 路由 · %d 表\n", truncate(p.Title, 40), len(p.MustRoutes), len(p.MustTables))
			}
		}
	}

	if *stage == "link" || *stage == "all" {
		if plan == nil {
			if b, err := os.ReadFile(planPath); err == nil {
				plan = &WikiPlan{}
				_ = json.Unmarshal(b, plan)
			}
		}
		if cmdLinks(&facts, plan, outDir) != 0 {
			return 1
		}
	}

	if *stage == "glossary" {
		return cmdGlossary(&facts, outDir, "", !*skipCite)
	}

	if *stage == "audit" {
		bp := filepath.Join(facts.Root, ".codewiki", "business-model.json")
		return cmdAudit(&facts, loadBusinessModelForAudit(bp), outDir)
	}

	if *stage == "stamp" {
		if plan == nil {
			if b, err := os.ReadFile(planPath); err == nil {
				plan = &WikiPlan{}
				_ = json.Unmarshal(b, plan)
			}
		}
		if plan == nil {
			fmt.Fprintln(os.Stderr, "缺少 wiki.json")
			return 1
		}
		var stamped int
		for i := range plan.Pages {
			pg := &plan.Pages[i]
			if !fileExists(filepath.Join(outDir, pg.Slug+".md")) {
				continue
			}
			srcs := pageSources(&facts, pg)
			pg.Sources = srcs
			pg.SourceSHA = hashSources(&facts, pg, srcs)
			if pg.WrittenAt == "" {
				pg.WrittenAt = time.Now().Format(time.RFC3339)
			}
			stamped++
		}
		savePlan(plan, planPath)
		fmt.Printf("已标记 %d 篇的源码基线\n", stamped)
	}

	if *stage == "fix" {
		n, b := fixWikiMermaid(outDir)
		fmt.Printf("修复 %d 篇，%d 个图块\n", n, b)
	}

	if *stage == "check" || *stage == "all" {
		issues := checkMermaidInDir(outDir)
		if len(issues) == 0 {
			fmt.Println("Mermaid：全部通过")
		} else {
			fmt.Printf("Mermaid：%d 处问题\n", len(issues))
			for _, is := range issues {
				fmt.Printf("  %s:%d [%s] %s\n", is.File, is.Line, is.Kind, is.Detail)
			}
		}
	}

	if *stage == "cite" {
		cts, cfx, cmiss := fixCitations(facts.Root, outDir)
		fmt.Printf("出处 %d 条，修正 %d 条，无效 %d 条\n", cts, cfx, cmiss)
	}

	fmt.Printf("→ %s\n", outDir)
	return 0
}

func factsDigest(f *Facts) string {
	var b strings.Builder

	b.WriteString("## 项目规模\n\n")
	b.WriteString(fmt.Sprintf("文件 %d，代码行 %d，符号 %d，路由 %d，数据表 %d\n\n",
		len(f.Files), f.Stats.Lines, len(f.Symbols), len(f.Routes), len(f.Tables)))

	b.WriteString("## 模块\n\n")
	mods := append([]Module(nil), f.Modules...)
	sort.Slice(mods, func(i, j int) bool { return mods[i].Files > mods[j].Files })
	for _, m := range mods {
		if m.Name == "(root)" {
			continue
		}
		b.WriteString(fmt.Sprintf("- %s：%d 文件，%d 行\n", m.Name, m.Files, m.Lines))
	}
	b.WriteString("\n")

	b.WriteString("## 路由分组\n\n")
	groups := map[string][]string{}
	for _, r := range f.Routes {
		k := routeGroup(r.Path)
		groups[k] = append(groups[k], r.Method+" "+r.Path)
	}
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return len(groups[keys[i]]) > len(groups[keys[j]]) })
	for _, k := range keys {
		v := groups[k]
		sample := v
		if len(sample) > 8 {
			sample = sample[:8]
		}
		b.WriteString(fmt.Sprintf("- %s（%d 条）：%s\n", k, len(v), strings.Join(sample, "；")))
	}
	b.WriteString("\n")

	b.WriteString("## 数据表（前 60）\n\n")
	n := len(f.Tables)
	if n > 60 {
		n = 60
	}
	names := make([]string, 0, n)
	for i := 0; i < n; i++ {
		names = append(names, f.Tables[i].Name)
	}
	b.WriteString(strings.Join(names, "、") + "\n\n")

	if len(f.Capabilities) > 0 {
		b.WriteString("## 识别到的能力\n\n")
		capNames := make([]string, 0, len(f.Capabilities))
		for _, c := range f.Capabilities {
			capNames = append(capNames, c.Name)
		}
		b.WriteString(strings.Join(capNames, "、") + "\n\n")
	}

	if len(f.Vocabulary) > 0 {
		b.WriteString("## 领域词汇\n\n")
		vocab := make([]string, 0, 60)
		for i, v := range f.Vocabulary {
			if i >= 60 {
				break
			}
			vocab = append(vocab, v.Term)
		}
		b.WriteString(strings.Join(vocab, "、") + "\n")
	}

	return b.String()
}

func routeGroup(p string) string {
	p = strings.TrimPrefix(p, "/")
	parts := strings.Split(p, "/")
	if len(parts) == 0 {
		return "/"
	}
	if len(parts) >= 2 && (parts[0] == "api" || parts[0] == "v1" || parts[0] == "internal") {
		if len(parts) >= 3 {
			return "/" + strings.Join(parts[:3], "/")
		}
		return "/" + strings.Join(parts[:2], "/")
	}
	return "/" + parts[0]
}

func planWiki(client *LLMClient, f *Facts, target int) (*WikiPlan, int, error) {
	digest := factsDigest(f)

	system := `你是资深系统分析师，正在为一个代码仓库规划一套供人阅读的 wiki。

你的任务不是写文档，而是规划页面清单：决定这套 wiki 应该由哪些页面组成，每页讲什么。

规划原则：
1. **每个页面回答一个具体问题**。标题本身就是结论，读者看标题就知道答案。
   不要写"XX 模块介绍""XX 功能说明"这种目录名式的标题——那种标题等于没告诉你任何事。
   判断标准：把标题单独拿出来，读者能不能猜到这页的核心论断是什么。
2. **按读者认知顺序排**：先讲"这个系统解决什么问题"，再讲整体架构，再讲核心能力，最后讲工程质量与运维。
3. **section 要分到读者能按需跳转的粒度**。不要把所有业务能力塞进一个"核心能力"里。按项目实际情况选：
   - 快速上手：怎么把系统跑起来（依赖与服务启动、本地开发模式、配置与常用命令）——至少 2 篇
   - 架构总览：整体结构、模块边界、数据流、部署形态
   - 核心业务链路：端到端的主流程，每种业务一篇
   - 平台机制：横切能力（认证授权、审计、配置、错误处理、幂等）
   - 前端工程：有独立前端时单列（应用骨架、状态管理、组件约定）
   - 执行层/异步层：有独立的任务执行、调度、Agent 层时单列
   - 工程质量：测试策略、CI、迁移规范、可观测性、运维
   如果某个 section 会超过 6 篇，说明划分太粗，再拆一层。
4. **页面之间不重复**。每页有明确的 focus。
5. **evidence 必须真实存在**：只能填摘要里出现过的模块路径、路由、表名，或常见的入口文件（README.md、main.py、main.go、package.json 等）。
6. 一个页面可以覆盖多个相近主题，但不要为了凑数拆分。

输出必须是 JSON：{"pages":[{"slug","title","section","group","level","focus","evidence","routes","tables"}]}`

	user := fmt.Sprintf(`目标：规划约 %d 个页面的 wiki。

%s

请输出 JSON 计划。要求：
- slug 用小写英文和连字符，如 "three-app-architecture"
- title 用中文，是一句话结论
- level 取 Beginner / Intermediate / Advanced
- focus 写 3-4 句，必须包含：①这页回答的具体问题 ②读者能获得什么 ③这页的边界（不覆盖什么，避免和其他页重复）
- evidence 是文件路径数组，只能填上面的模块路径下的文件，或入口文件；不确定就留空数组
- routes 是摘要里出现过的 URL 路径（可选）
- tables 是摘要里出现过的表名（可选）

页面数量和覆盖面要匹配项目规模：模块多、路由多就多规划几页。`, target, digest)

	out, tokens, err := client.Complete(system, user)
	if err != nil {
		return nil, tokens, err
	}

	block := firstValidJSON(out)
	if block == "" {
		return nil, tokens, fmt.Errorf("模型未产出合法 JSON：%s", truncate(out, 300))
	}
	var plan WikiPlan
	if err := json.Unmarshal([]byte(block), &plan); err != nil {
		return nil, tokens, fmt.Errorf("解析计划失败: %v（原始内容：%s）", err, truncate(block, 300))
	}
	if len(plan.Pages) == 0 {
		return nil, tokens, fmt.Errorf("计划为空")
	}

	seen := map[string]bool{}
	for i := range plan.Pages {
		slug := plan.Pages[i].Slug
		if slug == "" {
			slug = fmt.Sprintf("page-%d", i+1)
		}
		if seen[slug] {
			slug = fmt.Sprintf("%s-%d", slug, i+1)
		}
		seen[slug] = true
		plan.Pages[i].Slug = slug
	}

	return &plan, tokens, nil
}

func writeWiki(client *LLMClient, f *Facts, plan *WikiPlan, outDir string, concurrency int, force bool) (int, int, int) {
	if concurrency < 1 {
		concurrency = 1
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, concurrency)
	var done, failed, skipped int64

	for i := range plan.Pages {
		pg := &plan.Pages[i]
		sources := pageSources(f, pg)
		sha := hashSources(f, pg, sources)

		target := filepath.Join(outDir, pg.Slug+".md")
		if !force && pg.SourceSHA == sha && sha != "" && fileExists(target) {
			fmt.Printf("  · 跳过 %s（源码未变）\n", pg.Title)
			atomic.AddInt64(&skipped, 1)
			continue
		}

		wg.Add(1)
		sem <- struct{}{}
		go func(idx int, srcs []string, s string) {
			defer wg.Done()
			defer func() { <-sem }()
			p := &plan.Pages[idx]
			if err := writeOnePage(client, f, p, outDir); err != nil {
				fmt.Fprintf(os.Stderr, "  失败 %s: %v\n", p.Slug, err)
				atomic.AddInt64(&failed, 1)
				return
			}
			p.Sources = srcs
			p.SourceSHA = s
			p.WrittenAt = time.Now().Format(time.RFC3339)
			fmt.Printf("  ✓ %s\n", p.Title)
			atomic.AddInt64(&done, 1)
		}(i, sources, sha)
	}
	wg.Wait()
	return int(done), int(failed), int(skipped)
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func pageSources(f *Facts, pg *WikiPage) []string {
	var out []string
	seen := map[string]bool{}
	for _, rel := range pg.Evidence {
		files, _ := expandEvidence(f, rel)
		for _, file := range files {
			if !seen[file] {
				seen[file] = true
				out = append(out, file)
			}
		}
	}
	sort.Strings(out)
	return out
}

func hashSources(f *Facts, pg *WikiPage, sources []string) string {
	shaByPath := map[string]string{}
	for _, fl := range f.Files {
		shaByPath[fl.Path] = fl.SHA
	}
	var b strings.Builder
	b.WriteString(pg.Focus)
	b.WriteString("|")
	for _, s := range sources {
		b.WriteString(s)
		b.WriteString("=")
		b.WriteString(shaByPath[s])
		b.WriteString(";")
	}
	b.WriteString("|")
	for _, r := range pg.Routes {
		b.WriteString(r)
		b.WriteString(";")
	}
	for _, t := range pg.Tables {
		b.WriteString(t)
		b.WriteString(";")
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(b.String()))
	return fmt.Sprintf("%016x", h.Sum64())
}

func savePlan(plan *WikiPlan, path string) {
	if path == "" {
		return
	}
	if b, err := json.MarshalIndent(plan, "", "  "); err == nil {
		_ = os.WriteFile(path, b, 0o644)
	}
}

func writeOnePage(client *LLMClient, f *Facts, pg *WikiPage, outDir string) error {
	ctx := pageContext(f, pg)

	system := `你在为一个代码仓库写 wiki 的其中一页。

写作要求：
1. **没有固定模板**。章节结构由这页的实际内容决定。如果讲的是分层架构，就分"拓扑/职责边界/关键不变式"；如果讲的是某个业务流程，就按步骤分段。不要套用"概述/功能/接口/总结"这种空泛结构。
2. **开篇一段话讲清这页回答什么问题**、为什么重要、是后续哪些内容的前置。第一句就是结论。
3. **图和表是主力表达**。涉及关系就画图（flowchart / sequenceDiagram / stateDiagram-v2 / erDiagram），涉及对比就上表。图要有语义：箭头方向、边上标注协议或条件、节点带端口或存储名。状态图必须标注转移条件。
4. **中文叙述，标识符保留原文**。用 ` + "`" + `反引号` + "`" + ` 包住代码标识符。
5. **出处内联**：每个关键论断后紧跟 ` + "`" + `Sources: [文件名](相对路径#L起-L止)` + "`" + `，放在句子或段落末尾。路径必须真实存在，行号必须在文件范围内。宁可少写一个出处，也不要编造。
6. **不写"本文档由 AI 生成"之类的话**，不写 TODO、不写"待补充"。
7. 长度按内容需要，通常 200-400 行。宁可深入讲透一个点，不要平铺罗列。
8. **每页必须有「边界与陷阱」小节**，只写源码里真实存在的限制：多副本不安全的地方、事务边界、超时与重试的缺口、绕过校验的路径、性能敏感的查询。每条要能指到具体代码。没有陷阱就不写这节，但不要用"需要注意"这种空话凑数。
9. **写清楚"为什么这样设计"**。看到一段特殊处理，先问它防的是什么问题，把那个问题写出来——这比复述代码有用得多。

禁止：把文件清单当内容、把函数名当章节标题、罗列全部接口而不解释设计意图。

**Mermaid 语法硬约束**（违反会让整张图不渲染）：
- 节点标签里出现 ` + "`/`" + ` 开头（如 ` + "`X[/srv/path]`" + `）会触发平行四边形语法，必须写成 ` + "`X[\"/srv/path\"]`" + ` 加引号。
- 边标签 ` + "`|...|`" + ` 里出现 ` + "`{}`" + ` 会被当成菱形节点，URL 里的 ` + "`{id}`" + ` 必须写成 ` + "`&lbrace;id&rbrace;`" + `。
- 边标签里避免 ` + "`()`" + `。
- sequenceDiagram 里 ` + "`Actor`" + `、` + "`Note`" + `、` + "`End`" + ` 是保留字，participant 名要换（如 ` + "`Performer`" + `）。
- erDiagram 复合键写 ` + "`PK, FK`" + `，不能写 ` + "`PK_FK`" + `。
- 不要混用图类型：flowchart 的 ` + "`-. text .->`" + ` 不能出现在 sequenceDiagram 里。`

	cover := ""
	if len(pg.MustRoutes) > 0 || len(pg.MustTables) > 0 {
		var cb strings.Builder
		cb.WriteString("# 本页必须覆盖（audit 会逐条核对，缺一不合格）\n\n")
		if len(pg.MustRoutes) > 0 {
			cb.WriteString("路由：\n")
			for _, r := range pg.MustRoutes {
				cb.WriteString("- " + r + "\n")
			}
			cb.WriteString("\n")
		}
		if len(pg.MustTables) > 0 {
			cb.WriteString("数据表：\n")
			for _, t := range pg.MustTables {
				cb.WriteString("- " + t + "\n")
			}
			cb.WriteString("\n")
		}
		cb.WriteString("这些名字必须原样出现在正文里（反引号包裹），并说明它们在业务流程中的角色。\n")
		cb.WriteString("**不要把它们做成「路由 | 说明」这类清单表**——接口是流程的载体，要融进叙述和时序图里。\n\n")
		cover = cb.String()
	}

	user := fmt.Sprintf(`# 本页任务

**标题**：%s
**章节**：%s
**读者层次**：%s

**这页要讲清楚**：
%s

%s# 写作指标（程序会计算，不达标整页不合格）

- 每千字至少 12 个反引号标识符（具体到函数名、字段名、常量名，不要写"系统会校验"这类空话）
- 每千字至少 2 处 `+"`Sources:`"+` 引用
- 涉及关系就画图；每张图至少 6 个节点，边要有语义（协议、条件、方向）
- 状态流转必须用 `+"`stateDiagram-v2`"+`，并标注转移条件
- 每个技术判断句后面必须有出处；没有出处的判断宁可不写

# 可用素材

%s

请直接输出这一页的 Markdown 正文（从一级标题开始，不要 frontmatter，不要代码围栏包裹整篇）。`, pg.Title, pg.Section, pg.Level, pg.Focus, cover, ctx)

	out, _, err := client.Complete(system, user)
	if err != nil {
		return err
	}
	body := strings.TrimSpace(out)
	body = stripThinkBlocks(body)
	body = strings.TrimPrefix(body, "```markdown")
	body = strings.TrimPrefix(body, "```md")
	body = strings.TrimSuffix(body, "```")
	if !strings.HasPrefix(body, "#") {
		body = "# " + pg.Title + "\n\n" + body
	}
	if len(body) < 300 {
		return fmt.Errorf("产出过短（%d 字节）", len(body))
	}

	path := filepath.Join(outDir, pg.Slug+".md")
	return os.WriteFile(path, []byte(body), 0o644)
}

func pageContext(f *Facts, pg *WikiPage) string {
	var b strings.Builder
	b.WriteString("## 仓库信息\n\n")
	b.WriteString(fmt.Sprintf("根目录：%s\n文件数：%d，代码行：%d\n\n", f.Root, len(f.Files), f.Stats.Lines))

	b.WriteString("## 模块\n\n")
	for _, m := range f.Modules {
		if m.Name == "(root)" {
			continue
		}
		b.WriteString(fmt.Sprintf("- %s（%d 文件，%d 行）\n", m.Name, m.Files, m.Lines))
	}
	b.WriteString("\n")

	if len(pg.Routes) > 0 {
		b.WriteString("## 本页相关路由\n\n")
		for _, r := range pg.Routes {
			b.WriteString("- " + r + "\n")
		}
		b.WriteString("\n")
	}

	if len(pg.Tables) > 0 {
		b.WriteString("## 本页相关数据表\n\n")
		for _, t := range pg.Tables {
			for _, ft := range f.Tables {
				if ft.Name == t {
					cols := ft.Columns
					if len(cols) > 20 {
						cols = cols[:20]
					}
					b.WriteString(fmt.Sprintf("- %s（%s）：%s\n", ft.Name, ft.File, strings.Join(cols, ", ")))
					break
				}
			}
		}
		b.WriteString("\n")
	}

	if len(pg.Evidence) > 0 {
		b.WriteString("## 源码素材\n\n")
		total := 0
		for _, rel := range pg.Evidence {
			if total > 120000 {
				b.WriteString("\n（素材已达上限，其余省略）\n")
				break
			}
			files, syms := expandEvidence(f, rel)
			if len(syms) > 0 {
				b.WriteString(fmt.Sprintf("### `%s` 的关键符号\n\n", rel))
				for _, s := range syms {
					desc := s.Doc
					if desc == "" {
						desc = s.Signature
					}
					if desc == "" {
						desc = s.Kind
					}
					b.WriteString(fmt.Sprintf("- `%s`（%s）— %s\n", s.Name, s.Path, truncate(desc, 120)))
				}
				b.WriteString("\n")
			}
			for _, file := range files {
				if total > 120000 {
					break
				}
				data, err := os.ReadFile(filepath.Join(f.Root, filepath.FromSlash(file)))
				if err != nil {
					continue
				}
				content := string(data)
				if len(content) > 26000 {
					lines := strings.Split(content, "\n")
					if len(lines) > 600 {
						content = strings.Join(lines[:600], "\n") + "\n…（已截断）"
					} else {
						content = content[:26000] + "\n…（已截断）"
					}
				}
				total += len(content)
				b.WriteString(fmt.Sprintf("### `%s`\n\n```\n%s\n```\n\n", file, content))
			}
		}
	}

	return b.String()
}
func firstValidJSON(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] != '{' {
			continue
		}
		cand := closeJSON(s[i:])
		if cand == "" {
			continue
		}
		var probe map[string]any
		if json.Unmarshal([]byte(cand), &probe) == nil {
			return cand
		}
	}
	return ""
}
func expandEvidence(f *Facts, rel string) ([]string, []Symbol) {
	full := filepath.Join(f.Root, filepath.FromSlash(rel))
	st, err := os.Stat(full)
	if err != nil {
		return nil, nil
	}
	if !st.IsDir() {
		return []string{rel}, nil
	}

	prefix := strings.TrimSuffix(rel, "/") + "/"
	type cand struct {
		path string
		code int
	}
	var cands []cand
	for _, fl := range f.Files {
		if !strings.HasPrefix(fl.Path, prefix) {
			continue
		}
		low := strings.ToLower(fl.Path)
		if strings.Contains(low, "/test") || strings.Contains(low, "migrations/") || strings.HasSuffix(low, "_test.go") {
			continue
		}
		if fl.CodeLines < 40 {
			continue
		}
		cands = append(cands, cand{fl.Path, fl.CodeLines})
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].code > cands[j].code })
	var files []string
	for i := 0; i < len(cands) && i < 6; i++ {
		files = append(files, cands[i].path)
	}

	var syms []Symbol
	for _, s := range f.Symbols {
		if !strings.HasPrefix(s.Path, prefix) || !s.Exported {
			continue
		}
		if s.Kind == "const" || s.Kind == "var" {
			continue
		}
		syms = append(syms, s)
	}
	sort.Slice(syms, func(i, j int) bool {
		si := len(syms[i].Calls) + syms[i].End - syms[i].Line
		sj := len(syms[j].Calls) + syms[j].End - syms[j].Line
		return si > sj
	})
	if len(syms) > 40 {
		syms = syms[:40]
	}
	return files, syms
}

var (
	reCitation = regexp.MustCompile(`\[([^\]]+)\]\(([^)\s#]+)(?:#L(\d+)(?:-L(\d+))?)?\)`)
	citeCache  = map[string]int{}
)

func fixCitations(root, dir string) (total, fixed, missing int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		src := string(raw)
		changed := false
		out := reCitation.ReplaceAllStringFunc(src, func(m string) string {
			total++
			parts := reCitation.FindStringSubmatch(m)
			label := parts[1]
			rel := parts[2]
			lineCount, ok := citeCache[rel]
			if !ok {
				lineCount = countFileLines(filepath.Join(root, filepath.FromSlash(rel)))
				citeCache[rel] = lineCount
			}
			if lineCount <= 0 {
				missing++
				changed = true
				return label
			}
			if parts[3] == "" {
				return m
			}
			l1, _ := strconv.Atoi(parts[3])
			l2 := l1
			if parts[4] != "" {
				l2, _ = strconv.Atoi(parts[4])
			}
			if l1 < 1 {
				l1 = 1
			}
			if l2 > lineCount {
				l2 = lineCount
			}
			if l1 > lineCount {
				l1 = lineCount
			}
			if l1 != mustAtoi(parts[3]) || (parts[4] != "" && l2 != mustAtoi(parts[4])) {
				fixed++
				changed = true
			}
			return fmt.Sprintf("[%s](%s#L%d-L%d)", label, rel, l1, l2)
		})
		if changed {
			_ = os.WriteFile(path, []byte(out), 0o644)
		}
	}
	return
}

func mustAtoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

func countFileLines(path string) int {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	buf := make([]byte, 32*1024)
	count := 0
	lastByte := byte(10)
	for {
		n, err := f.Read(buf)
		for i := 0; i < n; i++ {
			if buf[i] == 10 {
				count++
			}
		}
		if n > 0 {
			lastByte = buf[n-1]
		}
		if err != nil {
			break
		}
	}
	if lastByte != 10 && count > 0 {
		count++
	}
	return count
}

func writeReadableIndex(plan *WikiPlan, outDir string) error {
	var b strings.Builder
	b.WriteString("# 项目 Wiki\n\n")
	b.WriteString("> 按读者认知顺序组织。每页回答一个具体问题。\n\n")

	order := []string{"快速上手", "架构总览", "核心能力", "平台机制", "工程质量"}
	seen := map[string]bool{}
	bySection := map[string][]WikiPage{}
	var extra []string
	for _, p := range plan.Pages {
		s := p.Section
		if !seen[s] {
			seen[s] = true
		}
		bySection[s] = append(bySection[s], p)
	}

	for _, s := range order {
		items, ok := bySection[s]
		if !ok || len(items) == 0 {
			continue
		}
		b.WriteString("## " + s + "\n\n")
		curGroup := ""
		for _, p := range items {
			if p.Group != "" && p.Group != curGroup {
				curGroup = p.Group
				b.WriteString("**" + curGroup + "**\n\n")
			}
			b.WriteString(fmt.Sprintf("- [%s](%s.md)", p.Title, p.Slug))
			if p.Focus != "" {
				one := firstSentence(p.Focus)
				if one != "" {
					b.WriteString(" — " + one)
				}
			}
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}

	for s, items := range bySection {
		if contains(order, s) {
			continue
		}
		extra = append(extra, s)
		b.WriteString("## " + s + "\n\n")
		for _, p := range items {
			b.WriteString(fmt.Sprintf("- [%s](%s.md)\n", p.Title, p.Slug))
		}
		b.WriteString("\n")
	}

	return os.WriteFile(filepath.Join(outDir, "index.md"), []byte(b.String()), 0o644)
}

func firstSentence(s string) string {
	for _, sep := range []string{"。", "；", "\n"} {
		if i := strings.Index(s, sep); i > 0 {
			return strings.TrimSpace(s[:i])
		}
	}
	r := []rune(s)
	if len(r) > 60 {
		return string(r[:60]) + "…"
	}
	return strings.TrimSpace(s)
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func fixWikiMermaid(dir string) (int, int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, 0
	}
	var files, blocks int
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		lines := strings.Split(string(raw), "\n")
		changed := false
		inBlock := false
		var body []string
		var out []string
		for _, ln := range lines {
			trimmed := strings.TrimSpace(ln)
			if !inBlock && strings.HasPrefix(trimmed, "```mermaid") {
				inBlock = true
				body = nil
				out = append(out, ln)
				continue
			}
			if inBlock && trimmed == "```" {
				inBlock = false
				blocks++
				fixed := repairMermaid(body)
				for _, f := range fixed {
					out = append(out, f)
				}
				if strings.Join(fixed, "\n") != strings.Join(body, "\n") {
					changed = true
				}
				out = append(out, ln)
				continue
			}
			if inBlock {
				body = append(body, ln)
				continue
			}
			out = append(out, ln)
		}
		if changed {
			_ = os.WriteFile(path, []byte(strings.Join(out, "\n")), 0o644)
			files++
		}
	}
	return files, blocks
}

func assignCoverage(f *Facts, plan *WikiPlan) (int, int) {
	if plan == nil || len(plan.Pages) == 0 {
		return 0, 0
	}
	for i := range plan.Pages {
		plan.Pages[i].MustRoutes = nil
		plan.Pages[i].MustTables = nil
	}

	const maxRoutesPerPage = 12
	const maxTablesPerPage = 10

	assignedRoutes := 0
	for _, rt := range f.Routes {
		best, bestScore := -1, 0
		for i := range plan.Pages {
			if isOverviewPage(&plan.Pages[i]) || isEngineeringPage(&plan.Pages[i]) {
				continue
			}
			if len(plan.Pages[i].MustRoutes) >= maxRoutesPerPage {
				continue
			}
			s := matchScore(rt.Path, &plan.Pages[i])
			for _, ev := range plan.Pages[i].Evidence {
				if ev != "" && strings.HasPrefix(rt.File, ev) {
					s += 3
				}
			}
			for _, w := range splitWords(rt.File) {
				if len(w) >= 4 && !isStopWord(w) && strings.Contains(strings.ToLower(plan.Pages[i].Slug), w) {
					s += 2
				}
			}
			if s > bestScore {
				bestScore, best = s, i
			}
		}
		if best >= 0 && bestScore >= 2 {
			plan.Pages[best].MustRoutes = append(plan.Pages[best].MustRoutes, rt.Method+" "+rt.Path)
			assignedRoutes++
		}
	}

	assignedTables := 0
	for _, tb := range f.Tables {
		best, bestScore := -1, 0
		for i := range plan.Pages {
			if len(plan.Pages[i].MustTables) >= maxTablesPerPage {
				continue
			}
			s := matchScore(tb.Name, &plan.Pages[i])
			if s > bestScore {
				bestScore, best = s, i
			}
		}
		if best >= 0 && bestScore >= 1 {
			plan.Pages[best].MustTables = append(plan.Pages[best].MustTables, tb.Name)
			assignedTables++
		}
	}
	return assignedRoutes, assignedTables
}

func isEngineeringPage(p *WikiPage) bool {
	if strings.Contains(p.Section, "工程") || strings.Contains(p.Section, "快速") {
		return true
	}
	for _, kw := range []string{"setup", "config", "test", "ci-", "migration", "deploy", "local-dev", "release", "health"} {
		if strings.Contains(p.Slug, kw) {
			return true
		}
	}
	return false
}

func isOverviewPage(p *WikiPage) bool {
	sec := p.Section
	return strings.Contains(sec, "概览") || strings.Contains(sec, "架构")
}

func matchScore(term string, p *WikiPage) int {
	hay := strings.ToLower(p.Slug + " " + p.Title + " " + p.Focus + " " + strings.Join(p.Evidence, " "))
	words := splitWords(term)
	score := 0
	for _, w := range words {
		if len(w) < 3 {
			continue
		}
		if isStopWord(w) {
			continue
		}
		if strings.Contains(hay, w) {
			score++
		}
	}
	return score
}

func splitWords(s string) []string {
	var out []string
	var cur strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			cur.WriteRune(r)
		} else if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func isStopWord(w string) bool {
	switch w {
	case "the", "and", "for", "get", "post", "put", "patch", "delete", "api", "internal", "spaces", "space", "id":
		return true
	}
	return false
}
