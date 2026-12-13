package parser

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"github.com/ledongthuc/pdf"

	"github.com/chenpeng/knopilot/internal/llm"
)

var ErrVLMRequired = errors.New("需要配置外部 PDF/VLM 解析服务")

type ExternalPDFParser struct {
	Provider llm.VLMParserProvider
}

func (p ExternalPDFParser) Parse(ctx context.Context, filename string, content []byte) (ParsedDocument, error) {
	var b sectionBuilder
	if p.Provider != nil {
		result, err := p.Provider.Parse(ctx, filename, content)
		if err != nil {
			return ParsedDocument{}, err
		}
		b.doc.Title = result.Title
		for _, section := range result.Sections {
			b.add(section.HeadingPath, max(1, section.PageNum), section.Content)
		}
		return b.finish(filename, result.PageCount)
	}
	if extension(filename) != ".pdf" {
		return ParsedDocument{}, ErrVLMRequired
	}

	reader, err := pdf.NewReader(bytes.NewReader(content), int64(len(content)))
	if err != nil {
		return ParsedDocument{}, fmt.Errorf("读取 PDF: %w", err)
	}
	pages := reader.NumPage()
	for page := 1; page <= pages; page++ {
		if err := ctx.Err(); err != nil {
			return ParsedDocument{}, err
		}
		text, err := reader.Page(page).GetPlainText(nil)
		if err != nil {
			return ParsedDocument{}, fmt.Errorf("%w（第 %d 页文本提取失败）", ErrVLMRequired, page)
		}
		b.add("", page, text)
	}
	if len(b.doc.Sections) == 0 {
		return ParsedDocument{}, ErrVLMRequired
	}
	return b.finish(filename, pages)
}
