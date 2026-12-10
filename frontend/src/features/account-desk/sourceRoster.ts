export const rosterByteLimit = 16 * 1024 * 1024
const maxRows = 50_000
const emailFormat = /^[A-Z0-9!#$%&'*+/=?^_`{|}~-]+(?:\.[A-Z0-9!#$%&'*+/=?^_`{|}~-]+)*@(?:[A-Z0-9](?:[A-Z0-9-]{0,61}[A-Z0-9])?\.)+[A-Z0-9](?:[A-Z0-9-]{0,61}[A-Z0-9])?$/i

function record(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function reject(): never { throw new Error('Invalid redacted roster') }

// A mixed export must fail as a whole, even when it claims not to include secrets.
const sensitiveKey = /(?:password|passwd|passphrase|token|secret|apikey|privatekey|credential|cookie|sessionid|sessionkey|authorizationcode|codeverifier)$|^(?:auth|authorization|oauth|session|sessions|cookies|credentials|secrets|tokens|otp|totp|recoverycodes|authorizationheader)$/
const exportSecrets = new Set(['info', 'apikeys', 'apikeyrecords', 'apikeyusage', 'authorization', 'proxy'])
function hasContent(value: unknown) {
  if (Array.isArray(value)) return value.length !== 0
  if (record(value)) return Object.keys(value).length !== 0
  return value !== null && value !== false && value !== ''
}
function verifyRedaction(value: unknown, depth: number) {
  if (!value || typeof value !== 'object') return
  if (depth > 32) reject()
  if (Array.isArray(value)) {
    for (const child of value) verifyRedaction(child, depth + 1)
    return
  }
  for (const rawKey of Object.keys(value)) {
    const child = (value as Record<string, unknown>)[rawKey]
    const key = rawKey.replace(/[^a-z0-9]/gi, '').toLowerCase()
    if (key === 'includessecrets' && child !== false) reject()
    if ((exportSecrets.has(key) || sensitiveKey.test(key) && !key.startsWith('has')) && hasContent(child)) reject()
    verifyRedaction(child, depth + 1)
  }
}

export function parseRoster(raw: string): string[] {
  const doc: unknown = JSON.parse(raw)
  if (!record(doc) || doc.type !== 'account-manager-data' || ![3, 4].some(v => v === doc.schemaVersion) ||
      doc.includesSecrets !== false || !Array.isArray(doc.accounts) || doc.accounts.length > maxRows) reject()
  verifyRedaction(doc, 0)
  const names = new Set<string>()
  for (const row of doc.accounts) {
    if (!record(row)) reject()
    if (typeof row.email !== 'string') continue
    const email = row.email.trim().toLowerCase()
    if (email.length <= 254 && email.indexOf('@') <= 64 && emailFormat.test(email)) names.add(email)
  }
  return [...names]
}
