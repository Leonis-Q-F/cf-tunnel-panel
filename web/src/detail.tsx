import { useCallback, useEffect, useState } from 'react'
import { useParams, useNavigate } from 'react-router-dom'
import { ChevronDown, Copy, RefreshCw } from 'lucide-react'
import { toast } from 'sonner'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { useProfileApi, client, encode, useAction, useGet } from './api'
import { Art, Cloudflare } from './art'
import { Rules } from './rules'
import { Backups } from './changes'
import { DNS } from './dns'
import { Local, Process, Remote } from './runner'
import { OriginFields, originPatch } from './origin'
import {
  Blank,
  Btn,
  Choice,
  Failure,
  Health,
  Loading,
  Modal,
  Notice,
  Panel,
  RunnerTag,
  Tag,
  TextField,
  hasProbeTargets,
  modes,
  sources,
  value,
} from './shared'
import type { Detail, Probe, Rule, Runner, Tunnel, Zone } from './types'

type Props = { base: string; profileKey: string; tunnels: Tunnel[]; zones: Zone[] }
export default function TunnelDetail({ base, profileKey, tunnels, zones }: Props) {
  const { tunnelId } = useParams()
  const url = base + '/' + encode(tunnelId ?? '')
  const q = useGet<Detail>(url, profileKey)
  const status = useCallback(
    (runner: Runner) =>
      client.setQueryData<Detail>([url, profileKey], (old) => old && { ...old, runner }),
    [url, profileKey],
  )
  const [tab, setTab] = useState('rules')
  const [connections, show] = useState(false)
  const { refetch } = q
  useEffect(() => {
    if (!connections && !['local', 'health'].includes(tab)) return
    const id = setInterval(() => {
      if (!document.hidden) void refetch()
    }, 15000)
    return () => clearInterval(id)
  }, [connections, tab, refetch])
  const nav = useNavigate()
  if (!q.data) return q.error ? <Failure error={q.error} retry={refetch} /> : <Loading />
  const { tunnel: t, config_state: state, runner } = q.data
  const connectorCount = new Set((t.connectors ?? []).map((c) => c.client_id || c.id)).size
  const config = {
    ...state,
    rules: state.rules ?? [],
    readonly: state.readonly || t.config_src !== 'cloudflare' || state.source !== 'cloudflare',
  }
  const reload = async () => {
    await refetch({ throwOnError: true })
  }
  const short: Record<string, string> = {
    rules: '规则',
    dns: 'DNS',
    local: '连接器',
    backups: '备份',
    health: '健康',
  }
  const labels = {
    rules: '转发规则',
    dns: 'DNS 解析',
    local: '本机连接器',
    backups: '备份与回滚',
    health: '健康与探测',
  }
  return (
    <>
      <section className="hero">
        <Art />
        <div className="min-w-0">
          <div className="row title">
            <div className="picker">
              <h1>{t.name}</h1>
              <ChevronDown />
              <Choice
                label="切换隧道"
                options={Object.fromEntries([...tunnels, t].map((x) => [x.id, x.name]))}
                value={t.id}
                onChange={(e) => nav('/tunnels/' + encode(e.target.value))}
              />
            </div>
            <Health status={t.status} />
          </div>
          <div className="row info">
            <span>
              <Cloudflare />
              Cloudflare Tunnel
            </span>
            ·
            <button className="link" onClick={() => show(true)}>
              {t.connections_unknown ? (
                t.connections_warning
              ) : (
                <>
                  {connectorCount} 个连接器 · {t.active_connection_count} 个连接
                </>
              )}
            </button>
            · {modes[runner.mode]}
          </div>
          <div className="row meta">
            <Tag>{sources[t.config_src] ?? (t.remote_config ? '远程托管（只读）' : '来源未知')}</Tag>
            <RunnerTag runner={runner} />
            <button
              className="uuid"
              title={t.id}
              aria-label="复制隧道 UUID"
              onClick={() =>
                void (navigator.clipboard?.writeText(t.id) ?? Promise.reject())
                  .then(() => toast.success('已复制 UUID'))
                  .catch(() => toast.error('复制失败，请手动复制'))
              }
            >
              <code>{t.id}</code>
              <Copy />
            </button>
            <Btn variant="ghost" size="icon-xs" title="刷新配置" onClick={() => void refetch()}>
              <RefreshCw className={q.isFetching ? 'animate-spin' : ''} />
            </Btn>
          </div>
        </div>
      </section>
      {connections && (
        <Modal wide title="远端连接器" close={() => show(false)}>
          <Remote data={t} />
        </Modal>
      )}
      <Failure error={q.error} retry={refetch} />
      {config.readonly && (
        <Notice>
          {t.config_src === 'local'
            ? '本地配置只读。当前版本仅读写远程托管配置，不改写本地 config.yml。'
            : state.readonly_reason || '未能读取可编辑的远程配置，请检查权限后刷新。'}
        </Notice>
      )}
      <Tabs value={tab} onValueChange={setTab}>
        <TabsList className="tabs" variant="line" aria-label="隧道详情">
          {Object.entries(labels).map(([key, name]) => (
            <TabsTrigger key={key} value={key} aria-label={name}>
              <span className="fullName">{name}</span>
              <span className="shortName">{short[key]}</span>
              {key === 'rules' && <span className="count">{config.rules.length}</span>}
            </TabsTrigger>
          ))}
        </TabsList>
        <Probes
          key={state.config_hash}
          url={url}
          config={config}
          runner={runner}
          tunnel={t}
          zones={zones}
          reload={reload}
        />
        <TabsContent value="dns">
          <DNS url={url} hash={config.config_hash} readonly={config.readonly} />
        </TabsContent>
        <TabsContent value="local">
          {t.config_src !== 'cloudflare' ? (
            <Remote data={t} />
          ) : (
            <Local url={url} data={t} runner={runner} onStatus={status} />
          )}
        </TabsContent>
        <TabsContent value="backups">
          <Backups url={url} readonly={config.readonly} reload={reload} />
        </TabsContent>
      </Tabs>
    </>
  )
}
function Probes({
  url,
  config,
  runner,
  tunnel,
  zones,
  reload,
}: {
  url: string
  config: Detail['config_state']
  runner: Runner
  tunnel: Tunnel
  zones: Zone[]
  reload: () => Promise<void>
}) {
  const { run, busy } = useAction()
  const api = useProfileApi()
  const [report, setReport] = useState<Probe>()
  const [results, set] = useState<Record<number, Probe['results'][number]>>({})
  function probe(
    body: { probe_all_rules?: boolean; service?: string; origin_request?: object },
    rule?: Rule,
  ) {
    void run(async () => {
      const res = await api<Probe>(url + '/probe', 'POST', body)
      setReport(res)
      if (rule && res.results?.[0]) set({ ...results, [rule.index]: res.results[0] })
      if (body.probe_all_rules) {
        const next: typeof results = {}
        for (const r of config.rules) {
          const result = res.results?.find(
            (x) => x.hostname === r.hostname && x.path === r.path && x.service === r.service,
          )
          if (result) next[r.index] = result
        }
        set(next)
      }
      toast.success('已探测 ' + (res.results?.length ?? 0) + ' 个源站')
    })
  }
  return (
    <>
      <TabsContent value="rules">
        <Rules {...{ url, config, zones, results, probe, busy, reload }} />
      </TabsContent>
      <TabsContent value="health">
        <div className="stack">
          <Panel>
            <div className="row">
              <h2>隧道健康状态</h2>
              <Health status={tunnel.status} />
            </div>
            <Process runner={runner} />
          </Panel>
          <Remote data={tunnel} />
          <Panel>
            <div className="row">
              <h2 className="grow">源站连通性</h2>
              <Btn
                primary
                disabled={!hasProbeTargets(config) || busy}
                onClick={() => probe({ probe_all_rules: true })}
              >
                探测全部源站
              </Btn>
            </div>
            <p>{report?.note || '探测在面板运行环境中执行，localhost 和 127.0.0.1 指向容器自身。'}</p>
            <form
              className="stack"
              onSubmit={(e) => {
                e.preventDefault()
                const f = new FormData(e.currentTarget)
                probe({
                  service: value(f, 'service'),
                  origin_request: originPatch(f).origin_request_patch,
                })
              }}
            >
              <TextField
                label="自定义服务地址"
                name="service"
                required
                placeholder="https://app.internal:443"
              />
              <details>
                <summary>高级设置</summary>
                <div className="columns">
                  <OriginFields probe />
                </div>
              </details>
              <Btn type="submit" disabled={busy}>
                {busy ? '探测中…' : '探测自定义源站'}
              </Btn>
            </form>
            {report?.results?.length ? (
              report.results.map((r, i) => (
                <div key={i} className="item">
                  <div className="row">
                    <Tag tone={r.reachable ? 'good' : 'warn'}>{r.reachable ? '正常' : '异常'}</Tag>
                    <code>
                      {r.is_catch_all ? '兜底规则' : r.hostname + r.path} → {r.service}
                    </code>
                  </div>
                  <p>
                    {r.protocol} · {r.latency_ms} ms · HTTP {r.status_code || '—'} · TLS{' '}
                    {r.tls_verified ? '已验证' : r.protocol === 'https' ? '未验证' : '不适用'} · IP{' '}
                    {r.resolved_ip || '—'}
                  </p>
                  <Notice>{r.error}</Notice>
                </div>
              ))
            ) : (
              <Blank>— 未探测</Blank>
            )}
          </Panel>
        </div>
      </TabsContent>
    </>
  )
}
