package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type synonymSet struct {
	index  map[string]int
	group  [][]string
	origin string
}

func newSynonymSet() *synonymSet {
	return &synonymSet{index: map[string]int{}}
}

func (s *synonymSet) add(group []string) {
	clean := make([]string, 0, len(group))
	seen := map[string]bool{}
	for _, w := range group {
		w = strings.ToLower(strings.TrimSpace(w))
		if len([]rune(w)) < 2 || seen[w] {
			continue
		}
		seen[w] = true
		clean = append(clean, w)
	}
	if len(clean) < 2 {
		return
	}
	idx := len(s.group)
	s.group = append(s.group, clean)
	for _, w := range clean {
		if _, ok := s.index[w]; !ok {
			s.index[w] = idx
		}
		r := []rune(w)
		if len(r) >= 4 && hasCJK(w) {
			prefix := string(r[:2])
			if _, ok := s.index[prefix]; !ok {
				s.index[prefix] = idx
			}
		}
	}
}

func hasCJK(s string) bool {
	for _, r := range s {
		if r >= 0x4e00 && r <= 0x9fff {
			return true
		}
	}
	return false
}

func mergeSynonymSets(base, extra *synonymSet) *synonymSet {
	if extra == nil || len(extra.group) == 0 {
		return base
	}
	for _, g := range extra.group {
		base.add(g)
	}
	return base
}

type glossaryFile struct {
	GeneratedAt string     `json:"generated_at"`
	Source      string     `json:"source"`
	Groups      [][]string `json:"groups"`
}

func loadGlossary(path string) *synonymSet {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var g glossaryFile
	if json.Unmarshal(raw, &g) != nil {
		return nil
	}
	s := newSynonymSet()
	for _, grp := range g.Groups {
		s.add(grp)
	}
	if len(s.group) == 0 {
		return nil
	}
	s.origin = path
	return s
}

func resolveGlossaryPath(docsDir, root string) string {
	for _, c := range []string{
		filepath.Join(docsDir, "glossary.json"),
		filepath.Join(root, ".codewiki", "glossary.json"),
	} {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return ""
}

const (
	coocMaxTermsPerDoc = 40
	coocMinDocFreq     = 2
	coocMinPairDocs    = 3
	coocMinPMI         = 1.2
	coocMaxGroups      = 200
)

type coocPair struct {
	a, b  string
	count int
	pmi   float64
}

func buildCooccurrence(docs []askDoc) *synonymSet {
	if len(docs) < 4 {
		return nil
	}
	docFreq := map[string]int{}
	pairDocs := map[string]int{}

	titleVocab := map[string]bool{}
	for _, d := range docs {
		for _, t := range tokenizeAsk(d.Title + " " + d.Section) {
			titleVocab[t] = true
		}
	}

	for _, d := range docs {
		type tfItem struct {
			term string
			n    int
		}
		items := make([]tfItem, 0, len(d.TF))
		for t, n := range d.TF {
			if n < 2 || len([]rune(t)) < 2 {
				continue
			}
			items = append(items, tfItem{t, n})
		}
		sort.Slice(items, func(i, j int) bool { return items[i].n > items[j].n })
		if len(items) > coocMaxTermsPerDoc {
			items = items[:coocMaxTermsPerDoc]
		}
		for _, it := range items {
			docFreq[it.term]++
		}
		for i := 0; i < len(items); i++ {
			for j := i + 1; j < len(items); j++ {
				a, b := items[i].term, items[j].term
				if a > b {
					a, b = b, a
				}
				pairDocs[a+"\x00"+b]++
			}
		}
	}

	n := float64(len(docs))
	var pairs []coocPair
	for key, cnt := range pairDocs {
		if cnt < coocMinPairDocs {
			continue
		}
		parts := strings.Split(key, "\x00")
		if len(parts) != 2 {
			continue
		}
		a, b := parts[0], parts[1]
		if !titleVocab[a] || !titleVocab[b] {
			continue
		}
		da, db := docFreq[a], docFreq[b]
		if da < coocMinDocFreq || db < coocMinDocFreq {
			continue
		}
		pJoint := float64(cnt) / n
		pA := float64(da) / n
		pB := float64(db) / n
		pmi := math.Log(pJoint / (pA * pB))
		if pmi < coocMinPMI {
			continue
		}
		pairs = append(pairs, coocPair{a: a, b: b, count: cnt, pmi: pmi})
	}

	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].pmi != pairs[j].pmi {
			return pairs[i].pmi > pairs[j].pmi
		}
		return pairs[i].count > pairs[j].count
	})
	if len(pairs) > coocMaxGroups {
		pairs = pairs[:coocMaxGroups]
	}

	parent := map[string]string{}
	var find func(string) string
	find = func(x string) string {
		p, ok := parent[x]
		if !ok {
			parent[x] = x
			return x
		}
		if p == x {
			return x
		}
		r := find(p)
		parent[x] = r
		return r
	}
	size := map[string]int{}
	union := func(a, b string) {
		ra, rb := find(a), find(b)
		if ra == rb {
			return
		}
		sa, sb := size[ra], size[rb]
		if sa == 0 {
			sa = 1
		}
		if sb == 0 {
			sb = 1
		}
		if sa+sb > 6 {
			return
		}
		parent[rb] = ra
		size[ra] = sa + sb
	}
	for _, p := range pairs {
		union(p.a, p.b)
	}

	clusters := map[string][]string{}
	for term := range parent {
		r := find(term)
		clusters[r] = append(clusters[r], term)
	}
	roots := make([]string, 0, len(clusters))
	for r := range clusters {
		roots = append(roots, r)
	}
	sort.Slice(roots, func(i, j int) bool {
		if len(clusters[roots[i]]) != len(clusters[roots[j]]) {
			return len(clusters[roots[i]]) > len(clusters[roots[j]])
		}
		return roots[i] < roots[j]
	})

	s := newSynonymSet()
	for _, r := range roots {
		if len(clusters[r]) < 2 {
			continue
		}
		terms := clusters[r]
		sort.Strings(terms)
		s.add(terms)
		if len(s.group) >= 120 {
			break
		}
	}
	s.origin = "cooccurrence"
	if len(s.group) == 0 {
		return nil
	}
	return s
}

func (s *synonymSet) expand(terms []string) []string {
	if s == nil || len(s.group) == 0 {
		return terms
	}
	extended := make([]string, 0, len(terms)*2)
	seen := map[string]bool{}
	for _, t := range terms {
		if !seen[t] {
			seen[t] = true
			extended = append(extended, t)
		}
	}
	for _, t := range terms {
		idx, ok := s.index[t]
		if !ok {
			continue
		}
		for _, alt := range s.group[idx] {
			if !seen[alt] {
				seen[alt] = true
				extended = append(extended, alt)
			}
		}
	}
	return extended
}

func writeGlossary(path string, groups [][]string, source string) error {
	data := glossaryFile{
		GeneratedAt: time.Now().Format(time.RFC3339),
		Source:      source,
		Groups:      groups,
	}
	b, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

func cooccurrenceGroups(docs []askDoc) [][]string {
	syn := buildCooccurrence(docs)
	if syn == nil {
		return nil
	}
	return syn.group
}

func cmdGlossary(f *Facts, docsDir string, out string, useLLM bool) int {
	plan := loadPlanFile(filepath.Join(docsDir, "wiki.json"))
	docs := loadAskDocs(docsDir, plan)
	if len(docs) == 0 {
		fmt.Fprintf(os.Stderr, "文档目录为空: %s\n", docsDir)
		return 1
	}

	groups := cooccurrenceGroups(docs)
	fmt.Printf("共现分析：%d 页 -> %d 组\n", len(docs), len(groups))

	if useLLM {
		cfg := loadLLMConfig()
		key := resolveAPIKey(cfg.Provider)
		if key == "" {
			fmt.Fprintln(os.Stderr, "未配置 API key，跳过 LLM 精修，只写共现结果")
		} else {
			llmGroups, err := refineGlossaryWithLLM(newLLMClient(cfg, key), docs, plan, groups)
			if err != nil {
				fmt.Fprintf(os.Stderr, "LLM 精修失败: %v（保留共现结果）\n", err)
			} else {
				groups = llmGroups
				fmt.Printf("LLM 精修：%d 组\n", len(groups))
			}
		}
	}

	if out == "" {
		out = filepath.Join(docsDir, "glossary.json")
	}
	if err := writeGlossary(out, groups, "cooccurrence+llm"); err != nil {
		fmt.Fprintf(os.Stderr, "写入失败: %v\n", err)
		return 1
	}
	fmt.Printf("→ %s\n", out)
	for i, g := range groups {
		if i >= 12 {
			fmt.Printf("  … 共 %d 组\n", len(groups))
			break
		}
		fmt.Printf("  %s\n", strings.Join(g, " / "))
	}
	return 0
}

func refineGlossaryWithLLM(client *LLMClient, docs []askDoc, plan *WikiPlan, seed [][]string) ([][]string, error) {
	var b strings.Builder
	b.WriteString("## 文档页面\n\n")
	focusBySlug := map[string]string{}
	if plan != nil {
		for _, pg := range plan.Pages {
			focusBySlug[pg.Slug] = pg.Focus
		}
	}
	for _, d := range docs {
		fmt.Fprintf(&b, "- [%s] %s\n", d.Section, d.Title)
		if f := focusBySlug[d.Slug]; f != "" {
			fmt.Fprintf(&b, "  摘要：%s\n", truncate(f, 160))
		}
	}
	b.WriteString("\n## 共现分析得到的候选词组\n\n")
	for _, g := range seed {
		b.WriteString("- " + strings.Join(g, " / ") + "\n")
	}

	system := `你在为一个代码库的文档检索系统构建检索词表。

目标：用户提问时的用词，通常和文档里的术语不一致。要把"指向同一事物的说法"归到一组，让检索能跨过这个缝隙。

每组可以包含三类词：
1. **同义词与中英对照**：会话 / session / 远程会话
2. **上位词与其具体实现**：协议 / WebSocket / HTTP / SSE / JSON-RPC —— 用户问"用什么协议"时要能找到讲 WebSocket 的页面
3. **口语说法与文档术语**：浏览器 / 前端 / web / 宿主页面

要求：
- 每组 2-6 个词，不要输出泛词组（系统、功能、模块、逻辑这类词没有区分度）
- 优先覆盖本项目核心概念的多种叫法
- 上位词必须给出该概念在本项目中的**具体实现名**，不要只给抽象概念
- 每个词组用字符串数组表示

输出 JSON：{"groups": [["词1","词2"], ...]}`

	user := fmt.Sprintf(`%s

请基于上面的文档页面标题和候选词组，输出精炼后的同义词表 JSON。`, b.String())

	out, _, err := client.Complete(system, user)
	if err != nil {
		return nil, err
	}
	block := firstValidJSON(out)
	if block == "" {
		return nil, fmt.Errorf("模型未产出合法 JSON")
	}
	var data struct {
		Groups [][]string `json:"groups"`
	}
	if err := json.Unmarshal([]byte(block), &data); err != nil {
		return nil, err
	}
	if len(data.Groups) == 0 {
		return nil, fmt.Errorf("模型返回空词组")
	}
	return data.Groups, nil
}
