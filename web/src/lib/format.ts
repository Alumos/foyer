const units = ["B", "KB", "MB", "GB", "TB", "PB"]

/** 按 1024 换算，和 115 显示的一致。 */
export function formatBytes(bytes: number): string {
  let value = bytes
  let unit = 0
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024
    unit++
  }
  return `${Number(value.toFixed(value < 10 ? 2 : 1))} ${units[unit]}`
}
