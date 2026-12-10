export interface IntakeItem {
  account: string
  password: string
  second_factor: string
  mailbox_url?: string
  note?: string
}

export const intakeLimit = 100
export const inputLimit = 1024 * 1024
export class IntakeFormatError extends Error {
  constructor(readonly line: number) { super('Invalid intake format') }
}

// Outside a quoted field, a whole run of 3 or 4 hyphens is always a separator.
// A quoted field uses doubled quotes for a literal quote; never repair extra columns.
function splitLine(line: string, index: number): string[] {
  const parts: string[] = []
  let pos = 0
  while (true) {
    let value = ''
    if (line[pos] === '"') {
      pos++
      for (;;) {
        const end = line.indexOf('"', pos)
        if (end < 0) throw new IntakeFormatError(index)
        value += line.slice(pos, end)
        pos = end + 1
        if (line[pos] !== '"') break
        value += '"'; pos++
      }
    } else {
      const end = line.indexOf('---', pos)
      const next = end < 0 ? line.length : end
      value = line.slice(pos, next)
      pos = next
    }
    parts.push(value)
    if (pos === line.length) return parts
    const start = pos
    while (line[pos] === '-') pos++
    if (parts.length >= 4 || (pos - start !== 3 && pos - start !== 4)) throw new IntakeFormatError(index)
  }
}

// URL-like text never becomes a public note, including malformed schemes and embedded links.
const urlLike = /(?:[a-z][a-z\d+.-]*:\S|(?:https?|javascript|vbscript|data|file|ftp|mailto|blob|about)\s*[:/\\]|\/\/|\\\\|www\.|\b[a-z\d.-]+\.[a-z]{2,}[/?#]|^\s*[a-z][a-z\d+.-]*:\s*$)/i
const tooLong = (s: string, limit: number) => s.length > 2 * limit || (s.length > limit && [...s].length > limit)

export function parseIntake(text: string): IntakeItem[] {
  if (text.length > inputLimit) throw new IntakeFormatError(0)
  const rows: IntakeItem[] = []
  const lines = text.replace(/^\uFEFF/, '').split(/\r\n|\n|\r/)
  for (const [i, line] of lines.entries()) {
    if (!line.trim()) continue
    const n = i + 1
    if (rows.length >= intakeLimit) throw new IntakeFormatError(n)
    const fields = splitLine(line, n)
    const [rawAccount, password, second_factor, fourth] = fields
    const account = rawAccount.trim()
    if (fields.length < 3 || !account || tooLong(account, 256) || /\p{Cc}/u.test(account) ||
      (!isEmailAccount(account) && urlLike.test(account)) ||
      !password?.length || !second_factor?.trim()) throw new IntakeFormatError(n)
    const row: IntakeItem = { account, password, second_factor }
    const extra = fourth?.trim()
    if (extra) {
      if (/^https:\/\//i.test(extra)) {
        // The WHATWG parser repairs whitespace, backslashes and missing authorities; reject those first.
        if (!/^https:\/\/[^/\\?#]/i.test(extra) || /[\s\\]|\p{Cc}|%(?![\da-f]{2})/iu.test(extra)) throw new IntakeFormatError(n)
        let url: URL
        try { url = new URL(extra) } catch { throw new IntakeFormatError(n) }
        if (!url.hostname || url.username || url.password || /^https:\/\/[^/?#]*@/i.test(extra)) throw new IntakeFormatError(n)
        row.mailbox_url = extra
      } else {
        if (tooLong(extra, 1024) || urlLike.test(extra) || /\p{Cc}/u.test(extra)) throw new IntakeFormatError(n)
        row.note = extra
      }
    }
    rows.push(row)
  }
  if (!rows.length) throw new IntakeFormatError(0)
  return rows
}

export function previewIntake(rows: IntakeItem[]) {
  return rows.map(({ account, note, mailbox_url }) => ({ account, note, hasMailbox: !!mailbox_url }))
}

export function isEmailAccount(account: string) {
  return account.length <= 254 && /^[a-z\d.!#$%&'*+/=?^_`{|}~-]{1,64}@(?:[a-z\d](?:[a-z\d-]{0,61}[a-z\d])?\.)+[a-z\d](?:[a-z\d-]{0,61}[a-z\d])?$/i.test(account) &&
    !account.startsWith('.') && !account.includes('..') && !account.includes('.@')
}
