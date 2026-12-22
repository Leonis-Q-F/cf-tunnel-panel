import type { Options, Origin, Patch } from './types'
import { Choice, TextField, value } from './shared'

type FieldSpec = [keyof Options, string, 'text' | 'number' | 'boolean']
const probeFields: FieldSpec[] = [
  ['no_tls_verify', '跳过 HTTPS 证书校验', 'boolean'],
  ['http_host_header', 'HTTP Host 头', 'text'],
  ['origin_server_name', 'TLS SNI', 'text'],
  ['connect_timeout', '连接超时（秒）', 'number'],
  ['ca_pool', '自定义 CA 路径', 'text'],
]
const fields: FieldSpec[] = [
  ...probeFields,
  ['tls_timeout', 'TLS 超时（秒）', 'number'],
  ['keep_alive_timeout', 'Keep-Alive 超时（秒）', 'number'],
  ['tcp_keep_alive', 'TCP Keep-Alive（秒）', 'number'],
  ['keep_alive_connections', '最大空闲连接数', 'number'],
  ['disable_chunked_encoding', '禁用分块传输', 'boolean'],
  ['http2_origin', 'HTTP/2 回源', 'boolean'],
  ['no_happy_eyeballs', '禁用 Happy Eyeballs', 'boolean'],
  ['proxy_type', '代理类型', 'text'],
]
export function OriginFields({ origin, probe }: { origin?: Origin; probe: boolean }) {
  return (probe ? probeFields : fields).map(([key, label, type]) =>
    type === 'boolean' ? (
      <label className="field" key={key}>
        {label}
        <Choice
          label={label}
          name={key}
          defaultValue={String(origin?.[key] ?? '')}
          options={{ '': '继承默认设置', true: '启用', false: '禁用' }}
        />
      </label>
    ) : (
      <TextField
        key={key}
        name={key}
        type={type}
        min={type === 'number' ? 0 : undefined}
        step={type === 'number' ? 1 : undefined}
        label={label}
        defaultValue={String(origin?.[key] ?? '')}
        placeholder="继承默认设置"
      />
    ),
  )
}
export function originPatch(form: FormData, origin?: Origin): Omit<Patch, 'service'> {
  const origin_request_patch: Partial<Options> = {}
  const clear_origin_request_fields: (keyof Options)[] = []
  for (const [key, , type] of fields) {
    if (!form.has(key)) continue
    if (form.get(key) === String(origin?.[key] ?? '')) continue
    const raw = value(form, key)
    if (!raw) {
      clear_origin_request_fields.push(key)
      continue
    }
    Object.assign(origin_request_patch, {
      [key]: type === 'boolean' ? raw === 'true' : type === 'number' ? Number(raw) : raw,
    })
  }
  return {
    ...(Object.keys(origin_request_patch).length ? { origin_request_patch } : {}),
    ...(clear_origin_request_fields.length ? { clear_origin_request_fields } : {}),
  }
}
export function probeOptions(origin: Origin) {
  return Object.fromEntries(
    probeFields.filter(([k]) => origin?.[k] != null).map(([k]) => [k, origin[k]]),
  )
}
