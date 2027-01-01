import * as React from "react"

// 侧栏在这个宽度以下改用抽屉，与 index.css 的 xl 断点一致。
const query = "(width < 75rem)"

function subscribe(onChange: () => void) {
  const mql = window.matchMedia(query)
  mql.addEventListener("change", onChange)
  return () => mql.removeEventListener("change", onChange)
}

export function useIsMobile() {
  return React.useSyncExternalStore(
    subscribe,
    () => window.matchMedia(query).matches
  )
}
