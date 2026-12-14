package wiki

import (
	"regexp"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

var slugPattern = regexp.MustCompile(`^[\p{L}\p{N}_-]+(/[\p{L}\p{N}_-]+)*$`)
var wikiLink = regexp.MustCompile(`^\[\[([^\[\]|\r\n]+)(?:\|[^\[\]\r\n]+)?\]\]`)

func NormalizeSlug(raw string) string {
	slug := strings.ToLower(strings.TrimSpace(raw))
	if !slugPattern.MatchString(slug) {
		return ""
	}
	return slug
}

func NormalizeFolderPath(raw string) string {
	parts := strings.Split(strings.TrimSpace(raw), "/")
	if len(parts) > 3 {
		return ""
	}
	for i, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" || part == "." || strings.Contains(part, "..") || strings.ContainsAny(part, "\\\r\n\x00") {
			return ""
		}
		parts[i] = part
	}
	return strings.Join(parts, "/")
}

// 在 Markdown 普通链接之前识别 Wiki 语法，代码示例由 Markdown 解析器处理。
type linkCollector struct {
	seen  map[string]bool
	links []string
}

func (*linkCollector) Trigger() []byte { return []byte{'['} }
func (c *linkCollector) Parse(_ ast.Node, block text.Reader, _ parser.Context) ast.Node {
	line, seg := block.PeekLine()
	match := wikiLink.FindSubmatch(line)
	if match == nil {
		return nil
	}
	slug := NormalizeSlug(string(match[1]))
	if slug != "" && !c.seen[slug] {
		c.links = append(c.links, slug)
		c.seen[slug] = true
	}
	block.Advance(len(match[0]))
	return ast.NewTextSegment(seg.WithStop(seg.Start + len(match[0])))
}
func ExtractWikiLinks(content string) []string {
	collector := &linkCollector{seen: map[string]bool{}, links: []string{}}
	md := goldmark.DefaultParser()
	md.AddOptions(parser.WithInlineParsers(util.Prioritized(collector, 150)))
	md.Parse(text.NewReader([]byte(content)))
	return collector.links
}
