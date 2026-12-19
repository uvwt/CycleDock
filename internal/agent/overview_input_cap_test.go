package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/modelclient"
	"github.com/uvwt/CycleDock/internal/overview"
	"github.com/uvwt/CycleDock/internal/store"
)

// 真实刷新路径上的体积上界。
//
// 生产默认项目曾出现 62698 字节的输入：上一次的版式布局（sections/aside 里的正文与要点）
// 会原样回到下一次模型输入里，它在快照里没有被体积约束，叠加卡片事实后足以把单次生成
// 拖长到跑满整份预算。这里用真实刷新路径（真实快照 + 真实生成）复现那份压力，
// 断言模型实际收到的输入被压在上界以内，且压力下依然能生成快照。
func TestOverviewRefreshCapsModelInputInRealPath(t *testing.T) {
	dataStore, pool := newAgentIntegrationStore(t)
	ctx := context.Background()

	workspace, err := dataStore.CreateWorkspace(ctx, "Overview Input Cap WS")
	if err != nil {
		t.Fatal(err)
	}
	human, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindHuman, "Human")
	if err != nil {
		t.Fatal(err)
	}
	project, err := dataStore.CreateProject(ctx, workspace.ID, "Cap Project", "")
	if err != nil {
		t.Fatal(err)
	}
	card, err := dataStore.CreateDiscussion(ctx, workspace.ID, project.ID, human.ID)
	if err != nil {
		t.Fatal(err)
	}
	insertOverviewComment(t, pool, workspace.ID, card.ID, human.ID, "第一轮进展")

	// 先写一份「上一版布局很大」的快照：正文与要点都用长文本，制造真实体积压力。
	body := strings.Repeat("上一版区块正文，用来模拟会被原样带进下一次输入的历史版式内容。", 20)
	bullets := make([]string, 0, 6)
	for i := 0; i < 6; i++ {
		bullets = append(bullets, strings.Repeat("上一版要点", 40))
	}
	sections := make([]overview.LayoutSection, 0, 10)
	for i := 0; i < 10; i++ {
		sections = append(sections, overview.LayoutSection{
			Component: "text_block", Title: "历史区块", Body: body, Bullets: bullets,
		})
	}
	aside := []overview.LayoutSection{
		{Component: "text_block", Title: "历史旁栏一", Body: body, Bullets: bullets},
		{Component: "text_block", Title: "历史旁栏二", Body: body, Bullets: bullets},
	}
	layout := overview.StoredLayout{Version: overview.LayoutVersion, Intro: "上一版导语", Sections: sections, Aside: aside}
	if err := dataStore.WithProjectOverviewLock(ctx, workspace.ID, project.ID,
		func(ctx context.Context, session store.OverviewSession) error {
			return session.SaveResult(ctx, "stale-fingerprint",
				"上一版摘要", []overview.StoredItem{}, []overview.StoredRoutineNote{}, layout)
		}); err != nil {
		t.Fatalf("seed previous snapshot: %v", err)
	}

	probe := &overviewModelProbe{}
	server := newOverviewModelServer(t, probe)
	defer server.Close()
	if _, err := dataStore.SaveAgentSettings(ctx, workspace.ID, testRunnerSettings(server.URL, "overview-model")); err != nil {
		t.Fatalf("save agent settings: %v", err)
	}

	logs := &recordingLog{}
	dispatcher := NewDispatcher(dataStore, modelclient.New(), slog.New(slog.NewTextHandler(logs, nil)), DispatcherConfig{})
	dispatcher.refreshOverviews(ctx)

	if calls := probe.callCount(); calls != 1 {
		t.Fatalf("expected exactly one model call, got %d:\n%s", calls, logs.String())
	}
	received := probe.lastInput()
	payload, err := json.Marshal(received)
	if err != nil {
		t.Fatalf("marshal received input: %v", err)
	}
	if len(payload) > overview.MaxModelInputBytes {
		t.Fatalf("model input exceeded the cap in the real refresh path: %d > %d", len(payload), overview.MaxModelInputBytes)
	}
	// 历史版式区块是第一个被裁的目标：占了绝大部分体积时它必须已经被丢掉。
	// 裁剪是逐步进行的，一旦降到上界以内就停止，所以较短的导语/摘要可能因为已经够用而保留。
	if len(received.PreviousSections) != 0 || len(received.PreviousAside) != 0 {
		t.Fatalf("previous layout sections must be trimmed first: sections=%d aside=%d",
			len(received.PreviousSections), len(received.PreviousAside))
	}
	// 组件目录与限制表是校验语义，任何体积压力下都必须完整送达。
	if len(received.Components) == 0 || len(received.Limits) == 0 {
		t.Fatalf("components/limits must always be delivered: components=%d limits=%d", len(received.Components), len(received.Limits))
	}

	layoutRaw, err := json.Marshal(layout)
	if err != nil {
		t.Fatalf("marshal seeded layout: %v", err)
	}
	t.Logf("seeded previous layout bytes=%d, delivered model input bytes=%d (cap=%d)",
		len(layoutRaw), len(payload), overview.MaxModelInputBytes)

	snapshot, err := dataStore.GetProjectOverviewSnapshot(ctx, workspace.ID, project.ID)
	if err != nil {
		t.Fatalf("load snapshot: %v", err)
	}
	if snapshot.ErrorCode != "" || snapshot.FailureCount != 0 {
		t.Fatalf("capped input must still generate a snapshot, got %+v:\n%s", snapshot, logs.String())
	}
}
