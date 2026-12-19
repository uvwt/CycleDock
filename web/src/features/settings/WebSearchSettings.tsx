import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  ArrowDown,
  ArrowUp,
  CheckCircle2,
  Globe,
  PlugZap,
  XCircle,
} from "lucide-react";
import { toast } from "sonner";
import { useTranslation } from "react-i18next";
import { APIError, api } from "../../shared/api/client";
import type {
  WebSearchSettings as Settings,
  WebSearchTestResult,
} from "../../shared/api/types";
import { queryClient } from "../../app/query";
import {
  Badge,
  Button,
  ErrorView,
  Section,
  Spinner,
  Switch,
  TextInput,
} from "../../shared/ui/components";

const PROVIDER_LABELS: Record<string, string> = {
  tavily: "Tavily",
  exa: "Exa",
  firecrawl: "Firecrawl",
};

const PROVIDER_HINTS: Record<string, string> = {
  tavily: "通用网页搜索",
  exa: "语义搜索",
  firecrawl: "网页搜索与抓取",
};

function providerLabel(provider: string) {
  return PROVIDER_LABELS[provider] ?? provider;
}

export function WebSearchSettings({ workspace }: { workspace: string }) {
  const { t } = useTranslation();
  const settingsQuery = useQuery({
    queryKey: ["web-search", workspace],
    queryFn: api.webSearch,
  });
  if (settingsQuery.isPending) {
    return (
      <Section title={t("联网搜索")}>
        <Spinner />
      </Section>
    );
  }
  if (settingsQuery.isError) {
    return (
      <Section title={t("联网搜索")}>
        <ErrorView error={settingsQuery.error} />
      </Section>
    );
  }
  const data = settingsQuery.data;
  if (!data || data.workspace_id !== workspace)
    return <p role="alert">{t("工作区已切换，请刷新页面。")}</p>;
  return <SearchForm data={data} />;
}

function SearchForm({ data }: { data: Settings }) {
  const { t } = useTranslation();
  const [enabled, setEnabled] = useState(data.enabled);
  const [order, setOrder] = useState(data.provider_order);
  const [draftKeys, setDraftKeys] = useState<Record<string, string>>({});
  const [pendingClear, setPendingClear] = useState<string[]>([]);
  const [busy, setBusy] = useState("");
  const [testResults, setTestResults] = useState<
    Record<string, WebSearchTestResult>
  >({});
  function reset(saved: Settings) {
    setEnabled(saved.enabled);
    setOrder(saved.provider_order);
    setDraftKeys({});
    setPendingClear([]);
    setTestResults({});
  }
  function failed(error: unknown) {
    if (error instanceof APIError && error.code === "workspace_changed") {
      reset(data);
      toast.error(t("工作区已切换，请刷新页面。"));
    } else toast.error(t("操作失败，请检查配置后重试。"));
  }
  async function test(provider: string) {
    setBusy(provider);
    try {
      const result = await api.testWebSearch({
        workspace_id: data.workspace_id,
        provider,
        api_key: draftKeys[provider]?.trim() || undefined,
      });
      setTestResults((prev) => ({ ...prev, [provider]: result }));
    } catch (error) {
      failed(error);
    } finally {
      setBusy("");
    }
  }
  const dirty =
    enabled !== data.enabled ||
    order.join(",") !== data.provider_order.join(",") ||
    pendingClear.length > 0 ||
    Object.values(draftKeys).some((value) => value.trim() !== "");
  const move = (index: number, delta: number) => {
    const target = index + delta;
    if (target < 0 || target >= order.length) return;
    setOrder((prev) => {
      const next = [...prev];
      [next[index], next[target]] = [next[target], next[index]];
      return next;
    });
  };
  const submit = async () => {
    const apiKeys: Record<string, string> = {};
    for (const provider of order) {
      const value = (draftKeys[provider] ?? "").trim();
      if (value && !pendingClear.includes(provider)) {
        apiKeys[provider] = value;
      }
    }
    setBusy("saving");
    try {
      const next = await api.saveWebSearch({
        workspace_id: data.workspace_id,
        enabled,
        provider_order: order,
        api_keys: apiKeys,
        clear_api_keys: pendingClear,
      });
      queryClient.setQueryData(["web-search", data.workspace_id], next);
      reset(next);
      toast.success(t("联网搜索设置已保存"));
    } catch (error) {
      failed(error);
    } finally {
      setBusy("");
    }
  };
  const describeResult = (result: WebSearchTestResult) => {
    if (result.status === "ok") return t("连接成功，密钥可用。");
    switch (result.status) {
      case "invalid_request":
        return t("请填写有效的 API 密钥。");
      case "not_configured":
        return t("该服务商尚未保存密钥。");
      case "auth_failed":
        return t("凭据无效或无权限，请检查密钥。");
      case "rate_limited":
        return t("上游限流，请稍后再试。");
      case "quota_exhausted":
        return t("上游额度受限。");
      case "rejected":
        return t("请求被上游拒绝。");
      case "cancelled":
        return t("测试已取消。");
      default:
        return t("暂时无法连接上游，请稍后重试。");
    }
  };
  const activeLabels = data.active_providers.map(providerLabel);

  return (
    <Section
      title={t("联网搜索")}
      description={t(
        "内置 Agent 的 web_search 工具按当前工作区配置联网搜索；普通对话与定时任务共享同一套服务商和密钥。",
      )}
    >
      <fieldset disabled={!!busy} className="min-w-0 space-y-4 text-[13px]">
        <div className="flex items-start justify-between gap-3 rounded-lg border border-line bg-muted/30 px-3 py-2.5">
          <div className="min-w-0">
            <p className="font-medium text-heading">{t("启用内置联网搜索")}</p>
            <p className="mt-1 text-xs leading-5 text-muted-foreground">
              {t(
                "关闭后内置 Agent 不再挂载 web_search 工具；未保存密钥的服务商不会参与搜索。",
              )}
            </p>
          </div>
          <Switch
            aria-label={t("启用内置联网搜索")}
            checked={enabled}
            onCheckedChange={setEnabled}
          />
        </div>

        <div className="space-y-2">
          <p className="text-xs font-semibold text-secondary-foreground">
            {t("备用顺序")}
          </p>
          <p className="text-xs leading-5 text-muted-foreground">
            {t(
              "按自上而下的顺序尝试服务商；某家限流、额度受限或凭据失效时按类型短暂冷却并切换到下一家。",
            )}
          </p>
          <div className="divide-y divide-line rounded-lg border border-line">
            {[
              ...order,
              ...data.supported_providers.filter((p) => !order.includes(p)),
            ].map((provider, index) => {
              const configured = Boolean(data.configured[provider]);
              const clearing = pendingClear.includes(provider);
              const testing = busy === provider;
              const result = testResults[provider];
              return (
                <div key={provider} className="space-y-2.5 p-3 sm:p-4">
                  <div className="flex items-start justify-between gap-3">
                    <div className="min-w-0">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="font-medium text-heading">
                          {providerLabel(provider)}
                        </span>
                        <Badge
                          variant={
                            clearing
                              ? "destructive"
                              : configured
                                ? "secondary"
                                : "muted"
                          }
                        >
                          {clearing
                            ? t("保存后清除")
                            : configured
                              ? t("已保存密钥")
                              : t("未配置")}
                        </Badge>
                      </div>
                      <p className="mt-1 text-xs text-muted-foreground">
                        {t(PROVIDER_HINTS[provider] ?? "")}
                      </p>
                    </div>
                    <div className="flex shrink-0 items-center gap-1">
                      <Switch
                        checked={order.includes(provider)}
                        aria-label={providerLabel(provider)}
                        onCheckedChange={(on) =>
                          setOrder((prev) =>
                            on
                              ? [...prev, provider]
                              : prev.filter((p) => p !== provider),
                          )
                        }
                      />
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon-sm"
                        aria-label={`${t("上移")} ${providerLabel(provider)}`}
                        title={t("上移")}
                        disabled={index === 0 || index >= order.length}
                        onClick={() => move(index, -1)}
                      >
                        <ArrowUp className="size-3.5" />
                      </Button>
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon-sm"
                        aria-label={`${t("下移")} ${providerLabel(provider)}`}
                        title={t("下移")}
                        disabled={index >= order.length - 1}
                        onClick={() => move(index, 1)}
                      >
                        <ArrowDown className="size-3.5" />
                      </Button>
                    </div>
                  </div>
                  <div className="flex flex-col gap-2 sm:flex-row sm:items-center">
                    <TextInput
                      type="password"
                      autoComplete="new-password"
                      spellCheck={false}
                      aria-label={`${providerLabel(provider)} ${t("API 密钥")}`}
                      placeholder={
                        configured
                          ? t("已保存，留空保持不变；输入新密钥可替换")
                          : t("输入 API 密钥")
                      }
                      value={draftKeys[provider] ?? ""}
                      disabled={clearing}
                      onChange={(event) => {
                        const value = event.target.value;
                        setDraftKeys((prev) => ({
                          ...prev,
                          [provider]: value,
                        }));
                        setTestResults((prev) => {
                          const next = { ...prev };
                          delete next[provider];
                          return next;
                        });
                      }}
                      className="min-w-0 flex-1"
                    />
                    <div className="flex flex-wrap items-center gap-2">
                      <Button
                        type="button"
                        variant="secondary"
                        size="sm"
                        disabled={testing || clearing}
                        onClick={() => void test(provider)}
                      >
                        <PlugZap className="size-3.5" />
                        {testing ? t("测试中…") : t("测试连接")}
                      </Button>
                      {configured && !clearing && (
                        <Button
                          type="button"
                          variant="ghost"
                          size="sm"
                          onClick={() =>
                            setPendingClear((prev) =>
                              prev.includes(provider)
                                ? prev
                                : [...prev, provider],
                            )
                          }
                        >
                          {t("清除")}
                        </Button>
                      )}
                      {clearing && (
                        <Button
                          type="button"
                          variant="ghost"
                          size="sm"
                          onClick={() =>
                            setPendingClear((prev) =>
                              prev.filter((item) => item !== provider),
                            )
                          }
                        >
                          {t("撤销清除")}
                        </Button>
                      )}
                    </div>
                  </div>
                  {result && !clearing && (
                    <p
                      role="status"
                      className={
                        result.ok
                          ? "flex items-start gap-1.5 text-xs text-emerald-600 dark:text-emerald-400"
                          : "flex items-start gap-1.5 text-xs text-danger"
                      }
                    >
                      {result.ok ? (
                        <CheckCircle2 className="mt-0.5 size-3.5 shrink-0" />
                      ) : (
                        <XCircle className="mt-0.5 size-3.5 shrink-0" />
                      )}
                      <span>{describeResult(result)}</span>
                    </p>
                  )}
                </div>
              );
            })}
          </div>
        </div>

        <div className="flex items-start gap-2 rounded-lg border border-line bg-muted/30 px-3 py-2.5 text-xs leading-5 text-muted-foreground">
          <Globe className="mt-0.5 size-3.5 shrink-0" />
          <div className="min-w-0 space-y-1">
            <p>
              {activeLabels.length > 0
                ? t("当前生效：{{providers}}", {
                    providers: activeLabels.join(" → "),
                  })
                : t("当前没有生效的服务商，Agent 不会看到 web_search 工具。")}
            </p>
            <p>
              {t(
                "密钥仅保存在服务端并以加密形式存储，不会回显到页面；更换或清除密钥后后续调用立即生效，无需重启。",
              )}
            </p>
          </div>
        </div>

        <div className="flex flex-wrap items-center justify-end gap-2">
          {!order.length && (
            <span role="alert">{t("请至少选择一家服务商。")}</span>
          )}
          {dirty && (
            <span className="mr-auto text-xs text-muted-foreground">
              {t("有未保存的更改")}
            </span>
          )}
          <Button
            type="button"
            variant="ghost"
            size="sm"
            disabled={!dirty}
            onClick={() => reset(data)}
          >
            {t("放弃更改")}
          </Button>
          <Button
            type="button"
            size="sm"
            disabled={!dirty || !order.length}
            onClick={submit}
          >
            {busy === "saving" ? t("保存中…") : t("保存设置")}
          </Button>
        </div>
      </fieldset>
    </Section>
  );
}
