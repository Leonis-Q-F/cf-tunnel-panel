import { createContext, useContext, useRef, useState } from 'react'
import { QueryClient, useQuery } from '@tanstack/react-query'
import { toast } from 'sonner'

export const client = new QueryClient({
  defaultOptions: {
    queries: {
      retry: false,
      staleTime: 60_000,
      gcTime: 10 * 60_000,
      refetchOnWindowFocus: false,
    },
  },
})
export const prefix = '/api/v1'
export class ApiError extends Error {
  constructor(
    readonly status: number,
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
type Method = 'GET' | 'POST' | 'PUT' | 'DELETE'

const forceNext = new Set<string>()
let forceAllUntil = 0

function withRefresh(path: string, method: Method) {
  const marked = forceNext.delete(path)
  if (!marked && Date.now() > forceAllUntil) return path
  if (method !== 'GET' && !path.endsWith('/dns/check')) return path
  if (path.includes('refresh=')) return path
  return path + (path.includes('?') ? '&' : '?') + 'refresh=1'
}

export function markFresh(path?: string) {
  if (path) forceNext.add(path)
  else forceAllUntil = Date.now() + 2500
}

export async function api<T>(
  path: string,
  method: Method,
  body?: unknown,
  options?: { signal?: AbortSignal; profileId?: string; fresh?: boolean },
): Promise<T> {
  const target = options?.fresh
    ? path + (path.includes('?') ? '&' : '?') + 'refresh=1'
    : withRefresh(path, method)
  const response = await fetch(prefix + target, {
    method,
    signal: options?.signal,
    credentials: 'include',
    headers: {
      ...(options?.profileId ? { 'X-CF-Profile-ID': options.profileId } : {}),
      'Content-Type': 'application/json',
      'X-CF-Panel-Request': '1',
    },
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
  if (response.status === 409 && data?.error?.code === 'PROFILE_MISMATCH') {
    retryProfiles()
  }
  throw new ApiError(response.status, data?.error?.code, message, data?.error?.details)
}
export const ProfileScope = createContext('')
export function useProfileApi() {
  const key = useContext(ProfileScope)
  const profileId = key.split(':')[0]
  return <T>(path: string, method: Method, body?: unknown, signal?: AbortSignal, fresh?: boolean) =>
    api<T>(path, method, body, { profileId, signal, fresh })
}
export function useGet<T>(path: string, profileKey?: string, signal?: AbortSignal) {
  return useQuery({
    queryKey: [path, profileKey],
    queryFn: ({ signal: querySignal }) =>
      api<T>(path, 'GET', undefined, {
        signal: signal ? AbortSignal.any([signal, querySignal]) : querySignal,
        profileId: profileKey?.split(':')[0],
      }),
    enabled: !!path,
  })
}
export function prefetchGet<T>(path: string, profileKey?: string) {
  if (!path || !profileKey) return
  void client.prefetchQuery({
    queryKey: [path, profileKey],
    queryFn: ({ signal }) =>
      api<T>(path, 'GET', undefined, { signal, profileId: profileKey.split(':')[0] }),
    staleTime: 60_000,
  })
}

const scoped = { predicate: (q: { queryKey: readonly unknown[] }) => !!q.queryKey[1] }
export async function reloadProfiles() {
  await client.cancelQueries(scoped)
  try {
    await client.cancelQueries({ queryKey: [profilesPath] })
    await client.refetchQueries({ queryKey: [profilesPath] }, { throwOnError: true })
  } catch {
    throw new Error('刷新凭据列表失败，请重试或重新加载页面。')
  }
  client.removeQueries({ ...scoped, type: 'inactive' })
  await client.invalidateQueries(scoped)
}
export function retryProfiles() {
  void reloadProfiles().catch((error: Error) => toast.error(error.message))
}
export async function profileAction<T>(path: string, method: Exclude<Method, 'GET'>, body?: object) {
  try {
    return await api<T>(path, method, body)
  } finally {
    const audit = {
      predicate: ({ queryKey }: { queryKey: readonly unknown[] }) =>
        typeof queryKey[0] === 'string' && queryKey[0].startsWith('/audit?'),
    }
    await client.cancelQueries(audit)
    void client.invalidateQueries(audit)
  }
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
export const refresh = (force = false) => {
  if (force) markFresh()
  return client.invalidateQueries({ predicate: (q) => q.queryKey[0] !== '/auth/status' })
}
export const profilesPath = '/cloudflare/profiles'
export const encode = encodeURIComponent
