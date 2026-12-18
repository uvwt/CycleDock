import { AlertTriangle } from "lucide-react";

import {
  describeUndeliveredNotice,
  describeUndeliveredNoticeScope,
} from "./remoteChannelNotices";
import type { RemoteChannelUndeliveredNotice } from "../../shared/api/types";

export function RemoteChannelUndeliveredNotices({
  notices,
}: {
  notices: RemoteChannelUndeliveredNotice[];
}) {
  if (!notices?.length) return null;
  return (
    <div
      data-testid="remote-channel-undelivered-notices"
      className="space-y-1.5 rounded-lg border border-warning-line bg-warning-muted px-3 py-2 text-xs"
    >
      <div className="flex items-center gap-2 font-medium text-warning">
        <AlertTriangle className="size-3.5 shrink-0" />
        未送达通知 {notices.length} 条
      </div>
      {notices.map((notice) => {
        const meta = describeUndeliveredNotice(notice);
        return (
          <div
            key={notice.id}
            data-notice-status={notice.status}
            className="flex flex-wrap items-baseline gap-x-2 gap-y-1"
          >
            <span className={meta.tone}>{meta.statusLabel}</span>
            <span className="text-muted-foreground">{meta.detail}</span>
            <span className="break-all text-muted-foreground">
              · {describeUndeliveredNoticeScope(notice)}：{notice.label}
            </span>
          </div>
        );
      })}
    </div>
  );
}
