import type { UseQueryResult } from '@tanstack/react-query'
import { useState } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { Activity, Box, ChevronRight, KeyRound, Plus, RefreshCw, Server, Trash2 } from 'lucide-react'
import { toast } from 'sonner'
import {
  api,
  ApiError,
  encode,
  markFresh,
  prefetchGet,
  refresh,
  retryProfiles,
  useProfileApi,
  useAction,
  useGet,
} from './api'
import {
  Blank,
  Btn,
  Check,
  Choice,
  Failure,
  Health,
  Input,
  Json,
  Loading,
  Modal,
  Notice,
  Panel,
  RunnerTag,
  Tag,
  TextField,
  date,
  health,
  modes,
  displaySource,
  sourceLabel,
  sources,
  tones,
  value,
} from './shared'
import type { Account, Audit, Detail, Info, Items, Profile, Tunnel, TunnelList } from './types'

export function CreateTunnel({
  base,
  profileId,
  close,
}: {
  base: string
  profileId: string
  close: () => void
}) {
  const [local, setLocal] = useState(false)
  const { run, busy } = useAction()
  const navigate = useNavigate()
  return (
    <Modal
      title="新建隧道"
      close={close}
      busy={busy}
      description="创建由 Cloudflare 托管的隧道，可按需在本机运行连接器。"
    >
      <form
        className="stack"
        onSubmit={(e) => {
          e.preventDefault()
          const f = new FormData(e.currentTarget)
          void run(async () => {
            const result = await api<{
              tunnel: Tunnel
              tunnel_token_saved: boolean
              warnings: string[]
            }>(
              base,
              'POST',
              {
                name: value(f, 'name'),
                mode: local ? 'manage_and_run' : 'manage_only',
                auto_start: f.has('auto'),
                save_tunnel_token: local,
              },
              { profileId },
            )
            close()
            void refresh()
            navigate('/tunnels/' + encode(result.tunnel.id))
            if (result.warnings?.length) toast.warning(result.warnings.join(' '))
            else if (local && !result.tunnel_token_saved)
              toast.warning('请在本机连接器中配置 Tunnel Token')
          })
        }}
      >
        <TextField label="隧道名称" required name="name" placeholder="nas-prod" />
        <Choice
          label="运行模式"
          options={modes}
          onChange={(e) => setLocal(e.target.value === 'manage_and_run')}
        />
        {local && (
          <>
            <p>创建时自动保存该隧道的连接令牌。</p>
            <Check name="auto">容器启动时自动运行</Check>
          </>
        )}
        <Btn type="submit" primary disabled={busy}>
          创建隧道
        </Btn>
      </form>
    </Modal>
  )
}
function DeleteTunnel({ tunnel, base, close }: { tunnel: Tunnel; base: string; close: () => void }) {
  const api = useProfileApi()
  const [cleanup, set] = useState(false)
  const { run, busy } = useAction()
  return (
    <Modal title="删除隧道" close={close} busy={busy}>
      <strong>{tunnel.name}</strong>
      <code>{tunnel.id}</code>
      <Notice error>
        删除后无法恢复，并将同时停止本机连接器。
        {tunnel.connections_unknown
          ? tunnel.connections_warning
          : tunnel.active_connection_count > 0 &&
            '当前有 ' + tunnel.active_connection_count + ' 个活跃连接，删除会中断服务。'}
      </Notice>
      <Check checked={cleanup} onChange={(e) => set(e.target.checked)}>
        同时清理远端连接（会断开现有连接器）
      </Check>
      <Btn
        danger
        disabled={busy}
        onClick={() =>
          void run(async () => {
            try {
              await api(base + '/' + encode(tunnel.id) + '?cleanup_connections=' + cleanup, 'DELETE')
            } catch (error) {
              if (
                error instanceof ApiError &&
                (error.details as { connections_cleaned?: boolean } | null)?.connections_cleaned === true
              ) {
                close()
                void refresh()
              }
              throw error
            }
            close()
            void refresh()
            toast.success('已删除隧道')
          })
        }
      >
        确认删除
      </Btn>
    </Modal>
  )
}
const actions: Record<string, string> = {
  'auth/login': '登录面板',
  'auth/setup': '初始化管理员',
  'auth/logout': '退出登录',
  'auth/password': '修改密码',
  'cloudflare/profiles': '添加凭据',
  'cloudflare/profiles/{id}': '管理凭据',
  'cloudflare/profiles/{id}/verify': '验证凭据',
  'accounts/{account}/tunnels': '新建隧道',
  'accounts/{account}/tunnels/{tunnel}': '删除隧道',
  'config/preview': '预览配置',
  config: '更新配置',
  'dns/check': '检查 DNS',
  'dns/cname': '创建代理 CNAME',
  runner: '更新连接器设置',
  'runner/start': '启动连接器',
  'runner/restart': '重启连接器',
  'runner/stop': '停止连接器',
  'backups/{backup}/preview': '对比备份',
  'backups/{backup}/rollback': '回滚配置',
  probe: '探测源站',
}
function auditName(action: string) {
  const path = action
    .replace(/^(POST|PUT|DELETE) /, '')
    .replace('/api/v1/', '')
    .replace('accounts/{account}/tunnels/{tunnel}/', '')
  return actions[path] ?? action
}
export function Timeline({ limit }: { limit: number }) {
  const q = useGet<Items<Audit>>('/audit?limit=' + limit)
  return (
    <Panel>
      <h2>最近操作</h2>
      <Failure error={q.error} retry={q.refetch} />
      {q.isLoading ? (
        <Loading />
      ) : q.data?.items?.length ? (
        <ol className="timeline">
          {q.data.items.map((a) => (
            <li key={a.id}>
              <details>
                <summary>
                  {auditName(a.action)}{' '}
                  {a.detail && 'success' in a.detail && a.detail.success === false && (
                    <Tag tone="bad">失败</Tag>
                  )}
                </summary>
                <code>
                  {a.action} · {a.resource_type} {a.resource_id}
                </code>
                <Json value={a.detail} />
              </details>
              <p>
                {date(a.created_at)} · {a.actor}
              </p>
            </li>
          ))}
        </ol>
      ) : (
        !q.error && <Blank>暂无审计记录</Blank>
      )}
    </Panel>
  )
}
type ListStatus = { message: string; retry?: () => unknown; loading?: boolean }
export function listStatus(
  profiles: UseQueryResult,
  accounts: UseQueryResult,
  tunnels: UseQueryResult,
  active: boolean,
  selected: boolean,
): ListStatus | undefined {
  if (profiles.error) return { message: '凭据列表读取失败，请重试。', retry: retryProfiles }
  if (profiles.isPending) return { message: '正在读取凭据…', loading: true }
  if (!active) return { message: '尚未启用 Cloudflare 凭据。' }
  if (accounts.error)
    return { message: '账号读取失败，请检查账号权限或默认账号 ID。', retry: accounts.refetch }
  if (accounts.isPending) return { message: '正在读取账号…', loading: true }
  if (!selected) return { message: '未选择账号，请配置默认账号 ID 或检查账号读取权限。' }
  if (tunnels.error) {
    const status = tunnels.error instanceof ApiError ? tunnels.error.status : 0
    const message =
      status === 403
        ? '无权读取隧道，请检查当前账号的隧道权限。'
        : status === 400
          ? '凭据未启用或账号无效，请检查设置。'
          : '隧道列表请求失败，请检查网络或稍后重试。'
    return { message, retry: tunnels.refetch }
  }
  if (tunnels.isPending) return { message: '正在读取隧道…', loading: true }
}
function authorization(profiles: UseQueryResult<Items<Profile>>, authorized: boolean) {
  if (profiles.isPending) return '读取中…'
  if (profiles.isError) return profiles.data ? '刷新失败' : '读取失败'
  if (!profiles.data.items.length) return '未配置'
  if (!profiles.data.items.some((p) => p.is_active)) return '未启用'
  return authorized ? '已授权' : '待验证'
}

type DashboardProps = {
  statusInfo?: ListStatus
  account?: Account
  multiple: boolean
  tunnels: UseQueryResult<TunnelList>
  overview: boolean
  reliable: boolean
  items: Tunnel[]
  base: string
  profileKey: string
  profiles: UseQueryResult<Items<Profile>>
  create: () => void
  loading: boolean
  accountCount?: number
  zoneCount?: number
  authorized: boolean
}
export function Dashboard({
  statusInfo,
  account,
  multiple,
  tunnels,
  overview,
  reliable,
  items,
  base,
  profileKey,
  profiles,
  create,
  loading,
  accountCount,
  zoneCount,
  authorized,
}: DashboardProps) {
  const { data: info, error, refetch } = useGet<Info>('/system/info')
  const [search, query] = useState('')
  const [status, filter] = useState('')
  const [src, source] = useState('')
  const [mode, choose] = useState('')
  const [remove, setRemove] = useState<Tunnel>()
  const { busy, run } = useAction()
  const counts = Object.entries(health).map(([key, label]) => ({
    label,
    tone: tones[key as Tunnel['status']],
    count: items.filter((t) => t.status === key).length,
  }))
  const rows = overview
    ? [...items].sort((a, b) => (b.created_at ?? '').localeCompare(a.created_at ?? '')).slice(0, 6)
    : items.filter(
        (t) =>
          (t.name + ' ' + t.id).toLowerCase().includes(search.trim().toLowerCase()) &&
          (!status || status === t.status) &&
          (!src || src === displaySource(t)) &&
          (!mode || mode === t.runner?.mode),
      )
  const local = items.filter((t) => t.runner?.mode === 'manage_and_run').length
  return (
    <div className="stack page">
      <div className="row">
        <h1 className="grow">{overview ? '概览' : '隧道管理'}</h1>
        <Btn disabled={busy} onClick={() => void run(() => refresh(true))}>
          <RefreshCw className={busy ? 'animate-spin' : ''} />
          刷新
        </Btn>
        <Btn primary disabled={!base} onClick={create}>
          <Plus />
          新建隧道
        </Btn>
      </div>
      <Failure error={error} retry={refetch} />
      {statusInfo && !statusInfo.loading && (
        <Notice error={!!statusInfo.retry}>
          <div className="row">
            {items.length > 0 && '刷新失败，保留上次结果。'}
            {statusInfo.message}
            {statusInfo.retry && <Btn onClick={() => statusInfo.retry?.()}>重试</Btn>}
            <Btn asChild>
              <Link to="/settings">前往凭据与安全设置</Link>
            </Btn>
          </div>
        </Notice>
      )}
      <Notice>{tunnels.data?.warnings?.join(' ')}</Notice>
      {overview && (
        <div className="metrics">
          <Panel>
            <h3>
              <KeyRound />
              API 授权
            </h3>
            <strong>{authorization(profiles, authorized)}</strong>
            <p>
              {accountCount ?? '—'} 个授权账号 {zoneCount ?? '—'} 个域名
            </p>
          </Panel>
          <Panel>
            <h3>
              <Activity />
              隧道健康
            </h3>
            <strong>{loading ? '…' : reliable ? items.length : '—'}</strong>
            <div className="distribution">
              {counts.map(
                (c) => c.count > 0 && <i key={c.label} className={c.tone} style={{ flex: c.count }} />,
              )}
            </div>
            <div className="row">
              {reliable &&
                counts.map((c) => (
                  <small key={c.label}>
                    {c.label} {c.count}
                  </small>
                ))}
            </div>
          </Panel>
          <Panel>
            <h3>
              <Server />
              本机运行中
            </h3>
            <strong>{info?.active_local_runners ?? '—'}</strong>
            {reliable && (
              <p>
                当前账号 · 仅管理 {items.length - local} 本机运行 {local}
              </p>
            )}
          </Panel>
          <Panel>
            <h3>
              <Box />
              运行环境
            </h3>
            <strong>{info ? info.os + '/' + info.arch : '—'}</strong>
            <p>
              {!info
                ? '—'
                : info.cloudflared_available
                  ? info.cloudflared_version || 'cloudflared 可用，版本未知'
                  : 'cloudflared 未就绪'}
            </p>
          </Panel>
        </div>
      )}
      <div className={overview ? 'split' : ''}>
        <Panel>
          {overview ? (
            <div className="row">
              <h2 className="grow">最近隧道</h2>
              <Link className="link" to="/tunnels">
                查看全部
              </Link>
            </div>
          ) : (
            <div className="row">
              <Input
                type="search"
                aria-label="搜索隧道"
                className="flex-1 min-w-40"
                placeholder="搜索名称或 UUID"
                value={search}
                onChange={(e) => query(e.target.value)}
              />
              {(
                [
                  ['健康状态', health, filter, status],
                  ['配置来源', sources, source, src],
                  ['运行模式', modes, choose, mode],
                ] as const
              ).map(([label, opts, set, selected]) => (
                <Choice
                  key={label}
                  value={selected}
                  label={label}
                  options={{ '': '全部' + label, ...opts }}
                  onChange={(e) => set(e.target.value)}
                />
              ))}
            </div>
          )}
          {statusInfo?.loading ? (
            <>
              <Loading />
              {statusInfo.message}
            </>
          ) : !rows.length && items.length > 0 ? (
            <Blank>
              没有符合条件的隧道{' '}
              <Btn
                onClick={() => {
                  query('')
                  filter('')
                  source('')
                  choose('')
                }}
              >
                清空筛选
              </Btn>
            </Blank>
          ) : !items.length ? (
            !statusInfo &&
            tunnels.isSuccess &&
            base && (
              <div className="stack text-center">
                <h3 className="justify-center">
                  {tunnels.data.list_complete === false ? '列表读取不完整' : '暂无隧道'}
                </h3>
                <p>
                  当前凭据 {tunnels.data.profile_name} · 账号 {account?.name} <code>{account?.id}</code>
                </p>
                {multiple && <p>请通过左侧账号菜单切换账号后查看。</p>}
                <div className="row justify-center">
                  <Btn
                    onClick={() => {
                      markFresh(base)
                      void tunnels.refetch()
                    }}
                  >
                    刷新列表
                  </Btn>
                  <Btn primary onClick={create}>
                    新建隧道
                  </Btn>
                </div>
              </div>
            )
          ) : (
            <div className="scroll">
              <table>
                <thead>
                  <tr>
                    <th>隧道名称</th>
                    <th>健康状态</th>
                    <th>活跃连接</th>
                    {!overview && <th>配置来源</th>}
                    <th>本机模式</th>
                    <th>操作</th>
                  </tr>
                </thead>
                <tbody>
                  {rows.map((t) => (
                    <tr key={t.id}>
                      <td>
                        <Link
                          className="link"
                          to={'/tunnels/' + encode(t.id)}
                          onMouseEnter={() => prefetchGet<Detail>(base + '/' + encode(t.id), profileKey)}
                          onFocus={() => prefetchGet<Detail>(base + '/' + encode(t.id), profileKey)}
                        >
                          {t.name}
                        </Link>
                        {!overview && (
                          <p>
                            <code>{t.id}</code>
                          </p>
                        )}
                      </td>
                      <td>
                        <Health status={t.status} />
                      </td>
                      <td>
                        {t.connections_unknown ? t.connections_warning : t.active_connection_count}
                      </td>
                      {!overview && (
                        <td>
                          <Tag>{sourceLabel(t)}</Tag>
                        </td>
                      )}
                      <td>
                        {t.runner ? modes[t.runner.mode] : '未知'}
                        {!overview && t.runner && (
                          <div>
                            <RunnerTag runner={t.runner} />
                          </div>
                        )}
                      </td>
                      <td>
                        {overview ? (
                          <Link aria-label={'查看 ' + t.name} to={'/tunnels/' + encode(t.id)}>
                            <ChevronRight />
                          </Link>
                        ) : (
                          <Btn
                            variant="ghost"
                            disabled={t.config_src !== 'cloudflare'}
                            title={'删除 ' + t.name}
                            onClick={() => setRemove(t)}
                          >
                            <Trash2 />
                            删除
                          </Btn>
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </Panel>
        {overview && <Timeline limit={6} />}
      </div>
      {remove && <DeleteTunnel base={base} tunnel={remove} close={() => setRemove(undefined)} />}
    </div>
  )
}
