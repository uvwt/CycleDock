import { useEffect, useState } from "react";

// 与 Tailwind 的 md 断点保持一致：max-width 767px 视为手机端（工作台手机输入栏只在此宽度挂载）。
export const NARROW_VIEWPORT_MEDIA_QUERY = "(max-width: 767px)";

export function isNarrowViewport(
  win: Pick<Window, "matchMedia" | "innerWidth"> | undefined = typeof window !==
  "undefined"
    ? window
    : undefined,
): boolean {
  if (!win) return false;
  if (typeof win.matchMedia === "function") {
    return win.matchMedia(NARROW_VIEWPORT_MEDIA_QUERY).matches;
  }
  return win.innerWidth < 768;
}

/**
 * 只在窄屏挂载手机专属组件，避免 md:hidden 的隐藏组件在桌面继续跑挂载副作用。
 */
export function useNarrowViewport(): boolean {
  const [narrow, setNarrow] = useState(() => isNarrowViewport());
  useEffect(() => {
    if (typeof window === "undefined" || typeof window.matchMedia !== "function") {
      return;
    }
    const query = window.matchMedia(NARROW_VIEWPORT_MEDIA_QUERY);
    const update = () => setNarrow(query.matches);
    update();
    query.addEventListener("change", update);
    return () => query.removeEventListener("change", update);
  }, []);
  return narrow;
}
