package agent

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/uvwt/CycleDock/internal/modelclient"
	"github.com/uvwt/CycleDock/internal/sqldb"
	"github.com/uvwt/CycleDock/internal/store"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/session"
	"google.golang.org/adk/v2/session/compaction"
	"google.golang.org/genai"
)

type budgetTestSummarizer func(context.Context, []*session.Event) (compaction.SummarizeResult, error)

func (f budgetTestSummarizer) SummarizeEvents(ctx context.Context, events []*session.Event) (compaction.SummarizeResult, error) {
	return f(ctx, events)
}

func TestCompactionTimeBudgetSharedAcrossChunksAndTriggers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		calls := 0
		inner := budgetTestSummarizer(func(ctx context.Context, _ []*session.Event) (compaction.SummarizeResult, error) {
			calls++
			select {
			case <-ctx.Done():
				return compaction.SummarizeResult{}, ctx.Err()
			case <-time.After(4 * time.Second):
				return compaction.SummarizeResult{Content: genai.NewContentFromText("partial summary", genai.RoleModel)}, nil
			}
		})
		s, err := NewChunkedSummarizer(ChunkedSummarizerConfig{Summarizer: inner, Budget: newCompactionBudget(10 * time.Second), MaxChunkEvents: 2, EnableEmergencyFallback: true})
		if err != nil {
			t.Fatal(err)
		}
		events := []*session.Event{}
		for _, text := range []string{"first original fact", "second original fact", "last original fact"} {
			events = append(events, &session.Event{Author: "user", Timestamp: time.Now(), LLMResponse: model.LLMResponse{Content: genai.NewContentFromText(text, genai.RoleUser)}})
		}
		start := time.Now()
		if _, err := s.SummarizeEvents(ctx, events[:1]); err != nil {
			t.Fatal(err)
		}
		res, err := s.SummarizeEvents(ctx, events)
		if err != nil || time.Since(start) != 10*time.Second || calls != 3 {
			t.Fatalf("elapsed=%s calls=%d err=%v", time.Since(start), calls, err)
		}
		text := textFromADKContent(res.Content)
		if !strings.Contains(text, "first original fact") || !strings.Contains(text, "last original fact") || strings.Contains(text, "partial summary") {
			t.Fatalf("unexpected fallback: %q", text)
		}
		res, err = s.SummarizeEvents(ctx, events)
		if err != nil || calls != 3 || time.Since(start) != 10*time.Second || textFromADKContent(res.Content) != text {
			t.Fatalf("expired repeat: calls=%d err=%v", calls, err)
		}
	})
}

func TestCompactionTimeBudgetPreservesParentCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		time.AfterFunc(time.Second, cancel)
		inner := budgetTestSummarizer(func(ctx context.Context, _ []*session.Event) (compaction.SummarizeResult, error) {
			<-ctx.Done()
			return compaction.SummarizeResult{}, errors.New("upstream wrapped cancellation")
		})
		budget := newCompactionBudget(10 * time.Second)
		s, err := NewChunkedSummarizer(ChunkedSummarizerConfig{Summarizer: inner, Budget: budget, EnableEmergencyFallback: true})
		if err != nil {
			t.Fatal(err)
		}
		res, err := s.SummarizeEvents(ctx, []*session.Event{{}})
		if !errors.Is(err, context.Canceled) || res.Content != nil || budget.lastFailure() != nil {
			t.Fatalf("res=%+v err=%v", res, err)
		}
	})
}

func TestCompactionFailureBlocksOversizedRequestWithRecoveryMessage(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		writeModelResponse(t, w, "short reply", nil)
	}))
	defer srv.Close()
	routes := []store.ModelRoute{{ID: uuid.New(), Enabled: true, ProviderBaseUrl: srv.URL, Model: "capped-10k-model", ContextWindowTokens: sqldb.Int4{Int32: 16000, Valid: true}, MaxInputTokens: sqldb.Int4{Int32: 10000, Valid: true}, MaxOutputTokens: sqldb.Int4{Int32: 4000, Valid: true}, LimitsSource: modelclient.LimitsSourceUser}}
	for _, cause := range []error{ErrCompactionBudgetExhausted, ErrCompactionUnavailable} {
		t.Run(cause.Error(), func(t *testing.T) {
			llm, err := newADKRouteModel(modelclient.New(), nil, nil, uuid.New(), routes)
			if err != nil {
				t.Fatal(err)
			}
			// 这里故意让摘要不可用，模拟 ADK 随后继续构造主模型请求。
			llm.compactionTimeBudget = newCompactionBudget(0)
			if cause == ErrCompactionUnavailable {
				llm.compactionTimeBudget = newCompactionBudget(time.Minute)
			}
			inner := budgetTestSummarizer(func(context.Context, []*session.Event) (compaction.SummarizeResult, error) {
				return compaction.SummarizeResult{}, errors.New("both summary routes failed")
			})
			s, err := NewChunkedSummarizer(ChunkedSummarizerConfig{Summarizer: inner, Budget: llm.compactionTimeBudget, EnableEmergencyFallback: true})
			if err != nil {
				t.Fatal(err)
			}
			if res, err := s.SummarizeEvents(t.Context(), []*session.Event{{}}); err == nil || res.Content != nil {
				t.Fatalf("unexpected result: %+v %v", res, err)
			}
			before := calls.Load()
			req := &model.LLMRequest{Contents: []*genai.Content{genai.NewContentFromText(strings.Repeat("oversized history ", 10000), genai.RoleUser)}}
			var got error
			for _, err := range llm.GenerateContent(t.Context(), req, false) {
				got = err
			}
			if !errors.Is(got, cause) || calls.Load() != before || !strings.Contains(publicRunError(got), "earlier summaries") {
				t.Fatalf("provider calls=%d err=%v message=%q", calls.Load()-before, got, publicRunError(got))
			}
			req.Contents = []*genai.Content{genai.NewContentFromText("short request", genai.RoleUser)}
			for _, err := range llm.GenerateContent(t.Context(), req, false) {
				if err != nil {
					t.Fatal(err)
				}
			}
			if calls.Load() != before+1 {
				t.Fatalf("short request did not reach provider: %d", calls.Load()-before)
			}
		})
	}
}

func TestCompactionTimeBudgetCancelsSlowBackup(t *testing.T) {
	var primaryCalls, backupCalls atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		primaryCalls.Add(1)
		http.Error(w, "upstream timeout", http.StatusGatewayTimeout)
	}))
	defer primary.Close()
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		backupCalls.Add(1)
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
			http.Error(w, "backup timed out", http.StatusGatewayTimeout)
		}
	}))
	defer backup.Close()
	routes := make([]store.ModelRoute, 0, 2)
	for _, srv := range []*httptest.Server{primary, backup} {
		routes = append(routes, store.ModelRoute{ID: uuid.New(), Enabled: true, ProviderBaseUrl: srv.URL, Model: "gpt-5.4"})
	}
	llm, err := newADKRouteModel(modelclient.New(), nil, nil, uuid.New(), routes)
	if err != nil {
		t.Fatal(err)
	}
	llm.withCompactionProfile(4 * time.Second)
	budget := newCompactionBudget(500 * time.Millisecond)
	s, err := newADKCompactionSummarizer(llm, budget)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	res, err := s.SummarizeEvents(t.Context(), []*session.Event{{Author: "user", LLMResponse: model.LLMResponse{Content: genai.NewContentFromText("keep this fact", genai.RoleUser)}}})
	if err != nil || primaryCalls.Load() != 1 || backupCalls.Load() != 1 || !strings.Contains(textFromADKContent(res.Content), "keep this fact") || time.Since(start) >= 2*time.Second {
		t.Fatalf("elapsed=%s primary=%d backup=%d res=%+v err=%v", time.Since(start), primaryCalls.Load(), backupCalls.Load(), res, err)
	}
}
