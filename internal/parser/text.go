package parser

import (
	"bytes"
	"context"
	"regexp"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	mdtext "github.com/yuin/goldmark/text"
	"golang.org/x/net/html"

	"github.com/chenpeng/knopilot/internal/pkg/textutil"
)

func parseMarkdown(ctx context.Context, filename string, content []byte) (ParsedDocument, error) {
	content = []byte(textutil.Normalize(string(content)))
	markdown := goldmark.New()
	tree := markdown.Parser().Parse(mdtext.NewReader(content))
	var b sectionBuilder
	for node := tree.FirstChild(); node != nil; node = node.NextSibling() {
		if err := ctx.Err(); err != nil {
			return ParsedDocument{}, err
		}
		var rendered bytes.Buffer
		if err := markdown.Renderer().Render(&rendered, content, node); err != nil {
			return ParsedDocument{}, err
		}
		fragment, err := goquery.NewDocumentFromReader(&rendered)
		if err != nil {
			return ParsedDocument{}, err
		}
		body := fragment.Find("body").Nodes[0]
		if heading, ok := node.(*ast.Heading); ok {
			b.heading(heading.Level, strings.TrimSpace(fragment.Find("body").Text()), 1)
		} else {
			b.paragraph(htmlText(body))
		}
	}
	b.flush(1)
	return b.finish(filename, 1)
}

func parseHTML(ctx context.Context, filename string, content []byte) (ParsedDocument, error) {
	dom, err := goquery.NewDocumentFromReader(bytes.NewReader(content))
	if err != nil {
		return ParsedDocument{}, err
	}
	dom.Find("script, style, nav, noscript, template").Remove()
	var b sectionBuilder
	b.doc.Title = strings.TrimSpace(dom.Find("title").First().Text())
	var body strings.Builder
	flush := func() {
		b.paragraph(body.String())
		body.Reset()
	}
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node.Type == html.TextNode {
			body.WriteString(node.Data)
		}
		if node.Type == html.ElementNode && len(node.Data) == 2 && node.Data[0] == 'h' && node.Data[1] >= '1' && node.Data[1] <= '6' {
			flush()
			b.heading(int(node.Data[1]-'0'), strings.TrimSpace(htmlText(node)), 1)
			return
		}
		if htmlBlock(node.Data) {
			body.WriteByte('\n')
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
		if htmlBlock(node.Data) {
			body.WriteByte('\n')
		}
	}
	walk(dom.Find("body").Nodes[0])
	if err := ctx.Err(); err != nil {
		return ParsedDocument{}, err
	}
	flush()
	b.flush(1)
	return b.finish(filename, 1)
}

func htmlText(node *html.Node) string {
	var text strings.Builder
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node.Type == html.TextNode {
			text.WriteString(node.Data)
		}
		if htmlBlock(node.Data) {
			text.WriteByte('\n')
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
		if htmlBlock(node.Data) {
			text.WriteByte('\n')
		}
	}
	walk(node)
	return text.String()
}

func htmlBlock(tag string) bool {
	switch tag {
	case "p", "br", "div", "article", "section", "blockquote", "pre", "li", "tr", "td", "th", "hr":
		return true
	}
	return false
}

var txtHeading = regexp.MustCompile(`(?i)^(#{1,6})[ \t]+(.+)$|^(第[一二三四五六七八九十百0-9]+[章节篇部].*|chapter[ \t]+[0-9ivxlcdm]+(?:[ .:：-].*)?|section[ \t]+[0-9]+(?:\.[0-9]+)*(?:[ .:：-].*)?)$`)

func parseTXT(ctx context.Context, filename string, content []byte) (ParsedDocument, error) {
	var b sectionBuilder
	pages := strings.Split(string(content), "\f")
	for i, page := range pages {
		if err := ctx.Err(); err != nil {
			return ParsedDocument{}, err
		}
		var paragraph []string
		flush := func() {
			b.paragraph(strings.Join(paragraph, "\n"))
			paragraph = nil
		}
		for _, line := range strings.Split(textutil.Normalize(page), "\n") {
			line = strings.TrimSpace(line)
			switch {
			case line == "":
				flush()
			default:
				heading := txtHeading.FindStringSubmatch(line)
				if heading == nil {
					paragraph = append(paragraph, line)
					continue
				}
				flush()
				level, title := len(heading[1]), heading[2]
				if level == 0 {
					level, title = 1, heading[3]
					if strings.HasPrefix(strings.ToLower(title), "section") {
						level = 2
					}
				}
				b.heading(level, title, i+1)
			}
		}
		flush()
		b.flush(i + 1)
	}
	return b.finish(filename, len(pages))
}

func officeHeadingLevel(style string) int {
	level, _ := strconv.Atoi(strings.TrimPrefix(strings.ToLower(style), "heading"))
	if level < 1 || level > 6 {
		return 0
	}
	return level
}
