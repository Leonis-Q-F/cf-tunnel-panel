import { useState } from 'react'
import { Plus } from 'lucide-react'
import { toast } from 'sonner'
import { api, encode, profilesPath, refresh, useAction, useGet } from './api'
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
import type { Info, Profile, Verification } from './types'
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
const capabilities: Record<string, string> = {
  accounts_readable: '读取账号',
  zones_readable: '读取域名',
  tunnels_readable: '读取隧道',
  dns_readable: '读取 DNS',
}
function Verified({ data }: { data: Verification }) {
  return (
    <div className="stack">
      <div className="row">
        <Tag tone={data.token_status === 'active' ? 'good' : 'warn'}>{data.token_status}</Tag>
        <code>{data.token_id}</code>
      </div>
      <div className="row">
        {Object.entries(data.capabilities ?? {}).map(([k, ok]) => (
          <Tag key={k} tone={ok ? 'good' : 'warn'}>
            {capabilities[k] ?? k} · {ok ? '可用' : '不可用'}
          </Tag>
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
export default function Settings({ profiles }: { profiles: Profile[] }) {
  const { data: info, error, refetch } = useGet<Info>('/system/info')
  const [dialog, show] = useState<DialogState>()
  const { run, busy } = useAction()
  const close = () => show(undefined)
  const p = dialog?.profile
  const url = (p: Profile) => profilesPath + '/' + encode(p.id)
  const save = async (path: string, method: 'POST' | 'PUT' | 'DELETE', body?: object) => {
    await api(path, method, body)
    close()
    toast.success('凭据已更新')
    await refresh()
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
        {!profiles.length && <Blank>尚未添加管理凭据</Blank>}
        {profiles.map((profile) => (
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
                void run(async () =>
                  show({
                    kind: '验证',
                    profile,
                    data: await api<Verification>(url(profile) + '/verify', 'POST', {}),
                  }),
                )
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
                cloudflared: info.cloudflared_version || (info.cloudflared_available ? '可用，版本未知' : '不可用'),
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
        <Modal busy={busy} title={(p ? dialog.kind : '添加') + '凭据 ' + (p?.name ?? '')} close={close}>
          {dialog.kind === '验证' ? (
            <Verified data={dialog.data} />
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
