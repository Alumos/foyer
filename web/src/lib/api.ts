export class ApiError extends Error {
  readonly status: number
  readonly code: string
  /** 限速时还要等的秒数。 */
  readonly retryAfter: number

  constructor(status: number, code: string, retryAfter: number) {
    super(`${status} ${code}`)
    this.status = status
    this.code = code
    this.retryAfter = retryAfter
  }
}

export async function api<T>(
  method: string,
  path: string,
  body?: unknown
): Promise<T> {
  const res = await fetch(path, {
    method,
    headers: body ? { "Content-Type": "application/json" } : undefined,
    body: body ? JSON.stringify(body) : undefined,
  })
  if (!res.ok) {
    // 反向代理的错误页不是 JSON。
    const data: { error?: string } = await res.json().catch(() => ({}))
    throw new ApiError(
      res.status,
      data.error ?? "",
      Number(res.headers.get("Retry-After")) || 0
    )
  }
  return res.status === 204 ? (undefined as T) : res.json()
}
