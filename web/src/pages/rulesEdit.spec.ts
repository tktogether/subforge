import { describe, expect, it } from 'vitest'
import { ruleEditDraft } from './rulesEdit'

describe('ruleEditDraft', () => {
  it('保留 id、可编辑字段与备注，丢弃 source', () => {
    const draft = ruleEditDraft({
      id: 42,
      rule_type: 'IP-CIDR',
      rule_param: '203.0.113.1/32',
      rule_config: 0,
      resolve_dns: false,
      enabled: true,
      source: 'airport:旧来源',
      remark: 'LamHosting',
    })
    expect(draft).toEqual({
      id: 42,
      rule_type: 'IP-CIDR',
      rule_param: '203.0.113.1/32',
      rule_config: 0,
      resolve_dns: false,
      enabled: true,
      remark: 'LamHosting',
    })
    expect('source' in draft).toBe(false)
  })

  it('remark 缺失时补空串', () => {
    const draft = ruleEditDraft({
      id: 1,
      rule_type: 'DOMAIN',
      rule_param: 'example.com',
      rule_config: 0,
      resolve_dns: true,
      enabled: true,
    })
    expect(draft.remark).toBe('')
  })
})
