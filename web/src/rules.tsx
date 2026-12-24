import { useMemo, useState } from 'react'
import {
  Activity,
  ArrowDown,
  ArrowRight,
  ArrowUp,
  ChevronDown,
  Folder,
  GitBranch,
  Globe,
  Image,
  LockKeyhole,
  Pencil,
  PlayCircle,
  Plus,
  RefreshCw,
  Search,
  SlidersHorizontal,
} from 'lucide-react'
import { toast } from 'sonner'
import { ApiError, useAction, useProfileApi } from './api'
import { DNSModal, dnsLabels, isDnsConflict, useRuleDNS } from './dns'
import { Editor, type Target } from './editor'
import { Blank, Btn, Choice, hasProbeTargets } from './shared'
import type { Config, DNSResult, Probe, Rule, Zone } from './types'
import { probeOptions } from './origin'

type Result = Probe['results'][number]
function status(r?: Result) {
  if (!r) return 'none'
  if (r.reachable) return 'ok'
  return r.error.includes('超时') || /timeout|timed out|deadline/i.test(r.error) ? 'timeout' : 'error'
}
const filters = { '': '全部状态', ok: '正常', timeout: '超时', error: '异常', none: '未探测' }
const services = [
  [/photo|image|pic/, Image, 'photos'],
  [/drive|file|doc/, Folder, 'files'],
  [/git|code/, GitBranch, 'git'],
  [/status|monitor|grafana/, Activity, 'monitor'],
  [/media|video/, PlayCircle, 'media'],
] as const

function Service({ host }: { host: string }) {
  const service = services.find(([pattern]) => pattern.test(host))
  const Icon = service?.[1] ?? Globe
  const tone = service?.[2] ?? 'web'
  return (
    <span className={'service ' + tone}>
      <Icon />
    </span>
  )
}
export function ResultLabel({ result }: { result?: Result }) {
  const state = status(result)
  return (
    <span className={'result ' + state}>
      {state === 'none' ? '— ' : ''}
      {filters[state]}
      {result && (
        <>
          {' '}
          · {result.latency_ms} ms
          <small>
            {result.status_code ? 'HTTP ' + result.status_code : ''}{' '}
            {result.protocol === 'https' ? (result.tls_verified ? 'TLS 已验证' : 'TLS 未验证') : ''}
            {result.error}
          </small>
        </>
      )}
    </span>
  )
}

function dnsTone(item?: DNSResult) {
  if (!item) return 'neutral'
  if (item.status === 'matched') return 'good'
  if (isDnsConflict(item.status)) return 'bad'
  if (item.status === 'missing') return 'warn'
  return 'neutral'
}

type Props = {
  url: string
  profileKey: string
  config: Config
  zones: Zone[]
  results: Record<number, Result>
  probe: (body: object, rule?: Rule) => void
  busy: boolean
  reload: () => Promise<void>
}
export function Rules({ url, profileKey, config, zones, results, probe, busy, reload }: Props) {
  const api = useProfileApi()
  const { run: runDNS, busy: dnsBusy } = useAction()
  const [editing, edit] = useState<{ target: Target; config: Config }>()
  const [dnsDetail, setDnsDetail] = useState<DNSResult>()
  const [search, query] = useState('')
  const [filter, setFilter] = useState<keyof typeof filters>('')
  const { rules, catch_all, readonly } = config

  const hostnames = useMemo(
    () => rules.map((r) => r.hostname).filter((h) => h && h !== '*'),
    [rules],
  )
  const dns = useRuleDNS(url, hostnames)

  function open(target: Target) {
    edit({ target, config })
  }
  function move(index: number, step: number) {
    const order = rules.map((r) => r.index)
    order.splice(index, 1)
    order.splice(index + step, 0, index)
    open({ direct: { kind: 'reorder_rules', order } })
  }
  async function quickCreateDNS(item: DNSResult) {
    try {
      const res = await api<{ created: boolean }>(url + '/dns/cname', 'POST', {
        hostname: item.hostname,
        zone_id: item.zone_id,
      })
      toast.success(res.created ? `已为 ${item.hostname} 创建代理 CNAME` : 'DNS 解析已就绪')
      await dns.refreshDNS()
    } catch (err) {
      if (!(err instanceof ApiError) || err.code !== 'DNS_CONFLICT') throw err
      setDnsDetail({
        ...item,
        ...(err.details as Partial<DNSResult>),
        message: err.message,
        can_create_cname: false,
      })
    }
  }
  const shown = rules.filter(
    (r) =>
      (!filter || status(results[r.index]) === filter) &&
      (r.hostname + r.path + ' ' + r.service).toLowerCase().includes(search.trim().toLowerCase()),
  )
  return (
    <>
      <div className="toolrow">
        <label className="search">
          <Search />
          <input
            type="search"
            placeholder="搜索域名或源站"
            aria-label="搜索域名、路径或源站"
            value={search}
            onChange={(e) => query(e.target.value)}
          />
        </label>
        <label className={filter ? 'filter on' : 'filter'}>
          <SlidersHorizontal />
          <span>{filters[filter]}</span>
          <ChevronDown />
          <Choice
            label="按源站探测状态筛选"
            options={filters}
            value={filter}
            onChange={(e) => setFilter(e.target.value as keyof typeof filters)}
          />
        </label>
        <div className="grow" />
        {hostnames.length > 0 && (
          <Btn
            variant="outline"
            disabled={dns.isFetching || dnsBusy}
            onClick={() => void dns.refreshDNS()}
            title="刷新 DNS 状态"
            aria-label="刷新 DNS 状态"
          >
            <RefreshCw className={dns.isFetching ? 'animate-spin' : ''} />
            <span className="probeText">刷新 DNS</span>
          </Btn>
        )}
        <Btn
          disabled={busy || !hasProbeTargets(config)}
          onClick={() => probe({ probe_all_rules: true })}
          aria-label="检测连通性"
          title="检测全部源站连通性"
        >
          <Activity />
          <span className="probeText">{busy ? '检测中…' : '检测连通性'}</span>
        </Btn>
        {!readonly &&
          (config.is_empty_config ? (
            <Btn primary onClick={() => open({ direct: { kind: 'initialize_empty' } })}>
              初始化配置
            </Btn>
          ) : (
            <Btn primary onClick={() => open('add')}>
              <Plus />
              新增规则
            </Btn>
          ))}
      </div>
      <section className="tablebox" aria-label="转发规则列表">
        <table>
          <thead>
            <tr>
              <th>域名 / 路径</th>
              <th aria-label="转发至" />
              <th>源站地址</th>
              <th>DNS</th>
              <th>源站状态</th>
              <th aria-label="操作" />
            </tr>
          </thead>
          <tbody>
            {shown.map((r) => {
              const hostKey = r.hostname.trim().toLowerCase()
              const dnsItem = hostKey && hostKey !== '*' ? dns.byHost.get(hostKey) : undefined
              const tone = dnsTone(dnsItem)
              const canQuickCreate = !readonly && dnsItem?.status === 'missing' && dnsItem.can_create_cname
              return (
                <tr
                  key={r.index}
                  onClick={(e) => {
                    if (!readonly && e.target instanceof Element && !e.target.closest('button')) open(r)
                  }}
                >
                  <th scope="row">
                    <button
                      className="host"
                      disabled={readonly}
                      onClick={() => open(r)}
                      aria-label={'编辑 ' + r.hostname + r.path}
                    >
                      <Service host={r.hostname} />
                      <span className="domain">
                        {r.hostname || '*'}
                        <span className="path">{r.path}</span>
                      </span>
                    </button>
                  </th>
                  <td className="flow">
                    <ArrowRight />
                  </td>
                  <td className="origin">
                    <code>{r.service}</code>
                  </td>
                  <td className="dns-cell">
                    {!r.hostname || r.hostname === '*' ? (
                      <span className="muted">—</span>
                    ) : dns.isLoading && !dnsItem ? (
                      <span className="dns-pill neutral">检测中…</span>
                    ) : dnsItem ? (
                      <button
                        className={'dns-pill ' + tone}
                        disabled={dnsBusy}
                        title={
                          canQuickCreate
                            ? '点击一键创建代理 CNAME'
                            : dnsItem.message || dnsLabels[dnsItem.status]
                        }
                        onClick={() => {
                          if (canQuickCreate) void runDNS(() => quickCreateDNS(dnsItem))
                          else setDnsDetail(dnsItem)
                        }}
                      >
                        <i className="dot" />
                        <span>{canQuickCreate ? '未配置 · 点击创建' : dnsLabels[dnsItem.status]}</span>
                      </button>
                    ) : (
                      <span className="muted">—</span>
                    )}
                  </td>
                  <td className="health">
                    <button
                      className="probe"
                      aria-label={'检测 ' + r.service}
                      title={'检测 ' + r.service}
                      disabled={busy}
                      onClick={() =>
                        probe({ service: r.service, origin_request: probeOptions(r.origin_request) }, r)
                      }
                    >
                      <ResultLabel result={results[r.index]} />
                    </button>
                  </td>
                  <td className="action">
                    {!readonly && (
                      <div>
                        <button title="上移" disabled={!r.index} onClick={() => move(r.index, -1)}>
                          <ArrowUp />
                        </button>
                        <button
                          title="下移"
                          disabled={r.index === rules.length - 1}
                          onClick={() => move(r.index, 1)}
                        >
                          <ArrowDown />
                        </button>
                        <Pencil />
                      </div>
                    )}
                  </td>
                </tr>
              )
            })}
          </tbody>
        </table>
        {!shown.length && (
          <Blank>
            {!rules.length ? '暂无转发规则' : '未找到匹配规则'}
            {(filter || search) && (
              <Btn
                variant="link"
                onClick={() => {
                  query('')
                  setFilter('')
                }}
              >
                清除筛选
              </Btn>
            )}
          </Blank>
        )}
        {catch_all?.service && (
          <button className="tail" disabled={readonly} onClick={() => open('fallback')}>
            <LockKeyhole />
            默认兜底
            <ArrowRight />
            <code>{catch_all.service.replace('http_status:', 'HTTP ')}</code>
            <span className="grow" />
            <span className="order">按顺序匹配</span>
            {!readonly && <Pencil />}
          </button>
        )}
      </section>
      <div className="row footer">
        <span className="grow" aria-live="polite">
          {filter || search ? '显示 ' + shown.length + ' / ' : '共 '}
          {rules.length} 条规则
        </span>
        {dns.targetCname && (
          <span className="muted">
            CNAME 目标 <code>{dns.targetCname}</code>
          </span>
        )}
        <code>
          {config.version == null
            ? config.is_empty_config && !config.readonly
              ? '待初始化'
              : '版本未知'
            : 'v' + config.version}
        </code>
      </div>
      {dnsDetail && (
        <DNSModal
          url={url}
          item={dnsDetail}
          targetCname={dns.targetCname}
          readonly={readonly}
          onUpdated={dns.refreshDNS}
          close={() => setDnsDetail(undefined)}
        />
      )}
      {editing && (
        <Editor
          {...editing}
          failed={
            typeof editing.target === 'object' &&
            'index' in editing.target &&
            results[editing.target.index]?.reachable === false
          }
          url={url}
          profileKey={profileKey}
          zones={zones}
          close={() => edit(undefined)}
          reload={reload}
        />
      )}
    </>
  )
}
