import { useRef, useState } from 'react'
import { QueryClient, useQuery } from '@tanstack/react-query'
import { toast } from 'sonner'

export const client = new QueryClient({
  defaultOptions: { queries: { retry: false, staleTime: 15000, refetchOnWindowFocus: false } },
})
export const prefix = '/api/v1'
export class ApiError extends Error {
  constructor(
    readonly code: string,
    message: string,
    readonly details: unknown,
  ) {
    super(message)
  }
}
export function clearSession() {
  void client.cancelQueries({ queryKey: ['/auth/status'] })
  client.setQueryData(['/auth/status', undefined], {
    initialized: true,
    authenticated: false,
    username: '',
    requires_setup_token: false,
  })
}
export async function api<T>(
  path: string,
  method: 'GET' | 'POST' | 'PUT' | 'DELETE',
  body?: unknown,
): Promise<T> {
  const response = await fetch(prefix + path, {
    method,
    credentials: 'include',
    headers: { 'Content-Type': 'application/json', 'X-CF-Panel-Request': '1' },
    body: JSON.stringify(body),
  })
  if (response.ok) return response.json()
  const data = await response.json().catch(() => null)
  if (response.status === 401 && !['/auth/status', '/auth/setup', '/auth/login'].includes(path))
    clearSession()
  const message =
    response.status === 429
      ? '请求过于频繁，请稍后再试。'
      : data?.error?.message || '请求失败，HTTP ' + response.status
  throw new ApiError(data?.error?.code, message, data?.error?.details)
}
export function useGet<T>(path: string, scope?: string) {
  return useQuery({ queryKey: [path, scope], queryFn: () => api<T>(path, 'GET'), enabled: !!path })
}
export function useAction() {
  const [busy, setBusy] = useState(false)
  const lock = useRef(false)
  async function run(action: () => Promise<void>) {
    if (lock.current) return
    lock.current = true
    setBusy(true)
    try {
      await action()
    } catch (error) {
      toast.error(error instanceof Error ? error.message : '请求失败，请重试')
    } finally {
      setBusy(false)
      lock.current = false
    }
  }
  return { busy, run }
}
export const refresh = () =>
  client.invalidateQueries({ predicate: (q) => q.queryKey[0] !== '/auth/status' })
export const profilesPath = '/cloudflare/profiles'
export const encode = encodeURIComponent
