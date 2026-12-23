import type { UseQueryResult } from '@tanstack/react-query'
import { useState } from 'react'
import { Plus } from 'lucide-react'
import { toast } from 'sonner'
import {
  api,
  encode,
  profilesPath,
  profileAction,
  retryProfiles,
  reloadProfiles,
  refreshWorkspace,
  useAction,
  useGet,
} from './api'
import {
  Blank,
  Btn,
  Check,
  Failure,
  Modal,
  Notice,
  Panel,
  Tag,
  TextField,
  TokenNote,
  value,
} from './shared'
import type { Info, Items, Profile, PermissionResult, Verification } from './types'
import { Timeline } from './dashboard'

function Password() {
  const { run, busy } = useAction()
  return (
    <Panel>
      <h2>修改管理员密码</h2>
      <form
        className="stack"
        onSubmit={(e) => {
          e.preventDefault()
          const form = e.currentTarget
          const f = new FormData(form)
          if (f.get('next') !== f.get('confirm')) return toast.error('两次输入的新密码不一致')
          void run(async () => {
            await api('/auth/password', 'POST', {
              current_password: f.get('old'),
              new_password: f.get('next'),
            })
            form.reset()
            toast.success('密码已更新，其他会话已退出')
          })
        }}
      >
        <TextField
          type="password"
          required
          autoComplete="current-password"
          name="old"
          label="当前密码"
        />
        <TextField type="password" required autoComplete="new-password" name="next" label="新密码" />
        <TextField
          type="password"
          required
          autoComplete="new-password"
          name="confirm"
          label="确认新密码"
        />
        <Btn type="submit" disabled={busy}>
          修改密码
        </Btn>
      </form>
    </Panel>
  )
}
const statuses: Record<PermissionResult['status'], string> = {
  readable: '可读',
  read_write: '可读写',
  read_write_unconfirmed: '可读 · 写入待确认',
  read_only: '仅可读',
  partial: '部分可用',
  denied: '无权限',
  untested: '未检测',
  error: '检查失败',
}
function legacyPermissions(data: Verification): PermissionResult[] {
  return (
    [
      ['accounts', '账号'],
      ['zones', '区域 / 域名'],
      ['tunnels', '隧道'],
      ['dns', 'DNS'],
    ] as const
  ).map(([feature, label]) => {
    const ok = data.capabilities?.[feature + '_readable']
    const readOnly = feature === 'accounts' || feature === 'zones'
    return {
      feature,
      label,
      required_access: readOnly ? 'read' : 'read_write',
      status: !ok ? 'untested' : readOnly ? 'readable' : 'read_write_unconfirmed',
      read: ok ? 'allowed' : 'untested',
      write: readOnly ? 'not_required' : ok ? 'unconfirmed' : 'untested',
      scope: '当前凭据',
      detail: ok ? '旧版验证结果仅包含读取权限。' : '旧版验证结果未确认读取权限。',
    }
  })
}
function Verified({
  data,
  active,
  activate,
  busy,
}: {
  data: Verification
  active: boolean
  activate: () => void
  busy: boolean
}) {
  const permissions = data.permissions?.length ? data.permissions : legacyPermissions(data)
  return (
    <div className="stack">
      <div className="row">
        <Tag tone={active ? 'good' : 'neutral'}>{active ? '使用中' : '未启用'}</Tag>
        <Tag tone={data.token_status === 'active' ? 'good' : 'warn'}>
          {data.token_type === 'account' ? '账号令牌' : '用户令牌'} · {data.token_status}
        </Tag>
        <code className="grow">{data.token_id}</code>
        {!active && (
          <Btn primary disabled={busy} onClick={activate}>
            启用此凭据
          </Btn>
        )}
      </div>
      <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
        {permissions.map((p) => (
          <section className="permission" key={p.feature}>
            <div className="row">
              <h3>{p.label}</h3>
              <small className="grow">{p.required_access === 'read' ? '仅需读取' : '读写'}</small>
              <Tag
                tone={
                  ['readable', 'read_write'].includes(p.status)
                    ? 'good'
                    : ['error', 'denied'].includes(p.status)
                      ? 'bad'
                      : 'warn'
                }
              >
                {statuses[p.status]}
              </Tag>
            </div>
            <div>{p.scope}</div>
            <p>{p.detail}</p>
          </section>
        ))}
      </div>
      <Notice>{data.warnings?.join(' ')}</Notice>
      <h3>授权账号</h3>
      {data.accounts?.length
        ? data.accounts.map((a) => (
            <p key={a.id}>
              {a.name} <code>{a.id}</code>
            </p>
          ))
        : '未读取到账号'}
      <h3>授权域名</h3>
      {data.zones?.length
        ? data.zones.map((z) => (
            <p key={z.id}>
              <code>{z.name}</code> · {z.status} · {z.account_id}
            </p>
          ))
        : '未读取到域名'}
    </div>
  )
}
type DialogState =
  | { kind: '编辑'; profile?: Profile }
  | { kind: '删除'; profile: Profile }
  | { kind: '验证'; profile: Profile; data: Verification }
export default function Settings({ profiles }: { profiles: UseQueryResult<Items<Profile>> }) {
  const activeId = profiles.data?.items.find((p) => p.is_active)?.id
  const { data: info, error, refetch } = useGet<Info>('/system/info')
  const [dialog, show] = useState<DialogState>()
  const { run, busy } = useAction()
  const close = () => show(undefined)
  const p = dialog?.profile
  const url = (p: Profile) => profilesPath + '/' + encode(p.id)
  const save = async (path: string, method: 'POST' | 'PUT' | 'DELETE', body?: object) => {
    await profileAction(path, method, body)
    close()
    await reloadProfiles()
    toast.success('凭据已更新')
  }
  return (
    <div className="stack page">
      <h1>凭据与安全设置</h1>
      <Panel>
        <div className="row">
          <h2 className="grow">Cloudflare API Token</h2>
          <Btn primary onClick={() => show({ kind: '编辑' })}>
            <Plus />
            添加凭据
          </Btn>
        </div>
        <div className="note">
          <TokenNote />
        </div>
        {profiles.isPending && <p role="status">正在读取凭据…</p>}
        {profiles.isError && (
          <Notice error>
            <div className="row">
              凭据列表读取失败，请重试。
              <Btn size="sm" onClick={retryProfiles}>
                重试
              </Btn>
            </div>
          </Notice>
        )}
        {profiles.isSuccess && !profiles.data.items.length && <Blank>尚未添加管理凭据</Blank>}
        {profiles.data?.items.map((profile) => (
          <div className="row item" key={profile.id}>
            <div className="grow">
              <strong>{profile.name}</strong> {profile.is_active && <Tag tone="good">使用中</Tag>}
              <p>
                <code>
                  {profile.token_mask} {profile.default_account_id}
                </code>
              </p>
            </div>
            {!profile.is_active && (
              <Btn
                disabled={busy}
                onClick={() => void run(() => save(url(profile), 'PUT', { set_active: true }))}
              >
                启用
              </Btn>
            )}
            <Btn
              disabled={busy}
              onClick={() =>
                void run(async () => {
                  const data = await profileAction<Verification>(url(profile) + '/verify', 'POST', {})
                  show({ kind: '验证', profile, data })
                  const active = data.is_active ?? profile.is_active
                  if (
                    active !== profile.is_active ||
                    (data.profile_id && data.profile_id !== activeId)
                  ) {
                    await reloadProfiles()
                  } else if (active) {
                    await refreshWorkspace()
                  }
                })
              }
            >
              验证权限
            </Btn>
            <Btn onClick={() => show({ kind: '编辑', profile })}>编辑</Btn>
            <Btn variant="ghost" onClick={() => show({ kind: '删除', profile })}>
              删除
            </Btn>
          </div>
        ))}
      </Panel>
      <div className="columns">
        <Password />
        <Panel>
          <h2>系统信息</h2>
          <Failure error={error} retry={refetch} />
          {info && (
            <dl>
              {Object.entries({
                面板版本: info.version,
                操作系统: info.os + '/' + info.arch,
                'Go 版本': info.go_version,
                cloudflared:
                  info.cloudflared_version || (info.cloudflared_available ? '可用，版本未知' : '不可用'),
                数据目录: info.data_dir,
                已配置连接器: info.total_configured_runners,
                'API 地址': info.cloudflare_api_base_url,
              }).map(([k, v]) => (
                <div key={k}>
                  <dt>{k}</dt>
                  <dd>
                    <code>{v}</code>
                  </dd>
                </div>
              ))}
            </dl>
          )}
        </Panel>
      </div>
      <Timeline limit={50} />
      {dialog && (
        <Modal
          wide={dialog.kind === '验证'}
          busy={busy}
          title={(p ? dialog.kind : '添加') + '凭据 ' + (p?.name ?? '')}
          close={close}
        >
          {dialog.kind === '验证' ? (
            <Verified
              data={dialog.data}
              active={dialog.data.is_active ?? dialog.profile.is_active}
              busy={busy}
              activate={() => void run(() => save(url(dialog.profile), 'PUT', { set_active: true }))}
            />
          ) : dialog.kind === '删除' ? (
            <>
              <Notice error>删除后面板将失去此凭据的管理权限。</Notice>
              <Btn
                danger
                disabled={busy}
                onClick={() => void run(() => save(url(dialog.profile), 'DELETE'))}
              >
                确认删除
              </Btn>
            </>
          ) : (
            <form
              className="stack"
              onSubmit={(e) => {
                e.preventDefault()
                const f = new FormData(e.currentTarget)
                if (value(f, 'account') && value(f, 'account') === value(f, 'token'))
                  return toast.error('请将账号 ID 与 API Token 填入各自的字段。')
                void run(() =>
                  save(p ? url(p) : profilesPath, p ? 'PUT' : 'POST', {
                    name: value(f, 'name'),
                    api_token: value(f, 'token') || undefined,
                    default_account_id: value(f, 'account'),
                    set_active: f.has('active') || undefined,
                  }),
                )
              }}
            >
              <TextField name="name" label="凭据名称" required defaultValue={p?.name} />
              <TextField
                name="token"
                label="Cloudflare API Token"
                type="password"
                autoComplete="off"
                required={!p}
                placeholder={p ? '留空保留现有凭据' : ''}
              />
              <TextField
                name="account"
                label="默认账号 ID（可选）"
                defaultValue={p?.default_account_id}
                pattern="[0-9a-fA-F]{32}"
                title="请输入 32 位十六进制账号 ID"
                placeholder="32 位十六进制账号 ID"
              />
              {!p?.is_active && (
                <Check name="active" defaultChecked={!p}>
                  设为当前凭据
                </Check>
              )}
              <Btn type="submit" primary disabled={busy}>
                保存凭据
              </Btn>
            </form>
          )}
        </Modal>
      )}
    </div>
  )
}
