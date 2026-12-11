package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type ProductInfo struct {
	Name         string   `json:"name"`
	Purpose      string   `json:"purpose"`
	Problem      string   `json:"problem"`
	CoreConcepts []string `json:"core_concepts"`
	Audience     []string `json:"audience"`
}

type Journey struct {
	Name  string   `json:"name"`
	Steps []string `json:"steps"`
	Value string   `json:"value"`
}

type BusinessModel struct {
	Product   ProductInfo      `json:"product"`
	Domains   []BusinessDomain `json:"domains"`
	Entities  []BusinessEntity `json:"entities"`
	Rules     []BusinessRule   `json:"rules"`
	Actors    []Actor          `json:"actors"`
	Externals []ExternalSystem `json:"external_systems"`
	Journeys  []Journey        `json:"journeys"`
	Notes     string           `json:"architecture_notes"`
}

type BusinessDomain struct {
	Name         string   `json:"name"`
	Key          string   `json:"key"`
	Purpose      string   `json:"purpose"`
	Capabilities []string `json:"capabilities"`
	Entities     []string `json:"entities"`
	RoutesSample []string `json:"routes_sample"`
	DependsOn    []string `json:"depends_on"`
	Evidence     []string `json:"evidence"`
}

type BusinessEntity struct {
	Name    string   `json:"name"`
	Table   string   `json:"table"`
	Meaning string   `json:"meaning"`
	States  []string `json:"states"`
}

type BusinessRule struct {
	Rule       string `json:"rule"`
	EnforcedAt string `json:"enforced_at"`
}

type Actor struct {
	Name string `json:"name"`
	How  string `json:"how"`
}

type ExternalSystem struct {
	Name     string `json:"name"`
	Evidence string `json:"evidence"`
}

func analysisTools() []ToolDef {
	obj := func(props map[string]any, required ...string) map[string]any {
		return map[string]any{
			"type":       "object",
			"properties": props,
			"required":   required,
		}
	}
	str := func(desc string) map[string]any {
		return map[string]any{"type": "string", "description": desc}
	}
	num := func(desc string) map[string]any {
		return map[string]any{"type": "integer", "description": desc}
	}

	return []ToolDef{
		{Type: "function", Function: ToolFunction{
			Name:        "list_modules",
			Description: "列出代码模块及其规模、语言、依赖关系。用来了解项目由哪几块组成。",
			Parameters:  obj(map[string]any{}),
		}},
		{Type: "function", Function: ToolFunction{
			Name:        "list_routes",
			Description: "列出 HTTP 路由。可按路径关键字过滤，例如 prefix=spaces。用来确认某个业务域到底有哪些接口。",
			Parameters: obj(map[string]any{
				"prefix": str("路径关键字过滤，留空列出全部"),
				"limit":  num("最多返回多少条，默认 60"),
			}),
		}},
		{Type: "function", Function: ToolFunction{
			Name:        "list_tables",
			Description: "列出数据库表及其列。可按表名关键字过滤。用来确认业务实体的字段与约束。",
			Parameters: obj(map[string]any{
				"keyword": str("表名关键字，留空列出全部"),
				"limit":   num("最多返回多少张，默认 40"),
			}),
		}},
		{Type: "function", Function: ToolFunction{
			Name:        "search_symbols",
			Description: "按名字搜索函数/类/方法。返回位置、签名和注释。用来定位某个业务动作的实现。",
			Parameters: obj(map[string]any{
				"query": str("名字关键字，大小写不敏感"),
				"limit": num("最多返回多少条，默认 20"),
			}, "query"),
		}},
		{Type: "function", Function: ToolFunction{
			Name:        "read_file",
			Description: "读取文件的一段内容。用来看具体实现、注释或枚举定义。",
			Parameters: obj(map[string]any{
				"path":  str("相对仓库根的路径"),
				"start": num("起始行，1-based，默认 1"),
				"end":   num("结束行，含，默认 start+120"),
			}, "path"),
		}},
		{Type: "function", Function: ToolFunction{
			Name:        "find_callers",
			Description: "找出调用了某个符号的位置。用来判断一个函数是业务主链路还是辅助工具。",
			Parameters: obj(map[string]any{
				"name":  str("被调用的符号名"),
				"limit": num("最多返回多少条，默认 15"),
			}, "name"),
		}},
		{Type: "function", Function: ToolFunction{
			Name:        "submit_analysis",
			Description: "提交最终的业务模型。字段直接填结构化值，不要序列化成字符串。",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"product": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"name":          str("系统名称"),
							"purpose":       str("一句话说明解决什么问题"),
							"problem":       str("这个系统要解决的核心业务问题，3-5 句：现状痛点是什么、为什么现有做法不够、系统用什么方式解决"),
							"core_concepts": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
							"audience":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						},
						"required": []string{"name", "purpose", "problem"},
					},
					"domains": map[string]any{
						"type": "array",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"name":          str("中文业务域名称"),
								"key":           str("代码里的标识"),
								"purpose":       str("这个域解决什么业务问题"),
								"capabilities":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
								"entities":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
								"routes_sample": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
								"depends_on":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
								"evidence":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
							},
							"required": []string{"name", "purpose"},
						},
					},
					"entities": map[string]any{
						"type": "array",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"name":    str("业务实体名"),
								"table":   str("对应表名"),
								"meaning": str("它代表什么"),
								"states":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
							},
							"required": []string{"name"},
						},
					},
					"rules": map[string]any{
						"type": "array",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"rule":        str("业务规则描述"),
								"enforced_at": str("path:line"),
							},
							"required": []string{"rule"},
						},
					},
					"actors": map[string]any{
						"type": "array",
						"items": map[string]any{
							"type":       "object",
							"properties": map[string]any{"name": str("角色名"), "how": str("如何识别/鉴权")},
						},
					},
					"external_systems": map[string]any{
						"type": "array",
						"items": map[string]any{
							"type":       "object",
							"properties": map[string]any{"name": str("外部系统"), "evidence": str("path:line 或配置项")},
						},
					},
					"journeys": map[string]any{
						"type": "array",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"name":  str("链路名，如「从文档抽取到本体发布」"),
								"steps": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
								"value": str("这条链路对用户意味着什么"),
							},
							"required": []string{"name", "steps"},
						},
					},
					"architecture_notes": str("整体结构判断：单体还是微服务、分层方式、关键取舍"),
				},
				"required": []string{"product", "domains"},
			},
		}},
	}
}

type toolRunner struct {
	f      *Facts
	budget int
}

func (t *toolRunner) run(name, argsJSON string) (string, bool) {
	var args map[string]any
	if argsJSON != "" {
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return "参数 JSON 解析失败（可能因输出过长被截断）：" + err.Error() +
				"。请精简内容后重新调用，比如减少 domains 数量或缩短每个字段的长度。", false
		}
	}
	if args == nil {
		return "没有收到任何参数。请按 schema 填入结构化字段后重新调用。", false
	}
	getStr := func(k string) string {
		if v, ok := args[k].(string); ok {
			return v
		}
		return ""
	}
	getInt := func(k string, def int) int {
		if v, ok := args[k].(float64); ok {
			return int(v)
		}
		return def
	}

	switch name {
	case "list_modules":
		return t.listModules(), false
	case "list_routes":
		return t.listRoutes(getStr("prefix"), getInt("limit", 60)), false
	case "list_tables":
		return t.listTables(getStr("keyword"), getInt("limit", 40)), false
	case "search_symbols":
		return t.searchSymbols(getStr("query"), getInt("limit", 20)), false
	case "read_file":
		return t.readFile(getStr("path"), getInt("start", 1), getInt("end", 0)), false
	case "find_callers":
		return t.findCallers(getStr("name"), getInt("limit", 15)), false
	case "submit_analysis":

		if s, ok := args["model_json"].(string); ok && s != "" {
			return s, true
		}
		b, err := json.Marshal(args)
		if err != nil {
			return "提交内容无法序列化: " + err.Error(), false
		}
		return string(b), true
	}
	return "未知工具: " + name, false
}

func (t *toolRunner) clamp(s string, max int) string {
	if len(s) > max {
		s = s[:max] + "\n…（已截断）"
	}
	t.budget -= len(s)
	return s
}

func (t *toolRunner) listModules() string {
	var b strings.Builder
	for _, m := range t.f.Modules {
		fmt.Fprintf(&b, "- %s：%d 文件 / %d 行 / %s", m.Name, m.Files, m.Lines, strings.Join(m.Languages, ","))
		if len(m.DependsOn) > 0 {
			fmt.Fprintf(&b, "；依赖 %s", strings.Join(m.DependsOn, ","))
		}
		b.WriteString("\n")
	}
	return t.clamp(b.String(), 4000)
}

func (t *toolRunner) listRoutes(prefix string, limit int) string {
	if limit <= 0 {
		limit = 60
	}
	var b strings.Builder
	n := 0
	for _, r := range t.f.Routes {
		if prefix != "" && !strings.Contains(strings.ToLower(r.Path), strings.ToLower(prefix)) {
			continue
		}
		fmt.Fprintf(&b, "%s %s  (%s:%d)\n", r.Method, r.Path, r.File, r.Line)
		n++
		if n >= limit {
			b.WriteString("…（还有更多，用 prefix 缩小范围）\n")
			break
		}
	}
	if n == 0 {
		return "没有匹配的路由"
	}
	return t.clamp(b.String(), 6000)
}

func (t *toolRunner) listTables(keyword string, limit int) string {
	if limit <= 0 {
		limit = 40
	}

	if keyword == "" {
		var names []string
		for _, tb := range t.f.Tables {
			names = append(names, fmt.Sprintf("%s(%d)", tb.Name, len(tb.Columns)))
		}
		if len(names) == 0 {
			return "没有抽到表"
		}
		sort.Strings(names)
		return t.clamp("共 "+fmt.Sprint(len(names))+" 张表（名后括号为列数，用 keyword 看具体列）：\n"+strings.Join(names, ", "), 8000)
	}

	var b strings.Builder
	n := 0
	for _, tb := range t.f.Tables {
		if !strings.Contains(strings.ToLower(tb.Name), strings.ToLower(keyword)) {
			continue
		}
		fmt.Fprintf(&b, "- %s（%s:%d）", tb.Name, tb.File, tb.Line)
		if len(tb.Columns) > 0 {
			cols := tb.Columns
			if len(cols) > 24 {
				cols = cols[:24]
			}
			fmt.Fprintf(&b, "：%s", strings.Join(cols, ", "))
		}
		b.WriteString("\n")
		n++
		if n >= limit {
			break
		}
	}
	if n == 0 {
		return "没有匹配的表"
	}
	return t.clamp(b.String(), 6000)
}

func (t *toolRunner) searchSymbols(query string, limit int) string {
	if limit <= 0 {
		limit = 20
	}
	q := strings.ToLower(query)
	var hits []Symbol
	for _, s := range t.f.Symbols {
		if strings.Contains(strings.ToLower(s.Name), q) {
			hits = append(hits, s)
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].Path < hits[j].Path })
	var b strings.Builder
	for i, s := range hits {
		if i >= limit {
			break
		}
		name := s.Name
		if s.Receiver != "" {
			name = s.Receiver + "." + s.Name
		}
		fmt.Fprintf(&b, "- %s %s（%s:%d-%d）", s.Kind, name, s.Path, s.Line, s.End)
		if s.Doc != "" {
			fmt.Fprintf(&b, "  // %s", truncate(s.Doc, 80))
		}
		b.WriteString("\n")
	}
	if len(hits) == 0 {
		return "没有匹配的符号"
	}
	return t.clamp(b.String(), 5000)
}

func (t *toolRunner) readFile(path string, start, end int) string {
	if start < 1 {
		start = 1
	}
	total := lineCount(t.f.Root, path)
	if total == 0 {
		return "文件不存在或读不到: " + path
	}
	if end <= 0 || end < start {
		end = start + 120
	}
	if end > total {
		end = total
	}

	if end-start > 300 {
		end = start + 300
	}
	body := readLines(t.f.Root, path, start, end)
	if body == "" {
		return "读不到内容"
	}
	return t.clamp(fmt.Sprintf("// %s:%d-%d（共 %d 行）\n%s", path, start, end, total, body), 12000)
}

func (t *toolRunner) findCallers(name string, limit int) string {
	if limit <= 0 {
		limit = 15
	}
	var b strings.Builder
	n := 0
	for _, s := range t.f.Symbols {
		for _, c := range s.Calls {
			if c == name {
				fmt.Fprintf(&b, "- %s（%s:%d）\n", s.Name, s.Path, s.Line)
				n++
				break
			}
		}
		if n >= limit {
			break
		}
	}
	if n == 0 {
		return "没有找到调用方（可能是入口函数或名称不匹配）"
	}
	return t.clamp(b.String(), 3000)
}

const analystSystemPrompt = `你是资深系统分析师。你的任务：**只阅读源码**，推断这个系统做什么业务、怎么划分业务域。

你有一套工具可以主动调用。不要凭猜测下结论 —— 先取证，再判断。

## 工作方法

1. 先看全局：list_modules，了解项目由哪几块组成。
2. 找业务入口：list_routes，看系统对外提供什么能力。**注意 REST 资源嵌套**：
   /spaces/{id}/ontology/types 属于「本体建模」，不属于「空间管理」，
   要按最后的业务名词归类，不要按第一段路径。
3. 看数据模型：list_tables，表名和字段是业务名词最硬的来源。
4. 验证关键判断：用 read_file 看核心实现，用 find_callers 判断某个函数是主链路还是辅助。
5. 归纳后调用 submit_analysis 提交。

## 判断准则

- **业务域要有业务含义**。不要输出 "api"、"utils"、"core" 这种技术分层作为业务域。
- **区分核心与脚手架**。认证、日志、限流是横切能力，不是业务域。
- **实体从表来**。表名 → 业务实体；状态列 → 状态机。
- **规则要有出处**。校验逻辑、枚举约束、权限点都是业务规则。
- **不确定就说不确定**，不要编造。宁缺毋滥。

## 预算

工具返回的内容有限额。不要重复读同一文件。**总工具调用控制在 15 次以内**，超过就开始收尾。
先全局再局部：list_tables 不带参数会一次返回全部表名，不要逐张查。

## 提交

调用 submit_analysis，**直接填结构化字段**（不要把一个 JSON 字符串塞进某个字段）：

- product：系统名、一句话价值、**problem（要解决的核心业务问题，3-5 句）**、core_concepts（2-4 个贯穿全系统的核心概念，如「本体」「空间」）、使用者角色
- domains[]：name（中文业务域）、key（代码标识）、purpose、capabilities、entities、routes_sample、depends_on（它依赖哪些域，用于画域关系图）、evidence（path:line）
- journeys[]：**3-5 条端到端业务链路**，每条 name、steps（用户视角的步骤，不是代码函数名）、value（对用户意味着什么）
- entities[]：name、table、meaning、states（状态值）
- rules[]：rule、enforced_at（path:line）
- actors[]：name、how（如何识别/鉴权）
- external_systems[]：name、evidence
- architecture_notes：整体结构判断`

func cmdAnalyze(args []string) int {
	fs := newFlagSet("analyze")
	root := fs.String("root", ".", "仓库根目录")
	factsPath := fs.String("facts", "", "facts.json 路径")
	out := fs.String("out", "", "业务模型输出路径，默认 <root>/.codewiki/business-model.json")
	maxRounds := fs.Int("max-rounds", 30, "最多工具调用轮次（控制花费）")
	model := fs.String("model", "", "临时覆盖模型名")
	baseURL := fs.String("base-url", "", "临时覆盖 API 地址")
	if err := fs.Parse(args); err != nil {
		return 2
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

	cfg := loadLLMConfig()
	if *model != "" {
		cfg.Model = *model
	}
	if *baseURL != "" {
		cfg.BaseURL = *baseURL
	}
	key := resolveAPIKey(cfg.Provider)
	if key == "" {
		fmt.Fprintln(os.Stderr, "未找到 API key，先运行 codewiki config -set-key <key>")
		return 1
	}

	client := newLLMClient(cfg, key)
	runner := &toolRunner{f: f, budget: 200000}
	tools := analysisTools()

	overview := fmt.Sprintf(
		"仓库根：%s\n文件 %d 个，代码行 %d，语言：%s\n模块 %d 个，路由 %d 条，表 %d 张，符号 %d 个。\n\n请开始分析。",
		f.Root, f.Stats.Files, f.Stats.Lines, topLangs(f, 5),
		len(f.Modules), len(f.Routes), len(f.Tables), len(f.Symbols))

	msgs := []chatMessage{
		{Role: "system", Content: analystSystemPrompt},
		{Role: "user", Content: overview},
	}

	rounds, totalTokens := 0, 0
	var modelJSON string
	warned := false

	for rounds < *maxRounds {
		rounds++
		remaining := *maxRounds - rounds + 1

		roundsTools := tools
		switch {
		case remaining <= 2:

			roundsTools = onlySubmitTool(tools)
		case remaining <= 8 && !warned:
			warned = true
			msgs = append(msgs, chatMessage{
				Role:    "user",
				Content: fmt.Sprintf("注意：只剩 %d 轮工具调用。请停止探索，基于已获得的信息调用 submit_analysis 提交。", remaining),
			})
		}

		res, err := client.ChatWithTools(msgs, roundsTools)
		if err != nil {
			fmt.Fprintf(os.Stderr, "第 %d 轮失败: %v\n", rounds, err)
			return 1
		}
		totalTokens += res.Tokens

		if len(res.ToolCalls) == 0 {

			if j := extractJSONBlock(res.Content); j != "" {
				modelJSON = j
				break
			}
			msgs = append(msgs, chatMessage{Role: "assistant", Content: res.Content})
			msgs = append(msgs, chatMessage{
				Role: "user",
				Content: "请继续。要么调用工具取证，要么调用 submit_analysis 提交结构化结果。" +
					"不要只输出说明文字。",
			})
			continue
		}

		msgs = append(msgs, chatMessage{Role: "assistant", Content: res.Content, ToolCalls: res.ToolCalls})

		done := false
		for _, tc := range res.ToolCalls {
			outStr, isSubmit := runner.run(tc.Function.Name, tc.Function.Arguments)
			fmt.Printf("  [%d] %s(%s)\n", rounds, tc.Function.Name, truncate(tc.Function.Arguments, 100))
			if isSubmit {
				modelJSON = outStr
				done = true
				msgs = append(msgs, chatMessage{Role: "tool", ToolCallID: tc.ID, Content: "已收到业务模型。"})
				break
			}
			if runner.budget <= 0 {
				outStr = "预算已用尽，请基于已获得的信息调用 submit_analysis 提交。"
			}
			msgs = append(msgs, chatMessage{Role: "tool", ToolCallID: tc.ID, Content: outStr})
		}
		if done {
			break
		}
	}

	if modelJSON == "" {

		fmt.Println("  [归纳] 探索结束，基于观察记录生成业务模型…")
		summary := flattenMessages(msgs)
		out, tokens, cerr := client.Complete(
			"你是资深系统分析师。基于给定的探索记录，归纳出业务模型。只输出一个 JSON 代码块，不要解释。",
			summary+`

请输出业务模型 JSON，顶层字段如下，每个都要填：

- product: name, purpose（一句话）, problem（3-5 句：现状痛点、为什么不够、系统怎么解决）, core_concepts（2-4 个贯穿全系统的核心概念，如"本体""空间"）, audience
- domains[]: name, key, purpose, capabilities（3-6 条）, entities, routes_sample, depends_on（这个域依赖哪些其他域的名称或 key，用于画域关系图）, evidence
- entities[]: name, table, meaning, states
- rules[]: rule, enforced_at（path:line）
- actors[]: name, how
- external_systems[]: name, evidence
- journeys[]: 3-5 条端到端业务链路，每条含 name, steps（3-6 个用户视角的步骤，不是函数名）, value
- architecture_notes

problem、core_concepts、depends_on、journeys 都是必填，不要留空。`)
		totalTokens += tokens
		if cerr != nil {
			fmt.Fprintf(os.Stderr, "归纳失败: %v\n", cerr)
			return 1
		}
		modelJSON = extractJSONBlock(out)
	}

	if modelJSON == "" {
		fmt.Fprintln(os.Stderr, "模型未产出可解析的业务模型。")
		return 1
	}

	bm, perr := parseBusinessModel(modelJSON)
	if perr != nil {
		fmt.Fprintf(os.Stderr, "业务模型 JSON 解析失败: %v\n原始内容前 500 字：\n%s\n", perr, truncate(modelJSON, 500))
		return 1
	}

	outPath := *out
	if outPath == "" {
		outPath = filepath.Join(*root, ".codewiki", "business-model.json")
	}
	if bm.Product.Name == "" || bm.Product.Name == "/" {
		bm.Product.Name = filepath.Base(filepath.Clean(f.Root))
	}
	if bm.Product.Purpose == "" && len(bm.Domains) > 0 {
		bm.Product.Purpose = bm.Domains[0].Purpose
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "创建目录失败: %v\n", err)
		return 1
	}
	b, _ := json.MarshalIndent(bm, "", "  ")
	if err := os.WriteFile(outPath, append(b, '\n'), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "写入失败: %v\n", err)
		return 1
	}

	fmt.Printf("\n分析完成：%d 轮工具调用，%d token\n", rounds, totalTokens)
	fmt.Printf("业务域 %d 个，实体 %d 个，规则 %d 条\n", len(bm.Domains), len(bm.Entities), len(bm.Rules))
	fmt.Printf("→ %s\n", outPath)
	return 0
}

func pickStr(m map[string]any, keys ...string) string {
	for _, k := range keys {
		v, ok := m[k]
		if !ok {
			continue
		}
		switch t := v.(type) {
		case string:
			if strings.TrimSpace(t) != "" {
				return t
			}
		case []any:
			var parts []string
			for _, x := range t {
				if s, ok := x.(string); ok && strings.TrimSpace(s) != "" {
					parts = append(parts, s)
				}
			}
			if len(parts) > 0 {
				return strings.Join(parts, "；")
			}
		}
	}
	return ""
}

func pickStrs(m map[string]any, keys ...string) []string {
	for _, k := range keys {
		v, ok := m[k]
		if !ok {
			continue
		}
		switch t := v.(type) {
		case []any:
			var out []string
			for _, x := range t {
				switch s := x.(type) {
				case string:
					if strings.TrimSpace(s) != "" {
						out = append(out, s)
					}
				case map[string]any:
					if n := pickStr(s, "name", "title", "id"); n != "" {
						out = append(out, n)
					}
				}
			}
			if len(out) > 0 {
				return out
			}
		case string:
			if strings.TrimSpace(t) != "" {
				return []string{t}
			}
		}
	}
	return nil
}

func parseBusinessModel(raw string) (*BusinessModel, error) {
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil, err
	}
	bm := &BusinessModel{}

	if p, ok := m["product"].(map[string]any); ok {
		bm.Product.Name = pickStr(p, "name", "system_name", "title")
		bm.Product.Purpose = pickStr(p, "purpose", "positioning", "value", "description", "summary", "business_value", "one_liner")
		bm.Product.Problem = pickStr(p, "problem", "pain", "business_problem", "context")
		bm.Product.CoreConcepts = pickStrs(p, "core_concepts", "concepts", "key_concepts")
		bm.Product.Audience = pickStrs(p, "audience", "users", "roles", "stakeholders", "target_users")
	}
	if bm.Product.Purpose == "" {
		bm.Product.Purpose = pickStr(m, "summary", "overview", "description")
	}

	if arr, ok := m["domains"].([]any); ok {
		for _, item := range arr {
			d, ok := item.(map[string]any)
			if !ok {
				continue
			}
			bd := BusinessDomain{
				Name:         pickStr(d, "name", "title", "domain", "label"),
				Key:          pickStr(d, "key", "id", "code", "slug"),
				Purpose:      pickStr(d, "purpose", "description", "responsibility", "summary", "positioning"),
				Capabilities: pickStrs(d, "capabilities", "functions", "features", "operations"),
				Entities:     pickStrs(d, "entities", "objects", "models", "core_entities"),
				RoutesSample: pickStrs(d, "routes_sample", "routes", "endpoints", "apis"),
				DependsOn:    pickStrs(d, "depends_on", "dependencies", "requires"),
				Evidence:     pickStrs(d, "evidence", "sources", "refs", "code_refs"),
			}
			if bd.Name == "" {
				bd.Name = bd.Key
			}
			if bd.Name == "" {
				continue
			}
			bm.Domains = append(bm.Domains, bd)
		}
	}

	if arr, ok := m["entities"].([]any); ok {
		for _, item := range arr {
			e, ok := item.(map[string]any)
			if !ok {
				continue
			}
			be := BusinessEntity{
				Name:    pickStr(e, "name", "title", "entity"),
				Table:   pickStr(e, "table", "table_name", "persistence"),
				Meaning: pickStr(e, "meaning", "description", "purpose"),
				States:  pickStrs(e, "states", "status", "statuses", "lifecycle"),
			}
			if be.Name != "" {
				bm.Entities = append(bm.Entities, be)
			}
		}
	}

	if arr, ok := m["rules"].([]any); ok {
		for _, item := range arr {
			switch r := item.(type) {
			case string:
				bm.Rules = append(bm.Rules, BusinessRule{Rule: r})
			case map[string]any:
				br := BusinessRule{
					Rule:       pickStr(r, "rule", "description", "text", "constraint"),
					EnforcedAt: pickStr(r, "enforced_at", "location", "where", "source"),
				}
				if br.Rule != "" {
					bm.Rules = append(bm.Rules, br)
				}
			}
		}
	}

	if arr, ok := m["journeys"].([]any); ok {
		for _, item := range arr {
			j, ok := item.(map[string]any)
			if !ok {
				continue
			}
			jo := Journey{
				Name:  pickStr(j, "name", "title", "journey", "flow"),
				Steps: pickStrs(j, "steps", "stages", "actions"),
				Value: pickStr(j, "value", "benefit", "outcome"),
			}
			if jo.Name != "" && len(jo.Steps) > 0 {
				bm.Journeys = append(bm.Journeys, jo)
			}
		}
	}

	if arr, ok := m["actors"].([]any); ok {
		for _, item := range arr {
			switch a := item.(type) {
			case string:
				bm.Actors = append(bm.Actors, Actor{Name: a})
			case map[string]any:
				ac := Actor{Name: pickStr(a, "name", "role", "title"), How: pickStr(a, "how", "auth", "identification", "mechanism")}
				if ac.Name != "" {
					bm.Actors = append(bm.Actors, ac)
				}
			}
		}
	}

	for _, k := range []string{"external_systems", "externals", "integrations"} {
		arr, ok := m[k].([]any)
		if !ok {
			continue
		}
		for _, item := range arr {
			switch e := item.(type) {
			case string:
				bm.Externals = append(bm.Externals, ExternalSystem{Name: e})
			case map[string]any:
				es := ExternalSystem{Name: pickStr(e, "name", "system", "title"), Evidence: pickStr(e, "evidence", "source", "where")}
				if es.Name != "" {
					bm.Externals = append(bm.Externals, es)
				}
			}
		}
		break
	}

	bm.Notes = pickStr(m, "architecture_notes", "architecture", "structure_notes", "notes")

	if len(bm.Domains) == 0 {
		return nil, fmt.Errorf("业务模型里没有可用 domains（可能输出被截断）")
	}
	return bm, nil
}

func topLangs(f *Facts, n int) string {
	var parts []string
	for i, l := range f.Stats.ByLanguage {
		if i >= n {
			break
		}
		parts = append(parts, fmt.Sprintf("%s %d 行", l.Language, l.Code))
	}
	return strings.Join(parts, "，")
}

func flattenMessages(msgs []chatMessage) string {
	var b strings.Builder
	for _, m := range msgs {
		switch m.Role {
		case "system":
			continue
		case "user":
			fmt.Fprintf(&b, "【任务】%s\n\n", m.Content)
		case "assistant":
			if m.Content != "" {
				fmt.Fprintf(&b, "【分析】%s\n\n", m.Content)
			}
			for _, tc := range m.ToolCalls {
				fmt.Fprintf(&b, "【调用】%s(%s)\n", tc.Function.Name, truncate(tc.Function.Arguments, 300))
			}
		case "tool":
			fmt.Fprintf(&b, "【结果】%s\n\n", truncate(m.Content, 1500))
		}
	}
	return b.String()
}

func onlySubmitTool(tools []ToolDef) []ToolDef {
	for _, t := range tools {
		if t.Function.Name == "submit_analysis" {
			return []ToolDef{t}
		}
	}
	return tools
}

func extractJSONBlock(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.Index(s, "```json"); i >= 0 {
		s = s[i+len("```json"):]
		if j := strings.Index(s, "```"); j >= 0 {
			s = s[:j]
		}
		return strings.TrimSpace(s)
	}
	if i := strings.Index(s, "```"); i >= 0 {
		rest := s[i+3:]
		if nl := strings.Index(rest, "\n"); nl >= 0 {
			rest = rest[nl+1:]
		}
		if j := strings.Index(rest, "```"); j >= 0 {
			rest = rest[:j]
		}
		if t := strings.TrimSpace(rest); strings.HasPrefix(t, "{") {
			return closeJSON(t)
		}
	}
	if i := strings.Index(s, "{"); i >= 0 {
		return closeJSON(s[i:])
	}
	return ""
}

func closeJSON(s string) string {
	depth := 0
	inStr := false
	esc := false
	lastGood := -1
	for i := 0; i < len(s); i++ {
		c := s[i]
		if esc {
			esc = false
			continue
		}
		if c == '\\' && inStr {
			esc = true
			continue
		}
		if c == '"' {
			inStr = !inStr
			continue
		}
		if inStr {
			continue
		}
		switch c {
		case '{', '[':
			depth++
		case '}', ']':
			depth--
			if depth == 0 {
				return s[:i+1]
			}
			if depth > 0 {
				lastGood = i
			}
		}
	}
	if lastGood > 0 {
		tail := strings.TrimRight(s[:lastGood+1], " \n\t")
		if strings.HasSuffix(tail, ",") {
			tail = tail[:len(tail)-1]
		}
		depth = 0
		inStr = false
		for i := 0; i < len(tail); i++ {
			if tail[i] == '{' || tail[i] == '[' {
				depth++
			} else if tail[i] == '}' || tail[i] == ']' {
				depth--
			}
		}
		for depth > 0 {
			tail += "}"
			depth--
		}
		return tail
	}
	return ""
}
