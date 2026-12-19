import type {
  RemoteChannelNoticeReason,
  RemoteChannelNoticeStatus,
  RemoteChannelUndeliveredNotice,
} from "../../shared/api/types";

export type UndeliveredNoticeMeta = {
  statusLabel: string;
  detail: string;
  tone: string;
};

const STATUS_LABELS: Record<RemoteChannelNoticeStatus, string> = {
  waiting: "等待重试",
  undelivered: "最终未送达",
};

// 未送达通知的文案：把「暂时等待」和「最终未送达」分开说清楚，
// 让用户一眼看出是等等就会补发，还是这条通知确实丢了、需要自己回应用看。
export function describeUndeliveredNotice(
  notice: RemoteChannelUndeliveredNotice,
): UndeliveredNoticeMeta {
  const statusLabel = STATUS_LABELS[notice.status] ?? "未送达";
  const attempts = notice.attempts > 1 ? `已尝试 ${notice.attempts} 次` : "";
  const tone =
    notice.status === "undelivered" ? "text-danger" : "text-warning";

  if (notice.status === "undelivered") {
    return {
      statusLabel,
      detail: `${
        describeUndeliveredReason(notice.reason)
      }，${attempts || "多次尝试"}后停止重试`,
      tone,
    };
  }

  const retryAt = notice.next_retry_at
    ? new Date(notice.next_retry_at).toLocaleString("zh-CN", {
        hour12: false,
      })
    : "";
  return {
    statusLabel,
    detail: `${describeWaitingReason(notice.reason)}${
      retryAt ? `，预计 ${retryAt} 后重试` : "，稍后自动重试"
    }`,
    tone,
  };
}

function describeWaitingReason(reason: RemoteChannelNoticeReason): string {
  switch (reason) {
    case "quota_exhausted":
      return "主动推送额度已用尽，额度恢复后自动补发";
    case "platform_throttled":
      return "微信平台限流冷却中";
    default:
      return "发送失败，退避后自动重试";
  }
}

function describeUndeliveredReason(reason: RemoteChannelNoticeReason): string {
  switch (reason) {
    case "quota_exhausted":
      return "主动推送额度一直未恢复";
    case "platform_throttled":
      return "微信平台多次拒绝发送";
    default:
      return "发送一直失败";
  }
}

// 区分「涉及多少条通知」与是否包含重要提醒，避免把合并摘要当成一条普通消息看漏。
export function describeUndeliveredNoticeScope(
  notice: RemoteChannelUndeliveredNotice,
): string {
  return `${notice.item_count} 条通知${notice.important ? " · 含重要提醒" : ""}`;
}
