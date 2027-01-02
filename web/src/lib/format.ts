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

const dateFormat = new Intl.DateTimeFormat("zh-CN", {
  year: "numeric",
  month: "2-digit",
  day: "2-digit",
  hour: "2-digit",
  minute: "2-digit",
})

export function formatDate(iso: string): string {
  return dateFormat.format(new Date(iso))
}

const timeFormat = new Intl.DateTimeFormat("zh-CN", {
  hour: "2-digit",
  minute: "2-digit",
})

export function formatTime(iso: string): string {
  return timeFormat.format(new Date(iso))
}

/** 拆开扩展名。115 不允许改扩展名，改名时只编辑前面的部分。 */
export function splitName({ name, dir }: { name: string; dir: boolean }) {
  const dot = dir ? -1 : name.lastIndexOf(".")
  return dot > 0 ? [name.slice(0, dot), name.slice(dot)] : [name, ""]
}
