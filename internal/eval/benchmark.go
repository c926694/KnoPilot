package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"time"

	"github.com/chenpeng/knopilot/internal/model"
	"github.com/chenpeng/knopilot/internal/repository"
	"github.com/chenpeng/knopilot/internal/service"
	"github.com/chenpeng/knopilot/testdata"
)

type BenchmarkService struct {
	kb   *service.KnowledgeBaseService
	docs *service.DocumentService
	eval *Service
	repo *repository.DocumentRepository
}

func NewBenchmarkService(kb *service.KnowledgeBaseService, docs *service.DocumentService, evaluator *Service, repo *repository.DocumentRepository) *BenchmarkService {
	return &BenchmarkService{kb, docs, evaluator, repo}
}

type BenchmarkResult struct {
	KB        model.KnowledgeBase `json:"kb"`
	Documents []model.Document    `json:"documents"`
	Dataset   model.EvalDataset   `json:"dataset"`
}

type benchmarkSource struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Cases       []struct {
		model.EvalCase
		Names []string `json:"expected_doc_names"`
	} `json:"cases"`
}

func (s *BenchmarkService) Seed(ctx context.Context, tenantID, userID, kbID string) (BenchmarkResult, error) {
	data, err := testdata.FS.ReadFile("eval/enterprise_benchmark.json")
	if err != nil {
		return BenchmarkResult{}, err
	}
	var source benchmarkSource
	if err = json.Unmarshal(data, &source); err != nil {
		return BenchmarkResult{}, err
	}
	kb, err := s.targetKB(ctx, tenantID, userID, kbID)
	if err != nil {
		return BenchmarkResult{}, err
	}
	docs, ids, err := s.ingest(ctx, kb, userID)
	if err != nil {
		return BenchmarkResult{}, err
	}
	dataset := model.EvalDataset{KBID: kb.ID, Name: source.Name, Description: source.Description}
	for _, item := range source.Cases {
		for _, name := range item.Names {
			id, ok := ids[name]
			if !ok {
				return BenchmarkResult{}, fmt.Errorf("评测用例 %s 缺少文档 %s", item.ID, name)
			}
			item.ExpectedDocIDs = append(item.ExpectedDocIDs, id)
		}
		dataset.Cases = append(dataset.Cases, item.EvalCase)
	}
	dataset, err = s.eval.CreateDataset(ctx, tenantID, userID, dataset)
	if err != nil {
		return BenchmarkResult{}, err
	}
	return BenchmarkResult{kb, docs, dataset}, nil
}

// targetKB 检查指定知识库的访问权限，或者创建独立的基准知识库。
func (s *BenchmarkService) targetKB(ctx context.Context, tenantID, userID, kbID string) (model.KnowledgeBase, error) {
	if kbID != "" {
		return s.kb.Get(ctx, tenantID, userID, kbID)
	}
	settings := model.DefaultKnowledgeBaseSettings()
	settings.Name = "星云科技企业知识库（基准集）"
	return s.kb.Create(ctx, tenantID, userID, settings)
}

// ingest 使用语料文件名建立映射，同一内容已经入库时沿用原文档 ID。
func (s *BenchmarkService) ingest(ctx context.Context, kb model.KnowledgeBase, userID string) ([]model.Document, map[string]string, error) {
	files, err := fs.Glob(testdata.FS, "enterprise/*.md")
	if err != nil {
		return nil, nil, err
	}
	ids := make(map[string]string, len(files))
	docs := make([]model.Document, 0, len(files))
	for _, file := range files {
		data, err := testdata.FS.ReadFile(file)
		if err != nil {
			return nil, nil, err
		}
		name := path.Base(file)
		result, err := s.docs.Upload(ctx, kb.TenantID, userID, kb.ID, service.UploadDocument{Filename: name, MIMEType: "text/markdown", Content: data})
		if err != nil {
			return nil, nil, err
		}
		ids[name] = result.ID
		docs = append(docs, result.Document)
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for i, doc := range docs {
		for doc.Status != "ready" {
			if doc.Status == "failed" {
				return nil, nil, fmt.Errorf("文档 %s 入库失败：%s", doc.Filename, doc.ErrorMessage)
			}
			select {
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			case <-ticker.C:
			}
			doc, err = s.repo.Get(ctx, kb.TenantID, doc.ID)
			if err != nil {
				return nil, nil, err
			}
		}
		docs[i] = doc
	}
	return docs, ids, nil
}
