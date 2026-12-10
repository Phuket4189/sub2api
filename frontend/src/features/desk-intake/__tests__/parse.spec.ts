import { describe, expect, it } from 'vitest'
import { exampleRecords } from '../messages'
import { IntakeFormatError, parseIntake, previewIntake } from '../parse'

describe('intake text grammar', () => {
  it('accepts all three fictional placeholder rows and strips private fields from their preview', () => {
    const items = parseIntake(exampleRecords)
    expect(items).toHaveLength(3)
    expect(items.map(item => item.account)).toEqual(['demo.one@example.invalid', 'demo.two@example.invalid', 'demo.three@example.invalid'])
    expect(previewIntake(items)).toEqual([
      { account: items[0].account, note: undefined, hasMailbox: false },
      { account: items[1].account, note: undefined, hasMailbox: true },
      { account: items[2].account, note: 'Demo team', hasMailbox: false }
    ])
  })
  it('keeps plain text notes and valid email names', () => {
    expect(parseIntake('www.operations@example.test---pw---factor---Team: East')[0]).toMatchObject({ note: 'Team: East' })
    expect(() => parseIntake('user---pw---factor---' + 'a'.repeat(200_000))).toThrow(IntakeFormatError)
  })
  it('preserves credentials exactly across BOM, CRLF, blank rows, and mixed separators', () => {
    const input = '\uFEFF Member@example.test ----  Mixed PASS  ---Opaque aB ----https://box.example.test/in?q=Private\r\n  \r\nOther---p----s---team east\r\n'
    const items = parseIntake(input)
    expect(items).toEqual([
      { account: 'Member@example.test', password: '  Mixed PASS  ', second_factor: 'Opaque aB ', mailbox_url: 'https://box.example.test/in?q=Private' },
      { account: 'Other', password: 'p', second_factor: 's', note: 'team east' }
    ])
    expect(previewIntake(items)).toEqual([
      { account: 'Member@example.test', hasMailbox: true, note: undefined },
      { account: 'Other', hasMailbox: false, note: 'team east' }
    ])
  })
  it('parses explicitly quoted separators and doubled quotes, including boundary hyphens', () => {
    expect(parseIntake('id---"-A---B""C----"----"opaque---s"---"Team --- East"')).toEqual([
      { account: 'id', password: '-A---B"C----', second_factor: 'opaque---s', note: 'Team --- East' }
    ])
  })
  it('accepts 100 and rejects 101 nonblank rows', () => {
    const row = 'one---pw---factor\n\n'
    expect(parseIntake(row.repeat(100))).toHaveLength(100)
    expect(() => parseIntake(row.repeat(101))).toThrow(IntakeFormatError)
  })
  it.each(['single', 'acct---pw', 'acct------factor', 'acct---pw---', 'acct---"unclosed---factor',
    'acct---"P"junk---s', 'acct---p---x---s---note', 'acct-----p---s'])('rejects malformed or excess columns (%#)', row => {
    expect(() => parseIntake(row)).toThrow(IntakeFormatError)
  })
  it.each(['http://box.test/in', 'ftp://box.test', 'javascript:alert(1)', 'data:text/html,secret', 'file:///x',
    'https://', 'https:/bad', 'https:bad', 'https//box.test', 'https:///bad', 'https://box.test/a%zz',
    'https://name:pw@box.test', 'https://user@box.test', '//box.test/in', 'www.box.test', 'box.test/in',
    'https://box.test\\x', 'https://box test', 'https://a.test:99999', 'see https://box.test/in'])('never treats an unsafe URL as a public note (%#)', value => {
    try { parseIntake(`\nacct---pw---factor---${value}`); expect.unreachable() }
    catch (e) { expect(e).toBeInstanceOf(IntakeFormatError); expect(e).toMatchObject({ line: 2, message: 'Invalid intake format' }) }
  })
})
