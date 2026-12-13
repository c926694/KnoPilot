package retrieval

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"

	"golang.org/x/sync/errgroup"

	"github.com/chenpeng/knopilot/internal/model"
	"github.com/chenpeng/knopilot/internal/pkg/textutil"
)

type parentMatch struct {
	chunk model.DocumentChunk
	score float64
	rank  int
	edits []candidate
}

func (e *Engine) expand(ctx context.Context, tenantID, userID string, kbIDs []string, hits []candidate) ([]ContextBlock, error) {
	blocks := make([]ContextBlock, 0, len(hits))
	if len(hits) == 0 {
		return blocks, nil
	}
	parentIDs, docIDs := make([]string, 0, len(hits)), make([]string, 0, len(hits))
	byParent := make(map[string][]int)
	knownDocs := make(map[string]bool)
	for i, hit := range hits {
		if _, found := byParent[hit.ParentChunkID]; !found {
			parentIDs = append(parentIDs, hit.ParentChunkID)
		}
		byParent[hit.ParentChunkID] = append(byParent[hit.ParentChunkID], i)
		if !knownDocs[hit.DocID] {
			knownDocs[hit.DocID] = true
			docIDs = append(docIDs, hit.DocID)
		}
	}

	var parents []model.DocumentChunk
	var docs []model.Document
	var kbs []model.KnowledgeBase
	group, work := errgroup.WithContext(ctx)
	group.Go(func() error {
		var err error
		parents, err = e.chunks.Parents(work, tenantID, userID, kbIDs, parentIDs)
		return err
	})
	group.Go(func() error {
		var err error
		docs, err = e.documents.ListByIDs(work, tenantID, docIDs)
		return err
	})
	group.Go(func() error {
		var err error
		kbs, err = e.knowledge.ListVisibleByIDs(work, tenantID, userID, kbIDs)
		return err
	})
	if err := group.Wait(); err != nil {
		return nil, err
	}
	docMap := make(map[string]model.Document, len(docs))
	for _, doc := range docs {
		docMap[doc.ID] = doc
	}
	kbNames := make(map[string]string, len(kbs))
	for _, kb := range kbs {
		kbNames[kb.ID] = kb.Name
	}
	byDoc := make(map[string][]parentMatch)
	for _, parent := range parents {
		doc, found := docMap[parent.DocID]
		if !found || doc.KBID != parent.KBID {
			continue
		}
		if _, found := kbNames[parent.KBID]; !found {
			continue
		}
		ranks := byParent[parent.ID]
		match := parentMatch{chunk: parent, rank: len(hits)}
		for _, rank := range ranks {
			hit := hits[rank]
			if hit.DocID != parent.DocID || hit.KBID != parent.KBID {
				continue
			}
			if rank < match.rank {
				match.rank, match.score = rank, hit.final
			}
			if hit.Edited {
				match.edits = append(match.edits, hit)
			}
		}
		if match.rank < len(hits) {
			byDoc[parent.DocID] = append(byDoc[parent.DocID], match)
		}
	}

	var ranges []contextRange
	for _, matches := range byDoc {
		slices.SortFunc(matches, func(a, b parentMatch) int {
			if result := cmp.Compare(a.chunk.StartOffset, b.chunk.StartOffset); result != 0 {
				return result
			}
			return cmp.Compare(a.rank, b.rank)
		})
		current := contextRange{}
		for _, match := range matches {
			if current.id != "" && match.chunk.StartOffset > current.end+10 {
				ranges = append(ranges, current)
				current = contextRange{}
			}
			current.add(match)
		}
		ranges = append(ranges, current)
	}
	slices.SortFunc(ranges, func(a, b contextRange) int { return cmp.Compare(a.rank, b.rank) })
	for _, span := range ranges {
		content := strings.Join(span.parts, "")
		citation := model.Citation{
			Index: len(blocks) + 1, KBID: span.kbID, KBName: kbNames[span.kbID],
			DocID: span.docID, DocName: docMap[span.docID].Filename, ChunkID: span.id,
			PageNum: span.page, HeadingPath: span.heading, StartOffset: span.start, EndOffset: span.end,
			Snippet: textutil.TruncateRunes(content, 240), Score: span.score,
		}
		blocks = append(blocks, ContextBlock{Citation: citation, Content: content})
	}
	return blocks, nil
}

type contextRange struct {
	id, docID, kbID, heading string
	page, start, end, rank   int
	score                    float64
	parts                    []string
}

func (r *contextRange) add(match parentMatch) {
	parent := match.chunk
	overlap := 0
	if r.id == "" {
		r.id, r.docID, r.kbID, r.heading = parent.ID, parent.DocID, parent.KBID, parent.HeadingPath
		r.page, r.start, r.rank, r.score = parent.PageNum, parent.StartOffset, match.rank, match.score
	} else {
		if match.rank < r.rank {
			r.rank, r.score = match.rank, match.score
		}
		switch {
		case parent.StartOffset > r.end:
			r.parts = append(r.parts, "\n")
		case parent.EndOffset <= r.end:
			return
		default:
			overlap = r.end - parent.StartOffset
		}
	}
	r.parts = append(r.parts, match.content(overlap))
	r.end = parent.EndOffset
}

func (m parentMatch) content(skip int) string {
	var metadata struct {
		Edited bool `json:"content_edited"`
	}
	// 父分片编辑后使用其修订正文，原文偏移继续用于来源定位。
	_ = json.Unmarshal(m.chunk.Metadata, &metadata)
	original := []rune(m.chunk.Content)
	cursor := min(skip, len(original))
	edits := make([]candidate, 0, len(m.edits))
	for _, edit := range m.edits {
		if metadata.Edited && edit.EditedStart != nil && edit.EditedEnd != nil {
			edit.StartOffset, edit.EndOffset = *edit.EditedStart, *edit.EditedEnd
		} else {
			edit.StartOffset -= m.chunk.StartOffset
			edit.EndOffset -= m.chunk.StartOffset
		}
		if edit.StartOffset < cursor || edit.EndOffset > len(original) {
			continue
		}
		// 重叠修订采用检索命中顺序。
		if !slices.ContainsFunc(edits, func(accepted candidate) bool {
			return edit.StartOffset < accepted.EndOffset && accepted.StartOffset < edit.EndOffset
		}) {
			edits = append(edits, edit)
		}
	}

	slices.SortFunc(edits, func(a, b candidate) int { return cmp.Compare(a.StartOffset, b.StartOffset) })
	var text strings.Builder
	for _, edit := range edits {
		text.WriteString(string(original[cursor:edit.StartOffset]))
		text.WriteString(edit.Content)
		cursor = edit.EndOffset
	}
	text.WriteString(string(original[cursor:]))
	return text.String()
}
