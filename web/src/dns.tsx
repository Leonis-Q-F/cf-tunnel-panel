import { useContext, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { toast } from 'sonner'
import { ProfileScope, useProfileApi, ApiError, useAction } from './api'
import { Blank, Btn, Failure, Loading, Notice, Panel, Tag } from './shared'
import type { DNSRecord, DNSResult } from './types'
const labels = {
  matched: '已匹配本隧道',
  unproxied_match: 'DNS 冲突 · 同目标未代理',
  missing: '缺失，可按需创建',
  zone_not_found: '未找到授权 Zone',
  permission_denied: '无 Zone 权限',
  invalid_hostname: '域名无效',
  conflict_other_tunnel: 'DNS 冲突 · 指向其他隧道',
  conflict_existing_record: 'DNS 冲突 · 已有记录',
}
export function DNS({ url, hash, readonly }: { url: string; hash: string; readonly: boolean }) {
  const profileKey = useContext(ProfileScope)
  const api = useProfileApi()
  const path = url + '/dns/check'
  const q = useQuery({
    queryKey: [path, profileKey, hash],
    queryFn: ({ signal }) =>
      api<{ target_cname: string; results: DNSResult[] }>(path, 'POST', {}, signal),
    refetchOnMount: 'always',
  })
  const [conflict, block] = useState<DNSResult>()
  const { busy, run } = useAction()
  const check = async () => {
    const result = await q.refetch()
    if (!result.error) block(undefined)
  }
  async function create(r: DNSResult) {
    try {
      const res = await api<{ created: boolean }>(url + '/dns/cname', 'POST', {
        hostname: r.hostname,
        zone_id: r.zone_id,
      })
      toast.success(res.created ? '已创建代理 CNAME' : '已匹配本隧道')
      await check()
    } catch (err) {
      if (!(err instanceof ApiError) || err.code !== 'DNS_CONFLICT') throw err
      block({
        ...r,
        ...(err.details as { records: DNSRecord[] }),
        message: err.message,
        can_create_cname: false,
      })
    }
  }
  return (
    <div className="stack">
      <div className="row">
        <div className="grow">
          <h2>DNS 解析与冲突检测</h2>
          <p>
            目标 CNAME · <code>{q.data?.target_cname}</code>
          </p>
        </div>
        <Btn disabled={busy || q.isFetching} onClick={() => void check()}>
          重新检测
        </Btn>
      </div>
      <Failure error={q.error} retry={check} />
      {q.isLoading ? <Loading /> : !q.data?.results?.length && <Blank>没有可检测的域名</Blank>}
      {q.data?.results?.map((item) => {
        const r = conflict?.hostname === item.hostname ? conflict : item
        const bad = r.status.startsWith('conflict') || r.status === 'unproxied_match' || r === conflict
        return (
          <Panel key={r.normalized_hostname || r.hostname}>
            <div className="row">
              <h3 className="grow">
                <code>{r.hostname}</code>
              </h3>
              <Tag tone={bad ? 'bad' : r.status === 'matched' ? 'good' : 'warn'}>{labels[r.status]}</Tag>
              {!readonly && !bad && r.can_create_cname === true && (
                <Btn primary disabled={busy || q.isFetching} onClick={() => void run(() => create(r))}>
                  创建代理 CNAME
                </Btn>
              )}
            </div>
            <p>
              Zone · {r.zone_name || '—'} {r.message}
            </p>
            {bad && (
              <Notice error>
                {r.status === 'unproxied_match'
                  ? '同目标 CNAME 未开启代理，请在 Cloudflare 核对并启用代理。'
                  : '现有记录与隧道目标冲突，禁止静默覆盖。请在 Cloudflare 核对以下记录后重新检测。'}
              </Notice>
            )}
            {!!r.records?.length && (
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
                    {r.records.map((x) => (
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
            )}
          </Panel>
        )
      })}
    </div>
  )
}
