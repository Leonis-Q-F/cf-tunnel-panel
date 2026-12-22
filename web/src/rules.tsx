import { useState } from 'react'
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
  Search,
  SlidersHorizontal,
} from 'lucide-react'
import { Editor, type Target } from './editor'
import { Blank, Btn, Choice, Json, hasProbeTargets } from './shared'
import type { Config, Probe, Rule, Zone } from './types'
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
type Props = {
  url: string
  config: Config
  zones: Zone[]
  results: Record<number, Result>
  probe: (body: object, rule?: Rule) => void
  busy: boolean
  reload: () => Promise<void>
}
export function Rules({ url, config, zones, results, probe, busy, reload }: Props) {
  const [editing, edit] = useState<{ target: Target; config: Config }>()
  const [search, query] = useState('')
  const [filter, setFilter] = useState<keyof typeof filters>('')
  const { rules, catch_all, readonly } = config
  function open(target: Target) {
    edit({ target, config })
  }
  function move(index: number, step: number) {
    const order = rules.map((r) => r.index)
    order.splice(index, 1)
    order.splice(index + step, 0, index)
    open({ direct: { kind: 'reorder_rules', order } })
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
        <Btn
          disabled={busy || !hasProbeTargets(config)}
          onClick={() => probe({ probe_all_rules: true })}
          aria-label="探测全部源站"
          title="探测全部源站"
        >
          <Activity />
          <span className="probeText">{busy ? '探测中…' : '探测全部源站'}</span>
        </Btn>
        {!readonly &&
          (config.is_empty_config ? (
            <Btn primary onClick={() => open({ direct: { kind: 'initialize_empty' } })}>
              初始化空配置
            </Btn>
          ) : (
            <Btn primary onClick={() => open('add')}>
              <Plus />
              新增规则
            </Btn>
          ))}
      </div>
      <section className="tablebox" aria-label="按顺序匹配的转发规则">
        <table>
          <thead>
            <tr>
              <th>域名 / 路径</th>
              <th aria-label="转发至" />
              <th>源站地址</th>
              <th>本机探测</th>
              <th aria-label="编辑" />
            </tr>
          </thead>
          <tbody>
            {shown.map((r) => (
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
                <td className="health">
                  <button
                    className="probe"
                    aria-label={'探测 ' + r.service}
                    title={'探测 ' + r.service}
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
            ))}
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
            未匹配的请求
            <ArrowRight />
            <code>{catch_all.service.replace('http_status:', 'HTTP ')}</code>
            <span className="grow" />
            <span className="order">按列表顺序匹配</span>
            {!readonly && <Pencil />}
          </button>
        )}
      </section>
      <div className="row footer">
        <span className="grow" aria-live="polite">
          {filter || search ? '显示 ' + shown.length + ' / ' : '共 '}
          {rules.length} 条规则
        </span>
        <code>
          {config.version == null
            ? config.is_empty_config && !config.readonly
              ? '配置尚未初始化'
              : '配置版本未知'
            : '配置版本 v' + config.version}
        </code>
      </div>
      {!!config.top_level_unknown_fields?.length && (
        <details>
          <summary>保留的顶层字段（只读）</summary>
          <Json value={config.top_level_unknown_fields} />
        </details>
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
          zones={zones}
          close={() => edit(undefined)}
          reload={reload}
        />
      )}
    </>
  )
}
