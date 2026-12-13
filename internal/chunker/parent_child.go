package chunker

import (
	"errors"
	"strings"
	"unicode"

	"github.com/chenpeng/knopilot/internal/model"
	"github.com/chenpeng/knopilot/internal/parser"
	"github.com/chenpeng/knopilot/internal/pkg/textutil"
)

type Chunk struct {
	TempID       int
	ParentTempID int
	HeadingPath  string
	PageNum      int
	Content      string
	StartOffset  int
	EndOffset    int
	TokenCount   int
}

type Result struct {
	Parents  []Chunk
	Children []Chunk
	Summary  string
}

type ParentChildChunker struct{}

func (c ParentChildChunker) Split(doc parser.ParsedDocument, settings model.KnowledgeBaseSettings) (Result, error) {
	var result Result
	if settings.ChunkSize <= 0 || settings.ParentChunkSize < settings.ChunkSize ||
		settings.ChunkOverlap < 0 || settings.ChunkOverlap >= settings.ChunkSize {
		return result, errors.New("知识库分片大小或重叠长度无效")
	}
	result.Summary = textutil.TruncateRunes(doc.Text(), 240)
	for _, section := range doc.Sections {
		text := []rune(section.Content)
		for start := 0; start < len(text); {
			end := cut(text, start, len(text), settings.ParentChunkSize, 0)
			if strings.TrimSpace(string(text[start:end])) != "" {
				parent := newChunk(section, text, start, end)
				parent.TempID = len(result.Parents) + 1
				result.Parents = append(result.Parents, parent)
				for _, child := range c.Children(parent, settings) {
					child.TempID = len(result.Children) + 1
					result.Children = append(result.Children, child)
				}
			}
			start = end
		}
	}
	if len(result.Children) == 0 {
		return Result{}, errors.New("文档没有可索引分片")
	}
	return result, nil
}

func (ParentChildChunker) Children(parent Chunk, settings model.KnowledgeBaseSettings) []Chunk {
	section := parser.ParsedSection{HeadingPath: parent.HeadingPath, PageNum: parent.PageNum, StartOffset: parent.StartOffset}
	text := []rune(parent.Content)
	var children []Chunk
	for start := 0; start < len(text); {
		end := cut(text, start, len(text), settings.ChunkSize, settings.ChunkOverlap)
		if strings.TrimSpace(string(text[start:end])) != "" {
			child := newChunk(section, text, start, end)
			child.ParentTempID = parent.TempID
			children = append(children, child)
		}
		if end == len(text) {
			break
		}
		start = end - settings.ChunkOverlap
	}
	return children
}

func cut(text []rune, start, end, size, overlap int) int {
	if end-start <= size {
		return end
	}
	limit := start + size
	lower := start + max(size/2, overlap+1)
	for i := limit; i >= lower; i-- {
		if strings.ContainsRune("\n。！？；.!?;", text[i-1]) {
			return i
		}
	}
	for i := limit; i >= lower; i-- {
		if unicode.IsSpace(text[i-1]) {
			return i
		}
	}
	return limit
}

func newChunk(section parser.ParsedSection, text []rune, start, end int) Chunk {
	content := string(text[start:end])
	return Chunk{
		HeadingPath: section.HeadingPath, PageNum: section.PageNum, Content: content,
		StartOffset: section.StartOffset + start, EndOffset: section.StartOffset + end,
		TokenCount: textutil.EstimateTokens(content),
	}
}
