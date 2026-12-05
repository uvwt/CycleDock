package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/adk/v2/session"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/modelclient"
)

// TestCardDescriptionPromptForAllCardKinds 用假模型服务抓四类卡的真实出站请求，钉住三件事：
// 系统消息（稳定前缀）里永远没有描述、只改描述不会改变系统前缀、下一轮用户消息读到最新描述。
//
// 描述在这里直接改库：本用例验证的是描述进入提示词的方式，描述的写入权限与混合字段整单拒绝
// 已由 store 层 agent_card_updates 用例覆盖，不在这里重复。
func TestCardDescriptionPromptForAllCardKinds(t *testing.T) {
	dataStore, pool := newAgentIntegrationStore(t)
	ctx := context.Background()

	var mu sync.Mutex
	var requests []modelRequest
	modelHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body modelRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode model request: %v", err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		mu.Lock()
		requests = append(requests, body)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		writeModelResponse(t, w, "收到，按计划继续。", nil)
	}))
	defer modelHTTP.Close()
	requestCount := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(requests)
	}
	requestAt := func(index int) modelRequest {
		mu.Lock()
		defer mu.Unlock()
		return requests[index]
	}

	workspace, err := dataStore.CreateWorkspace(ctx, "Description prompt")
	if err != nil {
		t.Fatal(err)
	}
	human, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindHuman, "Human")
	if err != nil {
		t.Fatal(err)
	}
	project, err := dataStore.CreateProject(ctx, workspace.ID, "Project", "")
	if err != nil {
		t.Fatal(err)
	}
	settings, err := dataStore.SaveAgentSettings(ctx, workspace.ID, testRunnerSettings(modelHTTP.URL, "fake-model"))
	if err != nil {
		t.Fatal(err)
	}

	mainChat, _, err := dataStore.EnsureMainDiscussion(ctx, workspace.ID, project.ID, human.ID)
	if err != nil {
		t.Fatal(err)
	}
	discussion, err := dataStore.CreateDiscussion(ctx, workspace.ID, project.ID, human.ID)
	if err != nil {
		t.Fatal(err)
	}
	todoCard, err := dataStore.CreateTodoCard(ctx, workspace.ID, project.ID, human.ID, "待办任务", "", uuid.NullUUID{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	ongoingCard, err := dataStore.CreateOngoingCard(ctx, workspace.ID, project.ID, human.ID, "定时任务", "", uuid.NullUUID{})
	if err != nil {
		t.Fatal(err)
	}

	dispatcher := NewDispatcher(dataStore, modelclient.New(), nil, DispatcherConfig{
		MaxConcurrent: 1, LeaseDuration: time.Minute,
		SessionService: session.InMemoryService(),
	})

	// runTurn 先写入这轮的描述，再真实跑一轮 Attempt，返回该轮的出站请求。
	runTurn := func(t *testing.T, cardID uuid.UUID, description string) modelRequest {
		t.Helper()
		if _, err := pool.Exec(ctx,
			`UPDATE cards SET description = $1 WHERE workspace_id = $2 AND id = $3`,
			description, workspace.ID, cardID,
		); err != nil {
			t.Fatalf("update description: %v", err)
		}
		index := requestCount()
		if _, err := dataStore.CreateHumanTurn(
			ctx, workspace.ID, cardID, human.ID,
			"继续推进", uuid.NewString(), domain.DispatchModeEnqueue,
		); err != nil {
			t.Fatalf("enqueue turn: %v", err)
		}
		claim, err := dataStore.ClaimNextTurnAttempt(
			ctx, workspace.ID, settings.SourceID, time.Now().UTC(), time.Minute,
		)
		if err != nil {
			t.Fatalf("claim turn: %v", err)
		}
		dispatcher.runAttempt(ctx, *claim)
		if got := requestCount(); got != index+1 {
			t.Fatalf("一轮执行应只发一次模型请求，实际新增 %d 次", got-index)
		}
		return requestAt(index)
	}

	const firstNote = "描述探针甲：先核对现状再动手"
	const secondNote = "描述探针乙：按已确认的方案实施"
	for _, test := range []struct {
		name   string
		cardID uuid.UUID
	}{
		{name: "main discussion", cardID: mainChat.ID},
		{name: "discussion", cardID: discussion.ID},
		{name: "todo", cardID: todoCard.ID},
		{name: "ongoing", cardID: ongoingCard.ID},
	} {
		t.Run(test.name, func(t *testing.T) {
			first := runTurn(t, test.cardID, firstNote)
			firstSystem, firstTurn := systemAndCurrentTurn(t, first)
			if strings.Contains(firstSystem, "描述探针") || strings.Contains(firstSystem, "- Card 描述：") {
				t.Fatalf("系统消息里不应出现描述: %s", firstSystem)
			}
			if !strings.Contains(firstTurn, "<card_description>") || !strings.Contains(firstTurn, firstNote) {
				t.Fatalf("本轮用户消息应带描述数据块: %s", firstTurn)
			}

			second := runTurn(t, test.cardID, secondNote)
			secondSystem, secondTurn := systemAndCurrentTurn(t, second)
			if secondSystem != firstSystem {
				t.Fatalf("只改描述不应改变系统消息:\nbefore: %s\nafter:  %s", firstSystem, secondSystem)
			}
			if !strings.Contains(secondTurn, secondNote) || strings.Contains(secondTurn, firstNote) {
				t.Fatalf("下一轮应读到最新描述: %s", secondTurn)
			}

			// 旧描述按轮次留在会话历史里：这是第一步的已知成本，先量化出来，不在这里优化。
			snapshots := 0
			for _, message := range second.Messages[1:] {
				if strings.Contains(message.PlainText(), "<card_description>") {
					snapshots++
				}
			}
			t.Logf("%s 卡第二轮出站请求里共 %d 份描述快照（系统消息 1 条，其余历史消息 %d 条）",
				test.name, snapshots, len(second.Messages)-1)
		})
	}
}

// systemAndCurrentTurn 取出站请求里的系统消息与本轮用户消息。
// 系统消息是稳定前缀，最后一条 user 消息是这一轮真正追加的输入。
func systemAndCurrentTurn(t *testing.T, request modelRequest) (string, string) {
	t.Helper()
	if len(request.Messages) == 0 || request.Messages[0].Role != "system" {
		t.Fatalf("出站请求缺少系统消息: %+v", request.Messages)
	}
	last := request.Messages[len(request.Messages)-1]
	if last.Role != "user" {
		t.Fatalf("出站请求最后一条应为本轮用户消息: %+v", last)
	}
	return request.Messages[0].Content, last.PlainText()
}
