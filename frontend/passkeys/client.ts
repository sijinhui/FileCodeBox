import type { AdminUser } from '@/types'
import { readStoredToken } from '@/utils/auth-storage'

type Runtime = { passkey_origin?: string }
export const passkeyOrigin = (window as Window & { __FILECODEBOX__?: Runtime }).__FILECODEBOX__?.passkey_origin
export type KeyInfo = { name: string; id: string; created: number; last_used: number }
export type Summary = { keys: KeyInfo[]; remaining: number }
export type Result = { user?: AdminUser; codes?: string[]; signed_out?: boolean; remaining?: number }
export type Prompt = { flow: string; operation: 'create' | 'get'; options: { publicKey: Record<string, unknown> } }

export async function request<T>(path: string, payload?: object): Promise<T> {
  if (!passkeyOrigin || location.origin !== passkeyOrigin) throw new Error('请从管理员绑定的 HTTPS 站点访问')
  const headers: Record<string, string> = {}
  const token = readStoredToken()
  if (token) headers.Authorization = 'Bearer ' + token
  if (payload) headers['Content-Type'] = 'application/json'
  const res = await fetch(new URL('admin/passkeys' + path, document.baseURI), {
    method: payload ? 'POST' : 'GET', headers, body: payload ? JSON.stringify(payload) : undefined,
    cache: 'no-store', credentials: 'omit', redirect: 'error'
  })
  const data = await res.json()
  if (!res.ok) throw new Error(typeof data.detail === 'string' ? data.detail : '请求失败，请重试')
  return data.detail
}

function decode(value: string): ArrayBuffer {
  return Uint8Array.from(atob(value.replace(/-/g, '+').replace(/_/g, '/')), c => c.charCodeAt(0)).buffer
}
function encode(value: ArrayBuffer): string {
  return btoa(Array.from(new Uint8Array(value), b => String.fromCharCode(b)).join(''))
    .replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
}

// Explicit binary conversion also supports browsers without WebAuthn JSON helpers.
export async function respond(prompt: Prompt): Promise<Prompt | Result> {
  if (!window.isSecureContext || !window.PublicKeyCredential) throw new Error('请在支持通行密钥的浏览器中通过 HTTPS 打开')
  const pk = { ...prompt.options.publicKey }
  pk.challenge = decode(String(pk.challenge))
  for (const field of ['allowCredentials', 'excludeCredentials']) {
    const ids = pk[field]
    if (Array.isArray(ids)) pk[field] = ids.map(item => ({...item, id: decode(item.id)}))
  }
  let credential: Credential | null
  if (prompt.operation === 'create') {
    const user = pk.user as { id: string }
    pk.user = { ...user, id: decode(user.id) }
    credential = await navigator.credentials.create({ publicKey: pk as unknown as PublicKeyCredentialCreationOptions })
  } else {
    credential = await navigator.credentials.get({ publicKey: pk as unknown as PublicKeyCredentialRequestOptions })
  }
  if (!(credential instanceof PublicKeyCredential)) throw new Error('无法读取通行密钥')
  const auth = credential.response
  const response = auth instanceof AuthenticatorAttestationResponse
    ? { attestationObject: encode(auth.attestationObject), transports: auth.getTransports?.() ?? [] }
    : assertion(auth as AuthenticatorAssertionResponse)
  return request('/finish', { flow: prompt.flow, credential: {
    id: credential.id, rawId: encode(credential.rawId), type: credential.type,
    response: { ...response, clientDataJSON: encode(auth.clientDataJSON) },
    clientExtensionResults: credential.getClientExtensionResults()
  } })
}

function assertion(auth: AuthenticatorAssertionResponse) {
  return { authenticatorData: encode(auth.authenticatorData), signature: encode(auth.signature),
    userHandle: auth.userHandle ? encode(auth.userHandle) : null }
}
