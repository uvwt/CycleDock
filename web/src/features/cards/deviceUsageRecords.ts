// 设备执行记录的合并逻辑：同一轮次（turn）里同一台设备、同一目的下的多条命令回执，
// 对使用者来说是一次「它做了这件事」，所以合并成一条，只保留最早开始、整体结果和是否有重试。
// 目的换了（换方案/转入验证）就另起一行，按阶段归并；没写目的的记录保持只显示动作。
export type DeviceUsageRow = {
  device_name?: string;
  device_node_id: string;
  observed_at: string;
  status: "succeeded" | "failed";
  duration_ms?: number;
  purpose?: string;
  attempt_status?: string;
  attempt_number?: number;
  error_summary?: string;
  turn_id: string;
};

export type DeviceUsageStatus = "succeeded" | "failed" | "running";

export type DeviceUsageRecord = {
  key: string;
  deviceName: string;
  deviceNodeID: string;
  /** 模型写下的「这一步为什么做」；空串表示没写目的，界面只显示动作。 */
  purpose: string;
  /** 没有完整的时间证据时，不把回执时间当作开始时间。 */
  startTime: number | null;
  /** 最后一次命令的结束时间。 */
  endTime: number;
  /** 只有拿到过真实耗时时才给出，否则为 null（界面不显示耗时）。 */
  durationMS: number | null;
  status: DeviceUsageStatus;
  /** 这条记录里包含的设备命令次数。 */
  runs: number;
  /** 在成功前确实发生的执行重试次数。 */
  retries: number;
  /** 一句话失败原因，取已存错误摘要的首行并截断。 */
  reason: string | null;
};

const RUNNING_ATTEMPT_STATUSES = new Set(["queued", "running"]);
const REASON_LIMIT = 120;

function observedTime(row: DeviceUsageRow): number {
  const value = Date.parse(row.observed_at);
  return Number.isFinite(value) ? value : 0;
}

function knownDuration(row: DeviceUsageRow): number {
  const value = row.duration_ms;
  return typeof value === "number" && Number.isFinite(value) && value > 0 ? value : 0;
}

function oneLineReason(summary?: string): string | null {
  const firstLine = (summary ?? "").split(/[\r\n]/)[0]?.trim() ?? "";
  const collapsed = firstLine.replace(/\s+/g, " ").trim();
  if (!collapsed || /(?:\b(?:error|exception|panic|stack trace|traceback|rpc|mcp|http\s*\d{3}|exit status|exec_command|node_tool_call)\b|\b(?:E[A-Z_]{3,}|[45]\d\d)\b|\b[a-z]+_[a-z_]+\b|:\/\/|[a-z]:\\|(?:^|\s)\/\S)/i.test(collapsed)) {
    return null;
  }
  return collapsed.length > REASON_LIMIT
    ? `${collapsed.slice(0, REASON_LIMIT).trim()}…`
    : collapsed;
}

function purposeText(row: DeviceUsageRow): string {
  return (row.purpose ?? "").replace(/\s+/g, " ").trim();
}

/** 按连续相同目的切阶段：同一目的下连续的查日志、截图、轮询与重试共用一行。 */
function splitPhases(ordered: DeviceUsageRow[]): DeviceUsageRow[][] {
  const phases: DeviceUsageRow[][] = [];
  for (const row of ordered) {
    const purpose = purposeText(row);
    const last = phases[phases.length - 1];
    if (last && purposeText(last[last.length - 1]) === purpose) {
      last.push(row);
    } else {
      phases.push([row]);
    }
  }
  return phases;
}

function buildDeviceUsageRecord(
  key: string,
  ordered: DeviceUsageRow[],
  purpose: string,
): DeviceUsageRecord | null {
  let startTime = Number.POSITIVE_INFINITY;
  let endTime = 0;
  let hasCompleteTiming = true;
  for (const row of ordered) {
    const observed = observedTime(row);
    const duration = knownDuration(row);
    if (observed <= 0 || duration <= 0 || duration >= observed) {
      hasCompleteTiming = false;
    } else {
      startTime = Math.min(startTime, observed - duration);
    }
    endTime = Math.max(endTime, observed);
  }
  if (endTime <= 0) {
    return null;
  }

  const latest = ordered[ordered.length - 1];
  const attempts = new Map<number, DeviceUsageRow>();
  for (const row of ordered) {
    if (row.attempt_number && row.attempt_number > 0) {
      attempts.set(row.attempt_number, row);
    }
  }
  const byAttempt = [...attempts.entries()].sort(([left], [right]) => left - right);
  const finalRow = byAttempt.at(-1)?.[1] ?? latest;
  const running = RUNNING_ATTEMPT_STATUSES.has(finalRow.attempt_status ?? "");
  const status: DeviceUsageStatus = running
    ? "running"
    : finalRow.status === "failed"
      ? "failed"
      : "succeeded";
  const priorFailures = byAttempt.slice(0, -1).filter(
    ([, row]) => row.attempt_status === "failed" || row.status === "failed",
  ).length;

  return {
    key,
    deviceName: ordered[0].device_name?.trim() || ordered[0].device_node_id,
    deviceNodeID: ordered[0].device_node_id,
    purpose,
    startTime: hasCompleteTiming ? startTime : null,
    endTime,
    durationMS: hasCompleteTiming && !running ? endTime - startTime : null,
    status,
    runs: ordered.length,
    retries: status === "succeeded" ? priorFailures : 0,
    reason: status === "failed" ? oneLineReason(finalRow.error_summary) : null,
  };
}

export function buildDeviceUsageRecords(rows: DeviceUsageRow[]): DeviceUsageRecord[] {
  const groups = new Map<string, DeviceUsageRow[]>();
  for (const row of rows) {
    const key = `${row.turn_id}\u0000${row.device_node_id}`;
    const bucket = groups.get(key);
    if (bucket) {
      bucket.push(row);
    } else {
      groups.set(key, [row]);
    }
  }

  const records: DeviceUsageRecord[] = [];
  for (const [key, bucket] of groups) {
    const ordered = [...bucket].sort((left, right) => observedTime(left) - observedTime(right));
    const phases = splitPhases(ordered);
    phases.forEach((phase, index) => {
      const record = buildDeviceUsageRecord(
        phases.length === 1 ? key : `${key}\u0000${index}`,
        phase,
        purposeText(phase[0]),
      );
      if (record) {
        records.push(record);
      }
    });
  }

  return records.sort((left, right) => right.endTime - left.endTime);
}

export type DeviceUsageGroup = {
  deviceNodeID: string;
  deviceName: string;
  /** 组内记录，保持列表原有顺序（最新在前）。 */
  records: DeviceUsageRecord[];
  /** 组内最新一条记录的结束时间，用于组间排序。 */
  latestEndTime: number;
  /** 组内最新一条记录的状态，用于设备头的一句话汇总。 */
  latestStatus: DeviceUsageStatus;
};

/**
 * 按设备分组展示：同一台设备的所有记录归到一组，设备名只在组头出现一次。
 * 组间按组内最新记录的结束时间倒序，和列表「最新在前」的顺序语义一致；
 * 组内顺序原样保留，所以单设备时列表与未分组时完全相同，多设备时也不会把时间线反复打断。
 */
export function groupDeviceUsageRecords(
  records: DeviceUsageRecord[],
): DeviceUsageGroup[] {
  const groups = new Map<string, DeviceUsageGroup>();
  for (const record of records) {
    const existing = groups.get(record.deviceNodeID);
    if (existing) {
      existing.records.push(record);
    } else {
      groups.set(record.deviceNodeID, {
        deviceNodeID: record.deviceNodeID,
        deviceName: record.deviceName,
        records: [record],
        latestEndTime: record.endTime,
        latestStatus: record.status,
      });
    }
  }
  return [...groups.values()].sort(
    (left, right) =>
      right.latestEndTime - left.latestEndTime ||
      left.deviceName.localeCompare(right.deviceName),
  );
}

export type DeviceUsageSummary = {
  status: DeviceUsageStatus;
  /** 最近连续同结果的记录条数，最多 3。 */
  count: number;
  /** 最新一条记录的开始时间。 */
  at: number | null;
} | null;

export function summarizeDeviceUsage(
  records: DeviceUsageRecord[],
): DeviceUsageSummary {
  const latest = records[0];
  if (!latest) {
    return null;
  }
  let count = 0;
  for (const record of records) {
    if (record.status !== latest.status || count === 3) {
      break;
    }
    count += 1;
  }
  return { status: latest.status, count, at: latest.startTime };
}

export function deviceUsageDevices(records: DeviceUsageRecord[]): {
  deviceNodeID: string;
  deviceName: string;
}[] {
  const seen = new Map<string, { deviceNodeID: string; deviceName: string }>();
  for (const record of records) {
    if (!seen.has(record.deviceNodeID)) {
      seen.set(record.deviceNodeID, {
        deviceNodeID: record.deviceNodeID,
        deviceName: record.deviceName,
      });
    }
  }
  return [...seen.values()].sort((left, right) =>
    left.deviceName.localeCompare(right.deviceName),
  );
}
