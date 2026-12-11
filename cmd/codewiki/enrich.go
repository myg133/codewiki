package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
)

type docSection struct {
	HeadingPath []string
	HeadingLine int
	StartLine   int
	EndLine     int
	Body        string
	Level       int
	Todos       int
	HasAI       bool
}

type evidence struct {
	Index int
	Path  string
	Start int
	End   int
	Code  string
	Why   string
}

type enrichStats struct {
	Sections   int
	Filled     int
	Skipped    int
	Failed     int
	PromptToks int
	OutputToks int
}

var reHeadingAny = regexp.MustCompile(`^(#{1,6})\s+(.*)$`)

func parseSections(md string) []docSection {
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	var out []docSection
	var stack []string
	inFence := false

	i := 0
	for i < len(lines) {
		ln := lines[i]
		if strings.HasPrefix(strings.TrimSpace(ln), "```") {
			inFence = !inFence
			i++
			continue
		}
		if inFence {
			i++
			continue
		}
		m := reHeadingAny.FindStringSubmatch(ln)
		if m == nil {
			i++
			continue
		}
		level := len(m[1])
		title := strings.TrimSpace(m[2])

		if level-1 < len(stack) {
			stack = stack[:level-1]
		}
		for len(stack) < level-1 {
			stack = append(stack, "")
		}
		stack = append(stack, title)

		j := i + 1
		fence := false
		for j < len(lines) {
			t := lines[j]
			if strings.HasPrefix(strings.TrimSpace(t), "```") {
				fence = !fence
			}
			if !fence {
				if reHeadingAny.MatchString(t) {
					break
				}
			}
			j++
		}
		body := strings.Join(lines[i+1:j], "\n")
		path := make([]string, len(stack))
		copy(path, stack)
		out = append(out, docSection{
			HeadingPath: path,
			HeadingLine: i + 1,
			StartLine:   i + 2,
			EndLine:     j,
			Body:        body,
			Level:       level,
			Todos:       strings.Count(body, "TODO"),
			HasAI:       strings.Contains(body, "<!-- ai:"),
		})
		i = j
	}
	return out
}

var reSrcTagAny = regexp.MustCompile(`<!--\s*src:\s*(\S+?):(\d+)-(\d+)\s+sha:[0-9a-f]+\s+anchor:"[^"]*"\s*-->`)

func isTestPath(rel string) bool {
	low := strings.ToLower(rel)
	if strings.Contains(low, "/tests/") || strings.HasPrefix(low, "tests/") || strings.Contains(low, "/test/") {
		return true
	}
	if strings.Contains(low, "/__tests__/") || strings.Contains(low, "/fixtures/") || strings.Contains(low, "/testdata/") {
		return true
	}
	base := low
	if i := strings.LastIndex(low, "/"); i >= 0 {
		base = low[i+1:]
	}
	for _, suf := range []string{"_test.go", "_test.py", ".test.ts", ".test.js", ".spec.ts", ".spec.js"} {
		if strings.HasSuffix(base, suf) {
			return true
		}
	}
	if strings.HasPrefix(base, "test_") || strings.HasPrefix(base, "conftest.") {
		return true
	}
	if strings.Contains(base, "mock") || strings.Contains(low, "/mocks/") || strings.Contains(low, "/__mocks__/") {
		return true
	}
	return false
}

func collectEvidence(f *Facts, spec docSpec, sec docSection, maxCodeChars int) []evidence {
	type cand struct {
		path       string
		start, end int
		why        string
		weight     int
	}
	var cands []cand
	seen := map[string]bool{}
	allowTests := spec.Slug == "08-quality"
	addCand := func(path string, start, end int, why string, weight int) {
		if !allowTests && isTestPath(path) {
			return
		}
		key := fmt.Sprintf("%s:%d-%d", path, start, end)
		if seen[key] || start < 1 || end < start {
			return
		}
		lines := lineCount(f.Root, path)
		if lines == 0 {
			return
		}
		if end > lines {
			end = lines
		}
		seen[key] = true
		cands = append(cands, cand{path, start, end, why, weight})
	}

	bodyLower := strings.ToLower(sec.Body + " " + strings.Join(sec.HeadingPath, " "))

	for _, m := range reSrcTagAny.FindAllStringSubmatch(sec.Body, -1) {
		addCand(m[1], atoiSafe(m[2]), atoiSafe(m[3]), "章节已引用", 100)
	}

	for _, mod := range f.Modules {
		if mod.Name == "(root)" {
			continue
		}
		if containsFold(bodyLower, mod.Name) || containsFold(bodyLower, pathBase(mod.Name)) {
			p := firstFileInModule(f, mod.Name)
			if p != "" {
				addCand(p, 1, minInt(60, lineCount(f.Root, p)), "模块 `"+mod.Name+"` 的入口文件", 80)
			}
		}
	}

	for _, s := range f.Symbols {
		if !s.Exported || s.Name == "" {
			continue
		}
		if containsFold(bodyLower, s.Name) {
			addCand(s.Path, s.Line, s.End, "符号 `"+s.Name+"`", 70)
		}
	}

	for _, r := range f.Routes {
		if strings.Contains(bodyLower, strings.ToLower(r.Path)) {
			addCand(r.File, r.Line, minInt(r.Line+15, lineCount(f.Root, r.File)), "端点 "+r.Path, 60)
		}
	}

	for _, c := range f.Config {
		if strings.Contains(bodyLower, strings.ToLower(c.Name)) {
			addCand(c.File, c.Line, minInt(c.Line+6, lineCount(f.Root, c.File)), "配置 "+c.Name, 60)
		}
	}

	if len(cands) == 0 && len(f.Modules) > 0 {
		for _, mod := range f.Modules {
			if mod.Name == "(root)" {
				continue
			}
			if p := firstFileInModule(f, mod.Name); p != "" {
				addCand(p, 1, minInt(40, lineCount(f.Root, p)), "模块 `"+mod.Name+"`（相关度推断）", 10)
				break
			}
		}
	}

	sort.SliceStable(cands, func(i, j int) bool { return cands[i].weight > cands[j].weight })

	var out []evidence
	used := 0
	for _, c := range cands {
		code := readLines(f.Root, c.path, c.start, c.end)
		if code == "" {
			continue
		}

		cl := strings.Split(code, "\n")
		if len(cl) > 120 {
			cl = cl[:120]
			code = strings.Join(cl, "\n") + "\n…（已截断）"
		}
		if used+len(code) > maxCodeChars {
			continue
		}
		used += len(code)
		out = append(out, evidence{
			Index: len(out) + 1,
			Path:  c.path,
			Start: c.start,
			End:   minInt(c.end, c.start+len(cl)-1),
			Code:  code,
			Why:   c.why,
		})
		if len(out) >= 8 {
			break
		}
	}
	return out
}

func containsFold(haystack, needle string) bool {
	if needle == "" {
		return false
	}
	return strings.Contains(strings.ToLower(haystack), strings.ToLower(needle))
}

func readLines(root, path string, start, end int) string {
	b, ok := readFile(root, path)
	if !ok {
		return ""
	}
	lines := strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n")
	if start < 1 || end > len(lines) || start > end {
		return ""
	}
	return strings.Join(lines[start-1:end], "\n")
}

func atoiSafe(s string) int {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return n
		}
		n = n*10 + int(r-'0')
	}
	return n
}

const enrichSystemPrompt = `你是资深软件工程师，正在为这个仓库补全技术文档。

严格遵守以下规则，违反任何一条都会让文档失去价值：

1. 只能依据用户提供的代码片段（编号 S1、S2…）和文档已有内容写作。
   代码里看不到的信息（团队约定、性能数据、上线时间、组织架构）一律不写。
2. 引用代码时必须用 [S1] 这样的编号标注。不要在文中写具体的文件行号，
   行号由程序统一生成。
3. 如果某处确实缺少依据，就保留原文的 TODO 字样，不要用模糊措辞糊过去。
4. 输出纯 Markdown 正文，不要输出标题行（# 开头），不要重复文档已有的内容。
5. 不要写"这是一个优秀的系统"这类空话。每一句都要有信息量。
6. 语言与文档现有内容保持一致。
7. 绝对不要输出 TODO、待补充、尚待明确、待确认、需人工 这类占位措辞。
   证据不足就只写有依据的部分，或者干脆不写这一条 —— 不要把问题措辞留给读者。
8. 画 mermaid 图时严格遵守语法，否则图会渲染失败：
   - 节点 ID 只能用字母、数字、下划线，不能有中文、空格、连字符
   - 中文放进标签里：A["中文标签"]
   - sequenceDiagram 的 participant 必须先用 participant A as 中文名 声明，之后只用 A
   - erDiagram 字段格式是「类型 字段名」，约束用空格分隔（PK FK），不能用逗号
   - 不要输出空的 mermaid 块`

func buildUserPrompt(spec docSpec, sec docSection, block string, ev []evidence, language string) string {
	var b strings.Builder
	b.WriteString("## 文档\n\n")
	b.WriteString("标题：" + spec.Title + "\n")
	b.WriteString("读者：" + spec.Audience + "\n")
	b.WriteString("章节路径：" + strings.Join(sec.HeadingPath, " > ") + "\n")
	if len(spec.Questions) > 0 {
		b.WriteString("本文应回答：" + strings.Join(spec.Questions, "；") + "\n")
	}
	b.WriteString("\n")

	b.WriteString("## 需要你改写的原文片段\n\n")
	b.WriteString("下面是章节中**需要补全的那一段**，其余内容会原样保留。\n")
	b.WriteString("请把它改写成本项目真实的说明，替换掉其中的 TODO。\n\n")
	b.WriteString("```text\n" + block + "\n```\n\n")
	b.WriteString("注意：\n")
	b.WriteString("- 若原文是表格行（以 | 开头），返回的也必须是同样列数的表格行，不要加表头。\n")
	b.WriteString("- 若原文是 Markdown 列表，保持列表格式。\n")
	b.WriteString("- 保留原文中已有的代码引用标记，不要删。\n\n")

	if len(ev) > 0 {
		b.WriteString("## 代码证据\n\n")
		for _, e := range ev {
			b.WriteString(fmt.Sprintf("### [S%d] `%s` 第 %d-%d 行（%s）\n\n```\n%s\n```\n\n",
				e.Index, e.Path, e.Start, e.End, e.Why, e.Code))
		}
	} else {
		b.WriteString("## 代码证据\n\n（没有检索到相关代码。这种情况下应当保留 TODO，只写出你从文档已有内容能确定的推断。）\n\n")
	}

	b.WriteString("## 输出要求\n\n")
	if language == "en" {
		b.WriteString("Write the completed section body in English.")
	} else {
		b.WriteString("用简体中文写出补全后的章节正文。")
	}
	b.WriteString("只输出正文，不要包含章节标题，不要解释你在做什么。\n")
	return b.String()
}

var reEvidenceRef = regexp.MustCompile(`\[S(\d+)\]`)

type enrichOptions struct {
	Root        string
	Only        []string
	DryRun      bool
	Redo        bool
	MaxSections int
	Concurrency int
}

func buildEnrichJobs(f *Facts, docsDir string, onlySet map[string]bool, redo bool, done map[string]map[string]bool) []enrichJob {
	var jobs []enrichJob
	files := listDocFiles(docsDir)
	for _, path := range files {
		base := filepath.Base(path)
		if base == "README.md" {
			continue
		}
		rel, rerr := filepath.Rel(docsDir, path)
		if rerr != nil {
			continue
		}
		slug := strings.TrimSuffix(filepath.ToSlash(rel), ".md")
		if onlySet != nil && !onlySet[slug] {
			continue
		}
		docDone := done[slug]
		if docDone == nil {
			docDone = map[string]bool{}
		}
		specSlug := slug
		if i := strings.Index(slug, "/"); i >= 0 {
			specSlug = slug[:i]
		}
		spec, ok := specBySlug(specSlug)
		if !ok {
			continue
		}
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		for _, sec := range parseSections(string(b)) {

			if sec.Level <= 1 {
				continue
			}

			var ev []evidence
			evReady := false
			for _, blk := range splitBlocks(sec.Body, sec.StartLine) {
				key := blockHashKey(blk.Text)
				needsWork := strings.Contains(blk.Text, placeholderMarker)
				alreadyDone := docDone[key]
				if !needsWork && !(redo && alreadyDone) {
					continue
				}
				if !evReady {
					ev = collectEvidence(f, spec, sec, 6000)
					evReady = true
				}
				jobs = append(jobs, enrichJob{
					spec: spec, file: slug, sec: sec, block: blk.Text,
					start: blk.StartLine, end: blk.EndLine, ev: ev,
				})
			}
		}
	}

	return jobs
}

func listDocFiles(docsDir string) []string {
	var files []string
	_ = filepath.WalkDir(docsDir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if strings.HasSuffix(strings.ToLower(p), ".md") {
			files = append(files, p)
		}
		return nil
	})
	sort.Strings(files)
	return files
}

func countPlaceholders(docsDir string) int {
	total := 0
	files := listDocFiles(docsDir)
	for _, p := range files {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		total += strings.Count(string(b), placeholderMarker)
	}
	return total
}

func cmdEnrich(args []string) int {
	fs := newFlagSet("enrich")
	root := fs.String("root", ".", "仓库根目录")
	docs := fs.String("docs", "", "文档目录，默认沿用 outline 设定的位置")
	only := fs.String("only", "", "只处理指定文档，逗号分隔，如 01-business,05-api-reference")
	dryRun := fs.Bool("dry-run", false, "只统计将要处理的内容与预估开销，不调用模型")
	redo := fs.Bool("redo", false, "重写已由 AI 起草的段落")
	limit := fs.Int("max-sections", 0, "本次最多处理多少个章节（控制花费）")
	concurrency := fs.Int("concurrency", 0, "并发请求数，默认取配置值")
	model := fs.String("model", "", "临时覆盖模型名")
	baseURL := fs.String("base-url", "", "临时覆盖 API 地址")
	factsPath := fs.String("facts", "", "facts.json 路径，默认 <root>/.codewiki/facts.json")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	cfg := loadLLMConfig()
	if *model != "" {
		cfg.Model = *model
	}
	if *baseURL != "" {
		cfg.BaseURL = *baseURL
	}
	if *concurrency > 0 {
		cfg.Concurrency = *concurrency
	}

	fp := *factsPath
	if fp == "" {
		fp = filepath.Join(*root, ".codewiki", "facts.json")
	}
	f, err := loadFacts(fp)
	if err != nil {
		fmt.Fprintf(os.Stderr, "读取 facts 失败（先跑 codewiki scan）: %v\n", err)
		return 1
	}
	done := loadEnrichedIndex(*root)
	docsDir := resolveDocsDir(*root, *docs)

	var onlySet map[string]bool
	if *only != "" {
		onlySet = map[string]bool{}
		for _, s := range strings.Split(*only, ",") {
			onlySet[strings.TrimSpace(s)] = true
		}
	}

	jobs := buildEnrichJobs(f, docsDir, onlySet, *redo, done)
	if len(jobs) == 0 {
		fmt.Println("没有需要补全的 TODO 段落。")
		return 0
	}

	estPrompt := 0
	for _, j := range jobs {
		estPrompt += estimateTokens(enrichSystemPrompt) + estimateTokens(buildUserPrompt(j.spec, j.sec, j.block, j.ev, cfg.Language))
	}
	if *limit > 0 && len(jobs) > *limit {
		jobs = jobs[:*limit]
	}

	fmt.Printf("待补全章节：%d 个\n", len(jobs))
	fmt.Printf("模型：%s @ %s\n", cfg.Model, cfg.BaseURL)
	if *dryRun {
		byDoc := map[string]int{}
		for _, j := range jobs {
			byDoc[j.spec.Slug]++
		}
		fmt.Println("\n按文档分布：")
		for slug, n := range byDoc {
			fmt.Printf("  %-24s %d 个章节\n", slug, n)
		}
		fmt.Printf("\n预估输入 token：约 %d\n", estPrompt)
		_, limit, err := cfg.tokenLimit.parameter()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		if limit > 0 {
			fmt.Printf("预估输出 token：约 %d\n", len(jobs)*limit/2)
		}
		fmt.Println("\n（dry-run，未调用模型、未修改任何文件）")
		return 0
	}

	apiKey := resolveAPIKey(cfg.Provider)
	if apiKey == "" {
		fmt.Fprintf(os.Stderr, "未找到 API key。\n\n")
		fmt.Fprintf(os.Stderr, "任选一种方式配置：\n")
		fmt.Fprintf(os.Stderr, "  codewiki config -set-key <your-key>\n")
		fmt.Fprintf(os.Stderr, "  或设置环境变量 %s\n",
			strings.ToUpper(cfg.Provider)+"_API_KEY")
		fmt.Fprintf(os.Stderr, "\n当前供应商：%s，地址：%s\n", cfg.Provider, cfg.BaseURL)
		fmt.Fprintf(os.Stderr, "换供应商：codewiki config -provider deepseek|openai|zhipu|moonshot|qwen|ollama\n")
		return 1
	}

	client := newLLMClient(cfg, apiKey)
	for attempt := 1; attempt <= 3; attempt++ {
		if len(jobs) == 0 {
			break
		}
		if err := runEnrich(f, docsDir, jobs, client, cfg, *redo, done); err != nil {
			fmt.Fprintf(os.Stderr, "enrich 失败: %v\n", err)
			return 1
		}
		remaining := countPlaceholders(docsDir)
		if remaining == 0 {
			break
		}
		if attempt == 3 {
			fmt.Fprintf(os.Stderr, "警告：仍有 %d 处未能填充\n", remaining)
			break
		}
		fmt.Printf("  仍有 %d 处待填，自动重试第 %d 轮…\n", remaining, attempt+1)
		jobs = buildEnrichJobs(f, docsDir, onlySet, false, done)
	}
	return 0
}

func estimateTokens(s string) int {
	cjk := 0
	for _, r := range s {
		if r > 0x2E80 {
			cjk++
		}
	}
	return cjk + (len(s)-cjk*3)/4
}

func specBySlug(slug string) (docSpec, bool) {
	for _, s := range docSuite {
		if s.Slug == slug {
			return s, true
		}
	}
	return docSpec{}, false
}

type enrichJob struct {
	spec  docSpec
	file  string
	sec   docSection
	block string
	start int
	end   int
	ev    []evidence
}

type blockSpan struct {
	Text      string
	StartLine int
	EndLine   int
}

func splitBlocks(body string, bodyStartLine int) []blockSpan {
	lines := strings.Split(body, "\n")
	var out []blockSpan
	var cur []string
	curStart := 0
	flush := func(endIdx int) {
		if len(cur) == 0 {
			return
		}
		b := strings.Join(cur, "\n")
		start := bodyStartLine + curStart
		end := bodyStartLine + endIdx
		cur = nil
		if isOnlySrcTags(b) && len(out) > 0 {
			last := &out[len(out)-1]
			last.Text += "\n\n" + b
			last.EndLine = end
			return
		}
		out = append(out, blockSpan{Text: b, StartLine: start, EndLine: end})
	}
	inFence := false
	for i, ln := range lines {
		trimmed := strings.TrimSpace(ln)
		if strings.HasPrefix(trimmed, "```") {
			inFence = !inFence
		}
		if trimmed == "" && !inFence {
			flush(i - 1)
			curStart = i + 1
			continue
		}
		if len(cur) == 0 {
			curStart = i
		}
		cur = append(cur, ln)
	}
	flush(len(lines) - 1)
	return out
}

func isOnlySrcTags(block string) bool {
	sawTag := false
	for _, ln := range strings.Split(block, "\n") {
		t := strings.TrimSpace(ln)
		if t == "" {
			continue
		}
		if !reSrcTag.MatchString(t) {
			return false
		}
		sawTag = true
	}
	return sawTag
}

func runEnrich(f *Facts, docsDir string, jobs []enrichJob, client *LLMClient, cfg LLMConfig, redo bool, done map[string]map[string]bool) error {
	byDoc := map[string][]enrichJob{}
	var order []string
	for _, j := range jobs {
		slug := j.file
		if _, ok := byDoc[slug]; !ok {
			order = append(order, slug)
		}
		byDoc[slug] = append(byDoc[slug], j)
	}

	sem := make(chan struct{}, maxInt(1, cfg.Concurrency))
	var wg sync.WaitGroup
	var mu sync.Mutex
	total := &enrichStats{}

	for _, slug := range order {
		group := byDoc[slug]
		wg.Add(1)
		go func(slug string, group []enrichJob) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			keys, err := processDoc(f, docsDir, slug, group, client, cfg, total, &mu)
			if err != nil {
				mu.Lock()
				fmt.Fprintf(os.Stderr, "  [%s] 失败: %v\n", slug, err)
				total.Failed += len(group)
				mu.Unlock()
				return
			}
			if len(keys) > 0 {
				mu.Lock()
				if done[slug] == nil {
					done[slug] = map[string]bool{}
				}
				for _, k := range keys {
					done[slug][k] = true
				}
				mu.Unlock()
			}
		}(slug, group)
	}
	wg.Wait()

	fmt.Printf("\n完成：补全 %d 个章节，跳过 %d，失败 %d\n", total.Filled, total.Skipped, total.Failed)
	if err := saveEnrichedIndex(f.Root, done); err != nil {
		fmt.Fprintf(os.Stderr, "警告：无法保存补全索引: %v\n", err)
	}
	fmt.Printf("token 用量：输入约 %d，输出约 %d\n", total.PromptToks, total.OutputToks)
	if total.Filled > 0 {
		fmt.Println("\n下一步：运行 codewiki verify 检查新生成的出处是否准确。")
	}
	return nil
}
