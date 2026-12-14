package trace

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"github.com/chenpeng/knopilot/internal/llm"
	"github.com/chenpeng/knopilot/internal/model"
	"github.com/chenpeng/knopilot/internal/repository"
)

type Detail struct {
	Trace model.AgentTrace       `json:"trace"`
	Spans []model.AgentTraceSpan `json:"spans"`
}

type Service struct{ repo *repository.TraceRepository }

func NewService(repo *repository.TraceRepository) *Service { return &Service{repo: repo} }

func (s *Service) List(ctx context.Context, tenantID, userID, sessionID string) ([]model.AgentTrace, error) {
	return s.repo.List(ctx, tenantID, userID, sessionID)
}

func (s *Service) Get(ctx context.Context, tenantID, userID, id string) (Detail, error) {
	main, err := s.repo.Get(ctx, tenantID, userID, id)
	if err != nil {
		return Detail{}, err
	}
	spans, err := s.repo.Spans(ctx, tenantID, id)
	return Detail{Trace: main, Spans: spans}, err
}

type Recorder struct {
	TenantID, SessionID, TraceID string
	Spans                        []model.AgentTraceSpan
}

func (r *Recorder) Add(iteration int, kind, name, status string, start time.Time, input, output any, usage llm.Usage, spanErr error) {
	in, err := json.Marshal(input)
	if err != nil {
		panic(err)
	}
	out, err := json.Marshal(output)
	if err != nil {
		panic(err)
	}
	var errMessage string
	if spanErr != nil {
		errMessage = spanErr.Error()
	}
	r.Spans = append(r.Spans, model.AgentTraceSpan{
		ID: uuid.NewString(), TenantID: r.TenantID, SessionID: r.SessionID, TraceID: r.TraceID,
		Seq: len(r.Spans) + 1, Iteration: iteration, SpanType: kind, Name: name, InputData: in, OutputData: out,
		DurationMS: time.Since(start).Milliseconds(), PromptTokens: usage.PromptTokens, CompletionTokens: usage.CompletionTokens,
		Status: status, CreatedAt: start, ErrorMessage: errMessage,
	})
}
