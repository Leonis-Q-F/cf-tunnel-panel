import { useContext, useMemo, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { RefreshCw } from 'lucide-react'
import { toast } from 'sonner'
import { ProfileScope, useProfileApi, ApiError, markFresh, useAction } from './api'
import { Btn, Modal, Notice, Tag } from './shared'
import type { DNSRecord, DNSResult, Zone } from './types'

export const dnsLabels: Record<DNSResult['status'], string> = {
  matched: '已配置',
  unproxied_match: '未开启代理',
  missing: '未配置',
  zone_not_found: '未授权域名',
  permission_denied: '无权限',
  invalid_hostname: '域名无效',
  conflict_other_tunnel: '指向其他隧道',
  conflict_existing_record: '记录冲突',
}

export function isDnsConflict(status?: DNSResult['status']) {
  return !!status && (status.startsWith('conflict') || status === 'unproxied_match')
}

export function matchZone(hostname: string, zones: Zone[]) {
  const normalized = hostname.trim().replace(/\.$/, '').toLowerCase()
  if (!normalized || normalized === '*') return undefined
  const clean = normalized.replace(/^\*\./, '')
  let best: Zone | undefined
  for (const z of zones) {
    if (z.status !== 'active') continue
    const suffix = z.name.trim().replace(/\.$/, '').toLowerCase()
    if ((clean === suffix || clean.endsWith('.' + suffix)) && (!best || suffix.length > best.name.length))
      best = z
  }
  return best
}

export function useRuleDNS(url: string, hostnames: string[]) {
  const profileKey = useContext(ProfileScope)
  const api = useProfileApi()
  const unique = useMemo(
    () => [...new Set(hostnames.map((h) => h.trim()).filter((h) => h && h !== '*'))],
    [hostnames],
  )
  const keyStr = unique.join('\n')
  const path = url + '/dns/check'
  const query = useQuery({
    queryKey: [path, profileKey, keyStr],
    queryFn: ({ signal }) =>
      api<{ target_cname: string; results: DNSResult[] }>(path, 'POST', { hostnames: unique }, signal),
    enabled: unique.length > 0,
    staleTime: 60_000,
  })
  const byHost = useMemo(() => {
    const map = new Map<string, DNSResult>()
    for (const item of query.data?.results ?? []) {
      map.set(item.hostname.toLowerCase(), item)
      if (item.normalized_hostname) map.set(item.normalized_hostname.toLowerCase(), item)
    }
    return map
  }, [query.data])
  const refreshDNS = async () => {
    markFresh(path)
    return query.refetch()
  }
  return {
    ...query,
    byHost,
    targetCname: query.data?.target_cname ?? '',
    refreshDNS,
  }
}

export function DNSRecordsTable({ records }: { records?: DNSRecord[] }) {
  if (!records?.length) return null
  return (
    <div className="scroll">
      <table>
        <thead>
          <tr>
            {['类型', '名称', '内容', '代理', 'TTL'].map((k) => (
              <th key={k}>{k}</th>
            ))}
          </tr>
        </thead>
        <tbody>
          {records.map((x) => (
            <tr key={x.id}>
              <td>{x.type}</td>
              <td>
                <code>{x.name}</code>
              </td>
              <td>
                <code>{x.content}</code>
              </td>
              <td>{x.proxied ? '已代理' : '未代理'}</td>
              <td>{x.ttl}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

export function DNSConflictBody({ result }: { result: DNSResult }) {
  return (
    <div className="stack">
      <Notice error>
        {result.status === 'unproxied_match'
          ? '已存在指向当前隧道的 CNAME 记录，但未开启代理，请在 Cloudflare DNS 中启用代理。'
          : '该域名已存在冲突记录，为避免覆盖现有服务，未自动修改。请在 Cloudflare 处理后重试。'}
      </Notice>
      <DNSRecordsTable records={result.records} />
    </div>
  )
}

export function DNSModal({
  url,
  item,
  targetCname,
  readonly,
  onUpdated,
  close,
}: {
  url: string
  item: DNSResult
  targetCname: string
  readonly: boolean
  onUpdated: () => Promise<unknown>
  close: () => void
}) {
  const api = useProfileApi()
  const { busy, run } = useAction()
  const [current, setCurrent] = useState(item)
  const bad = isDnsConflict(current.status)
  async function create() {
    try {
      const res = await api<{ created: boolean }>(url + '/dns/cname', 'POST', {
        hostname: current.hostname,
        zone_id: current.zone_id,
      })
      toast.success(res.created ? '已创建代理 CNAME' : 'DNS 解析已就绪')
      await onUpdated()
      close()
    } catch (err) {
      if (!(err instanceof ApiError) || err.code !== 'DNS_CONFLICT') throw err
      setCurrent({
        ...current,
        ...(err.details as Partial<DNSResult>),
        message: err.message,
        can_create_cname: false,
      })
    }
  }
  return (
    <Modal wide title={'DNS 配置 · ' + current.hostname} close={close} busy={busy}>
      <div className="stack">
        <div className="row">
          <Tag tone={bad ? 'bad' : current.status === 'matched' ? 'good' : 'warn'}>
            {dnsLabels[current.status]}
          </Tag>
          {current.zone_name && <span className="muted">所属域名区：{current.zone_name}</span>}
          {targetCname && (
            <span className="muted">
              目标：<code>{targetCname}</code>
            </span>
          )}
        </div>
        {bad ? (
          <DNSConflictBody result={current} />
        ) : (
          <>
            <p>{current.message}</p>
            <DNSRecordsTable records={current.records} />
          </>
        )}
        <div className="row justify-end">
          <Btn
            disabled={busy}
            onClick={() =>
              void run(async () => {
                await onUpdated()
                close()
              })
            }
          >
            <RefreshCw />
            重新检测
          </Btn>
          {!readonly && !bad && current.can_create_cname && (
            <Btn primary disabled={busy} onClick={() => void run(create)}>
              一键创建代理 CNAME
            </Btn>
          )}
        </div>
      </div>
    </Modal>
  )
}
