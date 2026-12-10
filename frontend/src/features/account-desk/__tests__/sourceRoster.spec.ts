import { describe, expect, it } from 'vitest'
import { parseRoster } from '../sourceRoster'

const doc = { type: 'account-manager-data', schemaVersion: 3, includesSecrets: false, accounts: [{ email: 'member@example.test' }] }
describe('redacted roster format', () => {
  it.each([3, 4])('only returns unique valid top-level email names for schema %i', schemaVersion => {
    expect(parseRoster(JSON.stringify({ ...doc, schemaVersion, accounts: [
      { email: ' Member@example.test ', manager: 'hidden metadata', code: 'business code', roundId: 7 },
      { email: 'member@EXAMPLE.test', profileId: 'ignored' }, { email: 'bad@-invalid.test' },
      { metadata: { email: 'nested@example.test' } }
    ] }))).toEqual(['member@example.test'])
  })
  it.each([
    { ...doc, type: 'authorization-export' }, { ...doc, includesSecrets: true },
    { ...doc, schemaVersion: '4' }, { ...doc, schemaVersion: 2 }, { ...doc, includesSecrets: undefined },
    { ...doc, accounts: {} }, { ...doc, accounts: [null] }, { ...doc, accounts: Array(50001).fill({}) }
  ])('rejects an invalid or unredacted envelope', value => {
    expect(() => parseRoster(JSON.stringify(value))).toThrow()
  })
  it.each(['info', 'api_keys', 'api_key_records', 'api_key_usage', 'authorization', 'proxy', 'refreshToken', 'password'])('rejects mixed rows with %s', key => {
    expect(() => parseRoster(JSON.stringify({ ...doc, accounts: [...doc.accounts, { email: 'other@example.test', [key]: 'fixture-only' }] }))).toThrow()
  })
  it('rejects nested credentials even on a row without an email', () => {
    expect(() => parseRoster(JSON.stringify({ ...doc, accounts: [...doc.accounts, { meta: { access_token: 'fixture' } }] }))).toThrow()
  })
})
