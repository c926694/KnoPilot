package parser

import (
	"context"
	"fmt"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/chenpeng/knopilot/internal/llm"
	"github.com/chenpeng/knopilot/internal/pkg/textutil"
)

type ParsedSection struct {
	HeadingPath string
	PageNum     int
	Content     string
	StartOffset int
	EndOffset   int
}

type ParsedDocument struct {
	Title     string
	PageCount int
	Sections  []ParsedSection
}

func (d ParsedDocument) Text() string {
	sections := make([]string, len(d.Sections))
	for i, section := range d.Sections {
		sections[i] = section.Content
	}
	return strings.Join(sections, "\n")
}

type DocumentParser interface {
	Parse(ctx context.Context, filename string, content []byte) (ParsedDocument, error)
}

type parseFunc func(context.Context, string, []byte) (ParsedDocument, error)

func (f parseFunc) Parse(ctx context.Context, filename string, content []byte) (ParsedDocument, error) {
	return f(ctx, filename, content)
}

type Registry struct {
	parsers map[string]DocumentParser
}

func NewRegistry() *Registry {
	return &Registry{parsers: map[string]DocumentParser{
		".md": parseFunc(parseMarkdown), ".markdown": parseFunc(parseMarkdown),
		".html": parseFunc(parseHTML), ".htm": parseFunc(parseHTML),
		".txt": parseFunc(parseTXT), ".csv": parseFunc(parseCSV),
		".xlsx": parseFunc(parseExcel), ".xlsm": parseFunc(parseExcel), ".docx": parseFunc(parseDOCX),
		".pdf": ExternalPDFParser{}, ".png": ExternalPDFParser{}, ".jpg": ExternalPDFParser{},
		".jpeg": ExternalPDFParser{}, ".tif": ExternalPDFParser{}, ".tiff": ExternalPDFParser{},
	}}
}

func (r *Registry) Supports(filename string) bool {
	_, ok := r.parsers[extension(filename)]
	return ok
}

func (r *Registry) Parse(ctx context.Context, filename string, content []byte, vlm llm.VLMParserProvider) (ParsedDocument, error) {
	parser, ok := r.parsers[extension(filename)]
	if !ok {
		return ParsedDocument{}, fmt.Errorf("暂不支持文档格式 %s", extension(filename))
	}
	if pdfParser, ok := parser.(ExternalPDFParser); ok {
		pdfParser.Provider = vlm
		parser = pdfParser
	}
	return parser.Parse(ctx, filename, content)
}

func extension(filename string) string {
	return strings.ToLower(path.Ext(filename))
}

type sectionBuilder struct {
	doc        ParsedDocument
	headings   [6]string
	paragraphs []string
	offset     int
}

func (b *sectionBuilder) heading(level int, title string, page int) {
	b.flush(page)
	clear(b.headings[level-1:])
	b.headings[level-1] = title
	if b.doc.Title == "" {
		b.doc.Title = title
	}
}

func (b *sectionBuilder) paragraph(content string) {
	if content = textutil.Normalize(content); content != "" {
		b.paragraphs = append(b.paragraphs, content)
	}
}

func (b *sectionBuilder) flush(page int) {
	var headings []string
	for _, heading := range b.headings {
		if heading != "" {
			headings = append(headings, heading)
		}
	}
	b.add(strings.Join(headings, " > "), page, strings.Join(b.paragraphs, "\n\n"))
	b.paragraphs = nil
}

func (b *sectionBuilder) add(heading string, page int, content string) {
	content = textutil.Normalize(strings.ReplaceAll(content, "\x00", "�"))
	if content == "" {
		return
	}
	if len(b.doc.Sections) > 0 {
		b.offset++
	}
	end := b.offset + utf8.RuneCountInString(content)
	b.doc.Sections = append(b.doc.Sections, ParsedSection{
		HeadingPath: heading, PageNum: page, Content: content, StartOffset: b.offset, EndOffset: end,
	})
	b.offset = end
	b.doc.PageCount = max(b.doc.PageCount, page)
}

func (b *sectionBuilder) finish(filename string, pages int) (ParsedDocument, error) {
	if len(b.doc.Sections) == 0 {
		return ParsedDocument{}, fmt.Errorf("文档没有可用正文")
	}
	if b.doc.Title == "" {
		b.doc.Title = strings.TrimSuffix(path.Base(filename), path.Ext(filename))
	}
	b.doc.PageCount = max(b.doc.PageCount, pages)
	return b.doc, nil
}
