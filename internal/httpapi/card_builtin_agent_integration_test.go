package httpapi

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
)

func TestCardBuiltInAgentSwitch_HTTPAPI_SSE_AndRetryGuard(t *testing.T) {
	handler, pool, dataStore := newHTTPIntegration(t)
	login := doJSON(t, handler, http.MethodPost, "/api/v1/auth/login", map[string]any{"password": httpIntegrationPassword}, nil, nil)
	if login.Code != http.StatusOK {
		t.Fatal(login.Body.String())
	}
	cookie := login.Result().Cookies()[0]
	var person identityResponse
	decodeRecorder(t, login, &person)
	workspaceID := uuid.MustParse(person.Workspace.ID)
	sourceID := uuid.MustParse(person.Source.ID)

	ctx := context.Background()
	project, err := dataStore.CreateProject(ctx, workspaceID, "Card Switch API Project", "")
	if err != nil {
		t.Fatal(err)
	}
	mainDiscussion, _, err := dataStore.EnsureMainDiscussion(ctx, workspaceID, project.ID, sourceID)
	if err != nil {
		t.Fatal(err)
	}

	// 1. 创建讨论与待办：缺省 builtin_agent_enabled=true，显式传 false 时落库为 false。
	discDefaultRec := doJSON(t, handler, http.MethodPost, "/api/v1/projects/"+project.ID.String()+"/discussions", map[string]any{}, cookie, nil)
	if discDefaultRec.Code != http.StatusCreated {
		t.Fatalf("create default discussion: %d %s", discDefaultRec.Code, discDefaultRec.Body.String())
	}
	var discDefault cardResponse
	decodeRecorder(t, discDefaultRec, &discDefault)
	if !discDefault.BuiltinAgentEnabled {
		t.Fatalf("default discussion builtin_agent_enabled=false, want true")
	}

	discOffRec := doJSON(t, handler, http.MethodPost, "/api/v1/projects/"+project.ID.String()+"/discussions", map[string]any{
		"builtin_agent_enabled": false,
	}, cookie, nil)
	if discOffRec.Code != http.StatusCreated {
		t.Fatalf("create off discussion: %d %s", discOffRec.Code, discOffRec.Body.String())
	}
	var discOff cardResponse
	decodeRecorder(t, discOffRec, &discOff)
	if discOff.BuiltinAgentEnabled {
		t.Fatalf("explicit false discussion builtin_agent_enabled=true, want false")
	}

	todoOffRec := doJSON(t, handler, http.MethodPost, "/api/v1/projects/"+project.ID.String()+"/todos", map[string]any{
		"title":                 "外部待办任务",
		"description":           "交由外部客户端执行",
		"auto_start":            false,
		"builtin_agent_enabled": false,
	}, cookie, nil)
	if todoOffRec.Code != http.StatusCreated {
		t.Fatalf("create off todo: %d %s", todoOffRec.Code, todoOffRec.Body.String())
	}
	var todoOff cardResponse
	decodeRecorder(t, todoOffRec, &todoOff)
	if todoOff.BuiltinAgentEnabled {
		t.Fatalf("explicit false todo builtin_agent_enabled=true, want false")
	}

	// 2. 专用 PUT 接口支持切换普通卡与主讨论，缺失 enabled 字段返回 400，结果反映在详情与项目列表 DTO 中。
	missingEnabledRec := doJSON(t, handler, http.MethodPut, "/api/v1/cards/"+discDefault.ID+"/builtin-agent", map[string]any{}, cookie, nil)
	if missingEnabledRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when enabled is omitted, got %d %s", missingEnabledRec.Code, missingEnabledRec.Body.String())
	}
	for _, id := range []string{mainDiscussion.ID.String(), discDefault.ID} {
		putRec := doJSON(t, handler, http.MethodPut, "/api/v1/cards/"+id+"/builtin-agent", map[string]any{"enabled": false}, cookie, nil)
		if putRec.Code != http.StatusOK {
			t.Fatalf("PUT builtin-agent on %s: %d %s", id, putRec.Code, putRec.Body.String())
		}
		var updated cardResponse
		decodeRecorder(t, putRec, &updated)
		if updated.BuiltinAgentEnabled {
			t.Fatalf("card %s after PUT enabled=false still true", id)
		}
	}

	// 3. 通用 PATCH /cards/{cardID} 支持只传 builtin_agent_enabled（含主讨论），或与 title/description 一起提交。
	patchMainRec := doJSON(t, handler, http.MethodPatch, "/api/v1/cards/"+mainDiscussion.ID.String(), map[string]any{
		"builtin_agent_enabled": true,
	}, cookie, nil)
	if patchMainRec.Code != http.StatusOK {
		t.Fatalf("PATCH main discussion builtin_agent_enabled only: %d %s", patchMainRec.Code, patchMainRec.Body.String())
	}
	var mainPatched cardResponse
	decodeRecorder(t, patchMainRec, &mainPatched)
	if !mainPatched.BuiltinAgentEnabled {
		t.Fatalf("main discussion after PATCH true still false")
	}

	patchTodoRec := doJSON(t, handler, http.MethodPatch, "/api/v1/cards/"+todoOff.ID, map[string]any{
		"title":                 "外部待办任务（已更新）",
		"description":           "更新描述并重新开启",
		"builtin_agent_enabled": true,
	}, cookie, nil)
	if patchTodoRec.Code != http.StatusOK {
		t.Fatalf("PATCH todo: %d %s", patchTodoRec.Code, patchTodoRec.Body.String())
	}
	var todoPatched cardResponse
	decodeRecorder(t, patchTodoRec, &todoPatched)
	if !todoPatched.BuiltinAgentEnabled || todoPatched.Title != "外部待办任务（已更新）" {
		t.Fatalf("unexpected patched todo: %+v", todoPatched)
	}

	// 4. 校验 SSE cardUpdates 快照包含 builtin_agent_enabled，且切换开关会推进 Revision。
	api := &API{pool: pool, store: dataStore}
	updatesBefore, err := api.cardUpdates(ctx, workspaceID)
	if err != nil {
		t.Fatal(err)
	}
	var beforeUpdate cardUpdate
	for _, item := range updatesBefore {
		if item.ID == todoOff.ID {
			beforeUpdate = item
		}
	}
	if !beforeUpdate.BuiltInAgentEnabled {
		t.Fatalf("expected SSE update builtin_agent_enabled=true before toggle")
	}
	toggleOffRec := doJSON(t, handler, http.MethodPut, "/api/v1/cards/"+todoOff.ID+"/builtin-agent", map[string]any{"enabled": false}, cookie, nil)
	if toggleOffRec.Code != http.StatusOK {
		t.Fatalf("toggle off todo: %d %s", toggleOffRec.Code, toggleOffRec.Body.String())
	}
	updatesAfter, err := api.cardUpdates(ctx, workspaceID)
	if err != nil {
		t.Fatal(err)
	}
	var afterUpdate cardUpdate
	for _, item := range updatesAfter {
		if item.ID == todoOff.ID {
			afterUpdate = item
		}
	}
	if afterUpdate.BuiltInAgentEnabled {
		t.Fatalf("expected SSE update builtin_agent_enabled=false after toggle")
	}
	if afterUpdate.Revision == beforeUpdate.Revision {
		t.Fatalf("toggling card builtin_agent_enabled must advance SSE Revision")
	}

	// 5. 单卡关闭状态下拦截内置 Retry 接口，返回 409 builtin_agent_disabled；重新开启后可正常重试。
	todoID := uuid.MustParse(todoOff.ID)
	// 先开启单卡，制造一条失败的内置 Attempt，再关闭单卡发起 Retry。
	if _, err := dataStore.SetCardBuiltInAgentEnabled(ctx, workspaceID, todoID, true); err != nil {
		t.Fatal(err)
	}
	settings, err := dataStore.SetBuiltInAgentEnabled(ctx, workspaceID, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.CreateHumanTurn(ctx, workspaceID, todoID, sourceID, "触发重试测试", "retry-guard-turn", domain.DispatchModeEnqueue); err != nil {
		t.Fatal(err)
	}
	claim, err := dataStore.ClaimNextTurnAttempt(ctx, workspaceID, settings.SourceID, time.Now().UTC(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := dataStore.FinishAttempt(ctx, workspaceID, todoID, claim.Attempt.ID, domain.AttemptStatusFailed, "boom", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.SetCardBuiltInAgentEnabled(ctx, workspaceID, todoID, false); err != nil {
		t.Fatal(err)
	}

	retryBlocked := doJSON(t, handler, http.MethodPost, "/api/v1/cards/"+todoOff.ID+"/attempts/"+claim.Attempt.ID.String()+"/retry", map[string]any{}, cookie, nil)
	if retryBlocked.Code != http.StatusConflict {
		t.Fatalf("expected 409 on retry when card built-in disabled, got %d %s", retryBlocked.Code, retryBlocked.Body.String())
	}
	var errResp apiError
	decodeRecorder(t, retryBlocked, &errResp)
	if errResp.Error.Code != "builtin_agent_disabled" {
		t.Fatalf("retry error code=%q, want builtin_agent_disabled", errResp.Error.Code)
	}

	// 恢复开启单卡后再试一次，应该成功创建 queued 重试 Attempt。
	if _, err := dataStore.SetCardBuiltInAgentEnabled(ctx, workspaceID, todoID, true); err != nil {
		t.Fatal(err)
	}
	retryOK := doJSON(t, handler, http.MethodPost, "/api/v1/cards/"+todoOff.ID+"/attempts/"+claim.Attempt.ID.String()+"/retry", map[string]any{}, cookie, nil)
	if retryOK.Code != http.StatusCreated {
		t.Fatalf("expected 201 on retry after re-enable, got %d %s", retryOK.Code, retryOK.Body.String())
	}

	// 6. 列表与详情响应字段验证。
	listRec := doJSON(t, handler, http.MethodGet, "/api/v1/projects/"+project.ID.String()+"/cards", nil, cookie, nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("list cards: %d %s", listRec.Code, listRec.Body.String())
	}
	var listed []cardResponse
	decodeRecorder(t, listRec, &listed)
	byID := make(map[string]cardResponse, len(listed))
	for _, c := range listed {
		byID[c.ID] = c
	}
	if byID[discOff.ID].BuiltinAgentEnabled {
		t.Fatalf("listed discOff expected builtin_agent_enabled=false")
	}
	if !byID[todoOff.ID].BuiltinAgentEnabled {
		t.Fatalf("listed todoOff expected builtin_agent_enabled=true")
	}
}
