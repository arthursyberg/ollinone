// Retry brief network transitions (e.g. Wi-Fi to mobile data) before
// surfacing an offline or unreachable state. No imports, so `node --test`
// runs it as it is.

const defaultDelaysMs = [250, 750];

/**
 * retryTransient retries fn on transient network failures (TypeError from fetch)
 * before rethrowing. HTTP errors and other rejections fail immediately.
 */
export async function retryTransient<T>(
  fn: () => Promise<T>,
  options: { delaysMs?: number[]; sleep?: (ms: number) => Promise<void> } = {},
): Promise<T> {
  const delays = options.delaysMs ?? defaultDelaysMs;
  const sleep = options.sleep ?? ((ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms)));
  for (let attempt = 0; ; attempt++) {
    try {
      return await fn();
    } catch (err) {
      if (!(err instanceof TypeError) || attempt >= delays.length) throw err;
      await sleep(delays[attempt]);
    }
  }
}
