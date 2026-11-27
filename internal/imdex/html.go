package imdex

import (
	"strings"

	"golang.org/x/net/html"
)

// HTMLToMarkdown 把 HTML 文档转成适合现有切块器的 markdown 文本。
//
// 库里的 html 是排版过的期刊版：侧边导航、CSS、SVG 图占了很大篇幅，
// 直接 strip 标签会把导航链接塞进索引。这里只取 main（没有就取 body），
// 把标题、段落、列表、代码块、表格还原成 markdown 形态，供 Split 按
// ##/### 切块；查看器拿到 chunk.Body 后正好按 markdown 渲染。
func HTMLToMarkdown(raw string) string {
	doc, err := html.Parse(strings.NewReader(raw))
	if err != nil {
		return ""
	}
	root := findElement(doc, "main")
	if root == nil {
		root = findElement(doc, "body")
	}
	if root == nil {
		root = doc
	}
	var b strings.Builder
	writeHTMLNode(root, &b)
	return strings.TrimSpace(b.String())
}

// findElement 深度优先找第一个指定标签。
func findElement(n *html.Node, tag string) *html.Node {
	if n.Type == html.ElementNode && n.Data == tag {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if found := findElement(c, tag); found != nil {
			return found
		}
	}
	return nil
}

var htmlNoise = map[string]struct{}{
	"script": {}, "style": {}, "noscript": {}, "svg": {}, "aside": {},
	"nav": {}, "head": {}, "link": {}, "meta": {}, "title": {},
}

// htmlText 只取可见文字，跳过噪声节点。
func htmlText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(cur *html.Node) {
		if _, skip := htmlNoise[cur.Data]; skip && cur.Type == html.ElementNode {
			return
		}
		if cur.Type == html.TextNode {
			b.WriteString(cur.Data)
			return
		}
		if cur.Type == html.ElementNode && cur.Data == "br" {
			b.WriteString(" ")
		}
		for c := cur.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return strings.Join(strings.Fields(b.String()), " ")
}

// htmlTextPreserve 保留代码块里的换行和缩进。
func htmlTextPreserve(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(cur *html.Node) {
		if cur.Type == html.ElementNode {
			if _, skip := htmlNoise[cur.Data]; skip {
				return
			}
			if cur.Data == "br" {
				b.WriteString("\n")
			}
		}
		if cur.Type == html.TextNode {
			b.WriteString(cur.Data)
		}
		for c := cur.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

func writeHTMLNode(n *html.Node, b *strings.Builder) {
	if n.Type == html.TextNode {
		b.WriteString(n.Data)
		return
	}
	if n.Type != html.ElementNode && n.Type != html.DocumentNode {
		return
	}
	if _, skip := htmlNoise[n.Data]; skip {
		return
	}

	switch n.Data {
	case "h1", "h2", "h3", "h4":
		level := int(n.Data[1] - '0')
		b.WriteString("\n\n" + strings.Repeat("#", level) + " " + htmlText(n) + "\n\n")
	case "p", "blockquote":
		b.WriteString("\n\n" + htmlText(n) + "\n\n")
	case "li":
		b.WriteString("- " + htmlText(n) + "\n")
	case "br":
		b.WriteString("\n")
	case "pre":
		b.WriteString("\n\n```\n")
		b.WriteString(strings.TrimSpace(htmlTextPreserve(n)))
		b.WriteString("\n```\n\n")
	case "table":
		b.WriteString("\n")
		for tr := n.FirstChild; tr != nil; tr = tr.NextSibling {
			writeHTMLNode(tr, b)
		}
	case "tr":
		cells := make([]string, 0, 4)
		for td := n.FirstChild; td != nil; td = td.NextSibling {
			if td.Type == html.ElementNode && (td.Data == "td" || td.Data == "th") {
				cells = append(cells, htmlText(td))
			}
		}
		if len(cells) > 0 {
			b.WriteString(strings.Join(cells, " | ") + "\n")
		}
	case "section", "article", "main", "body", "ul", "ol", "figure", "div":
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			writeHTMLNode(c, b)
		}
		b.WriteString("\n")
	default:
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			writeHTMLNode(c, b)
		}
	}
}

// htmlSourceLine 尽量把小节标题定位回 HTML 源文件行号。
// 转换会重排行，找不到时返回 0，界面就不显示行号。
func htmlSourceLine(raw, section string) int {
	section = strings.TrimSpace(section)
	if section == "" {
		return 0
	}
	// 小节标题是 h2 + " / " + h3 拼出来的，源码里两级标题被标签隔开，
	// 整串搜不到，所以逐级再试一次。
	candidates := strings.Split(section, " / ")
	for _, s := range append([]string{section}, candidates...) {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if i := strings.Index(raw, s); i >= 0 {
			return 1 + strings.Count(raw[:i], "\n")
		}
	}
	return 0
}
