/**
 * 弱网工具：可中断的退避重试与并发闸门。
 *
 * 播放链路上的请求（媒体信息、转码会话、视频字节）在弱网下经常是「慢而最终成功」
 * 或「偶发失败」，一刀切地报错体验很差。这里只做两件通用的事：
 *
 * - `withRetry`：按指数退避（带抖动）重试，只重试「值得再试一次」的错误，
 *   支持 `AbortSignal`（用户切走/关闭播放器时立刻停止等待）。
 * - `createLimiter`：限制同时在途的请求数，避免弱网下一拥而上把带宽抢光。
 */

/** 判定错误是否可重试的 HTTP 状态码：超时、限流与服务端临时不可用。 */
const RETRYABLE_STATUS = new Set([0, 408, 425, 429, 500, 502, 503, 504])

/** 是否为请求被取消（`AbortController.abort()`）。 */
export function isAbortError(e: unknown): boolean {
  return e instanceof DOMException && e.name === 'AbortError'
}

function abortError(): DOMException {
  return new DOMException('操作已取消', 'AbortError')
}

/**
 * 是否为值得重试的错误。
 *
 * 不依赖 `ApiError` 类型（避免与 `api/http` 循环引用）：只要对象上带数字 `status`
 * 就按 HTTP 状态判断；`TypeError` 是 fetch 的典型网络失败；其余一律不重试，
 * 免得对参数错误、权限错误做无意义的重复请求。
 */
export function isRetryableError(e: unknown): boolean {
  if (isAbortError(e)) return false
  const status = (e as { status?: unknown } | null | undefined)?.status
  if (typeof status === 'number') return RETRYABLE_STATUS.has(status)
  return e instanceof TypeError
}

export interface RetryOptions {
  /** 首次失败后额外重试的次数（不含首次请求） */
  retries?: number
  /** 第一次重试前的等待时间 */
  baseDelayMs?: number
  /** 单次等待的上限 */
  maxDelayMs?: number
  /** 退避倍数 */
  factor?: number
  /** 抖动比例（0.2 = ±20%），避免多路请求同时重试 */
  jitter?: number
  /** 中止信号：已中止时立即放弃，等待期间中止也会中断等待 */
  signal?: AbortSignal
  /** 覆盖可重试判定 */
  shouldRetry?: (err: unknown, attempt: number) => boolean
  /** 每次重试前的回调，用于展示「正在重试」状态 */
  onRetry?: (info: { attempt: number; delayMs: number; error: unknown }) => void
}

/** 等待 ms 毫秒；signal 中止时以 AbortError 拒绝。 */
export function sleep(ms: number, signal?: AbortSignal): Promise<void> {
  if (signal?.aborted) return Promise.reject(abortError())
  if (ms <= 0) return Promise.resolve()
  return new Promise<void>((resolve, reject) => {
    const timer = setTimeout(() => {
      signal?.removeEventListener('abort', onAbort)
      resolve()
    }, ms)
    const onAbort = (): void => {
      clearTimeout(timer)
      reject(abortError())
    }
    signal?.addEventListener('abort', onAbort, { once: true })
  })
}

/**
 * 执行 task，失败且可重试时按指数退避重试。
 *
 * `retries` 是**额外**重试次数：`retries: 3` 最多执行 4 次。task 收到 1 起算的
 * 尝试序号，便于把「第几次重试」显示给用户。
 */
export async function withRetry<T>(task: (attempt: number) => Promise<T>, opts: RetryOptions = {}): Promise<T> {
  const retries = Math.max(0, Math.trunc(opts.retries ?? 2))
  const base = Math.max(0, opts.baseDelayMs ?? 500)
  const factor = Math.max(1, opts.factor ?? 2)
  const maxDelay = Math.max(base, opts.maxDelayMs ?? 8000)
  const jitter = Math.min(1, Math.max(0, opts.jitter ?? 0.2))
  const shouldRetry = opts.shouldRetry ?? isRetryableError

  for (let attempt = 1; ; attempt++) {
    if (opts.signal?.aborted) throw abortError()
    try {
      return await task(attempt)
    } catch (err) {
      if (isAbortError(err) || attempt > retries || !shouldRetry(err, attempt)) throw err
      const delay = Math.min(maxDelay, base * Math.pow(factor, attempt - 1))
      const delayMs = Math.round(delay * (1 + (Math.random() * 2 - 1) * jitter))
      opts.onRetry?.({ attempt, delayMs, error: err })
      await sleep(delayMs, opts.signal)
    }
  }
}

/**
 * 并发闸门：返回的函数把任务排进队列，同时最多执行 concurrency 个。
 * 任务本身抛错只影响该任务（返回的 Promise 拒绝），不会卡住队列。
 */
export function createLimiter(concurrency: number): <T>(task: () => Promise<T>) => Promise<T> {
  const max = Math.max(1, Math.trunc(concurrency) || 1)
  let active = 0
  const queue: Array<() => void> = []

  const release = (): void => {
    active--
    queue.shift()?.()
  }

  return <T>(task: () => Promise<T>): Promise<T> =>
    new Promise<T>((resolve, reject) => {
      const run = (): void => {
        active++
        Promise.resolve()
          .then(task)
          .then(resolve, reject)
          .finally(release)
      }
      if (active < max) run()
      else queue.push(run)
    })
}
